// Package mcpserver is AgentMux's own MCP server for the agents it runs. A
// Ticket's worker calls it over MCP's streamable HTTP transport on this
// machine's loopback listener, with its Ticket's token as the bearer token,
// and acts on AgentMux through typed, validated tools. See
// contract/MCP_SERVER.md.
//
// The server is stateless: every POST carries the token and is checked on
// its own, so there is no MCP session to keep or expire. Answers are single
// JSON responses; the server opens no event stream.
package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/wangning19940904/AgentMux/core"
)

// Path is where the daemon serves the MCP endpoint, on its loopback
// listener only. It is outside /api/, so the hub listener and the hub link's
// proxy to this machine never reach it.
const Path = "/mcp/v1/agentmux"

// ServerName is the server's name in initialize and the name the managed MCP
// configs give it.
const ServerName = "agentmux"

// TokenEnv is the environment variable the managed MCP configs read the
// bearer token from.
const TokenEnv = "AGENTMUX_MCP_TOKEN"

// protocolVersions are the MCP revisions the server speaks, newest first.
var protocolVersions = []string{"2025-06-18", "2025-03-26", "2024-11-05"}

const maxBodyBytes = 1 << 20

// JSON-RPC error codes.
const (
	codeParse          = -32700
	codeInvalidRequest = -32600
	codeMethodNotFound = -32601
	codeInvalidParams  = -32602
	codeInternal       = -32603
	// codeUnauthorized is the server's own code for a refused token.
	codeUnauthorized = -32001
)

// Options configure a Handler.
type Options struct {
	Backend Backend
	Version string
	Log     *slog.Logger
}

// Handler serves the MCP endpoint.
type Handler struct {
	backend Backend
	version string
	log     *slog.Logger
	tools   *toolset
}

// New builds the handler. It fails when a tool has no access class or a
// schema the server cannot check.
func New(options Options) (*Handler, error) {
	if options.Backend == nil {
		return nil, errors.New("mcpserver: a backend is required")
	}
	set, err := newToolset(tools())
	if err != nil {
		return nil, err
	}
	log := options.Log
	if log == nil {
		log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	return &Handler{backend: options.Backend, version: options.Version, log: log, tools: set}, nil
}

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !fromThisMachine(r) {
		http.Error(w, "the AgentMux MCP server answers on this machine's loopback address only", http.StatusForbidden)
		return
	}
	if r.Method != http.MethodPost {
		// No server-initiated stream and no session to end.
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, "this MCP server takes POST only", http.StatusMethodNotAllowed)
		return
	}
	token := bearer(r)
	if token == "" {
		h.refuse(w, "a bearer token is required: the token of the Ticket you are working on")
		return
	}
	caller, err := h.backend.Caller(r.Context(), token)
	if err != nil {
		var refused Refusal
		if errors.As(err, &refused) {
			h.refuse(w, refused.Message)
			return
		}
		h.log.Warn("mcp: check a token", "err", err)
		writeJSON(w, http.StatusInternalServerError, rpcResponse{JSONRPC: "2.0", ID: json.RawMessage("null"), Error: &rpcError{Code: codeInternal, Message: "AgentMux could not check the token"}})
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBodyBytes))
	if err != nil {
		writeJSON(w, http.StatusRequestEntityTooLarge, rpcResponse{JSONRPC: "2.0", ID: json.RawMessage("null"), Error: &rpcError{Code: codeInvalidRequest, Message: "the message is too large"}})
		return
	}
	var request rpcRequest
	if err := json.Unmarshal(body, &request); err != nil {
		writeJSON(w, http.StatusBadRequest, rpcResponse{JSONRPC: "2.0", ID: json.RawMessage("null"), Error: &rpcError{Code: codeParse, Message: "the body is not one JSON-RPC message"}})
		return
	}
	if request.Method == "" || request.JSONRPC != "2.0" {
		// A response or a malformed message: nothing to answer.
		if len(request.ID) > 0 && request.Method == "" {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		writeJSON(w, http.StatusBadRequest, rpcResponse{JSONRPC: "2.0", ID: idOrNull(request.ID), Error: &rpcError{Code: codeInvalidRequest, Message: "not a JSON-RPC 2.0 request"}})
		return
	}
	if len(request.ID) == 0 {
		// A notification, such as notifications/initialized.
		w.WriteHeader(http.StatusAccepted)
		return
	}
	result, rpcErr := h.dispatch(r.Context(), token, caller, request)
	response := rpcResponse{JSONRPC: "2.0", ID: request.ID, Result: result, Error: rpcErr}
	writeJSON(w, http.StatusOK, response)
}

func (h *Handler) dispatch(ctx context.Context, token string, caller Caller, request rpcRequest) (any, *rpcError) {
	switch request.Method {
	case "initialize":
		var params struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		_ = json.Unmarshal(request.Params, &params)
		version := protocolVersions[0]
		if slices.Contains(protocolVersions, params.ProtocolVersion) {
			version = params.ProtocolVersion
		}
		return map[string]any{
			"protocolVersion": version,
			"capabilities":    map[string]any{"tools": map[string]any{"listChanged": false}},
			"serverInfo":      map[string]any{"name": ServerName, "title": "AgentMux", "version": h.version},
			"instructions": "Tools for acting on AgentMux for the Ticket you are working on, as " + caller.AgentName +
				"'s worker: see the roster, start and read helpers, ask your router, and message agents or people. " +
				"Everything you do here is for this Ticket only, and AgentMux enforces each tool's limits.",
		}, nil
	case "ping":
		return map[string]any{}, nil
	case "tools/list":
		list := []map[string]any{}
		for _, t := range h.tools.order {
			if !toolAccess[t.name].available(caller) {
				continue
			}
			list = append(list, map[string]any{
				"name": t.name, "title": t.title, "description": t.description, "inputSchema": t.input,
				"annotations": annotations(toolAccess[t.name]),
			})
		}
		return map[string]any{"tools": list}, nil
	case "tools/call":
		var params struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if err := json.Unmarshal(request.Params, &params); err != nil {
			return nil, &rpcError{Code: codeInvalidParams, Message: "tools/call takes a name and arguments"}
		}
		t, ok := h.tools.byName[params.Name]
		if !ok {
			return nil, &rpcError{Code: codeInvalidParams, Message: "there is no tool " + params.Name}
		}
		return h.call(ctx, token, caller, t, params.Arguments), nil
	}
	return nil, &rpcError{Code: codeMethodNotFound, Message: "this server does not offer " + request.Method}
}

// call runs one tool. A refusal or a bad argument is a tool result with
// isError, which the model reads, not a protocol error.
func (h *Handler) call(ctx context.Context, token string, caller Caller, t tool, arguments json.RawMessage) map[string]any {
	if err := toolAccess[t.name].authorize(caller); err != nil {
		return failure(err.Error())
	}
	var checked json.RawMessage
	if err := decodeArguments(t.input, arguments, &checked); err != nil {
		return failure("invalid arguments: " + err.Error())
	}
	if len(checked) == 0 {
		checked = json.RawMessage("{}")
	}
	result, err := t.handle(ctx, h.backend, call{token: token, caller: caller, args: checked})
	if err != nil {
		var refused Refusal
		if errors.As(err, &refused) {
			return failure(refused.Message)
		}
		if ctx.Err() != nil {
			return failure("the call was cancelled")
		}
		h.log.Warn("mcp: tool failed", "tool", t.name, "ticket", caller.TicketID, "err", err)
		return failure("AgentMux could not complete the call: " + err.Error())
	}
	data, err := json.Marshal(result)
	if err != nil {
		return failure("AgentMux could not encode the answer")
	}
	return map[string]any{
		"content":           []map[string]any{{"type": "text", "text": string(data)}},
		"structuredContent": json.RawMessage(data),
		"isError":           false,
	}
}

func failure(message string) map[string]any {
	return map[string]any{
		"content": []map[string]any{{"type": "text", "text": message}},
		"isError": true,
	}
}

// annotations are MCP's hints for a tool, from its access class.
func annotations(access Access) map[string]any {
	return map[string]any{
		"readOnlyHint":    access == AccessReads,
		"destructiveHint": false,
		"openWorldHint":   access == AccessSendsMessages,
	}
}

func (h *Handler) refuse(w http.ResponseWriter, message string) {
	w.Header().Set("WWW-Authenticate", `Bearer realm="agentmux"`)
	writeJSON(w, http.StatusUnauthorized, rpcResponse{JSONRPC: "2.0", ID: json.RawMessage("null"), Error: &rpcError{Code: codeUnauthorized, Message: message}})
}

func bearer(r *http.Request) string {
	value := strings.TrimSpace(r.Header.Get("Authorization"))
	scheme, token, ok := strings.Cut(value, " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") {
		return ""
	}
	return strings.TrimSpace(token)
}

// fromThisMachine admits a request from a loopback address that did not come
// through the hub link and, when a browser sent it, from a loopback page.
func fromThisMachine(r *http.Request) bool {
	if r.Header.Get("X-AgentMux-Hub-Link") != "" {
		return false
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	if ip := net.ParseIP(host); ip == nil || !ip.IsLoopback() {
		return false
	}
	if origin := r.Header.Get("Origin"); origin != "" {
		parsed, err := url.Parse(origin)
		if err != nil {
			return false
		}
		hostname := parsed.Hostname()
		if hostname != "localhost" {
			if ip := net.ParseIP(hostname); ip == nil || !ip.IsLoopback() {
				return false
			}
		}
	}
	return true
}

func idOrNull(id json.RawMessage) json.RawMessage {
	if len(id) == 0 {
		return json.RawMessage("null")
	}
	return id
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

// BuiltIn is the server as an MCP registry entry, for the managed MCP
// configs of the agents AgentMux runs: addr is this machine's API on the
// loopback address. The bearer token comes from TokenEnv in the agent's
// environment.
func BuiltIn(addr string) core.MCPServer {
	return core.MCPServer{
		Name: ServerName, Transport: "http", URL: "http://" + addr + Path,
		BearerTokenEnv: TokenEnv, Enabled: true,
	}
}
