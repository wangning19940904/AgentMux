package acp

import "encoding/json"

// The subset of the ACP v1 schema this client uses. Field names follow
// schema.json of agentclientprotocol/agent-client-protocol (schema crate
// 1.22.0). Unknown fields are ignored on decode, as the spec requires.

// ProtocolVersion is the ACP major version this client implements.
const ProtocolVersion = 1

type implementation struct {
	Name    string `json:"name"`
	Title   string `json:"title,omitempty"`
	Version string `json:"version"`
}

type fileSystemCapabilities struct {
	ReadTextFile  bool `json:"readTextFile"`
	WriteTextFile bool `json:"writeTextFile"`
}

// clientCapabilities lists only what this client implements: the two fs
// methods. terminal, auth.terminal, elicitation, plan operations, notices,
// compaction and subagents are omitted, which the spec reads as unsupported.
type clientCapabilities struct {
	FS       fileSystemCapabilities `json:"fs"`
	Terminal bool                   `json:"terminal"`
}

type initializeParams struct {
	ProtocolVersion    int                `json:"protocolVersion"`
	ClientCapabilities clientCapabilities `json:"clientCapabilities"`
	ClientInfo         implementation     `json:"clientInfo"`
}

type promptCapabilities struct {
	Image           bool `json:"image"`
	Audio           bool `json:"audio"`
	EmbeddedContext bool `json:"embeddedContext"`
}

// presence decodes an optional capability object: omitted or null means
// unsupported, any object (even {}) means supported.
type presence bool

func (p *presence) UnmarshalJSON(data []byte) error {
	*p = presence(string(data) != "null")
	return nil
}

type systemPromptCapabilities struct {
	Mode *struct {
		Override presence `json:"override"`
	} `json:"mode"`
}

type sessionCapabilities struct {
	Resume       presence                  `json:"resume"`
	Close        presence                  `json:"close"`
	SystemPrompt *systemPromptCapabilities `json:"systemPrompt"`
}

type agentCapabilities struct {
	LoadSession         bool                `json:"loadSession"`
	PromptCapabilities  promptCapabilities  `json:"promptCapabilities"`
	SessionCapabilities sessionCapabilities `json:"sessionCapabilities"`
}

type authMethod struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

type initializeResult struct {
	ProtocolVersion   int               `json:"protocolVersion"`
	AgentCapabilities agentCapabilities `json:"agentCapabilities"`
	AgentInfo         *implementation   `json:"agentInfo"`
	AuthMethods       []authMethod      `json:"authMethods"`
}

type contentBlock struct {
	Type     string `json:"type"`
	Text     string `json:"text,omitempty"`
	URI      string `json:"uri,omitempty"`
	Name     string `json:"name,omitempty"`
	MimeType string `json:"mimeType,omitempty"`
}

type systemPrompt struct {
	Mode    string         `json:"mode"`
	Content []contentBlock `json:"content"`
}

// sessionSetupParams is shared by session/new, session/load and
// session/resume. SessionID is empty for session/new.
type sessionSetupParams struct {
	SessionID    string        `json:"sessionId,omitempty"`
	Cwd          string        `json:"cwd"`
	MCPServers   []any         `json:"mcpServers"`
	SystemPrompt *systemPrompt `json:"systemPrompt,omitempty"`
}

type newSessionResult struct {
	SessionID string `json:"sessionId"`
}

type promptParams struct {
	SessionID string         `json:"sessionId"`
	Prompt    []contentBlock `json:"prompt"`
}

type promptResult struct {
	StopReason string `json:"stopReason"`
}

type sessionIDParams struct {
	SessionID string `json:"sessionId"`
}

type sessionNotification struct {
	SessionID string          `json:"sessionId"`
	Update    json.RawMessage `json:"update"`
}

// sessionUpdate is the union of the session/update variants this client
// maps; the discriminator is SessionUpdate.
type sessionUpdate struct {
	SessionUpdate string `json:"sessionUpdate"`

	// agent_message_chunk, agent_thought_chunk, user_message_chunk
	MessageID string          `json:"messageId,omitempty"`
	Content   json.RawMessage `json:"content,omitempty"`

	// tool_call, tool_call_update
	toolCallFields

	// plan
	Entries []planEntry `json:"entries,omitempty"`

	// usage_update
	Used *uint64 `json:"used,omitempty"`
	Size *uint64 `json:"size,omitempty"`
	Cost *struct {
		Amount   float64 `json:"amount"`
		Currency string  `json:"currency"`
	} `json:"cost,omitempty"`
}

// toolCallFields are the fields of ToolCall and ToolCallUpdate. Every field
// but ToolCallID is optional on an update; nil means unchanged.
type toolCallFields struct {
	ToolCallID string             `json:"toolCallId,omitempty"`
	Title      *string            `json:"title,omitempty"`
	Name       *string            `json:"name,omitempty"`
	Kind       *string            `json:"kind,omitempty"`
	Status     *string            `json:"status,omitempty"`
	Locations  []toolCallLocation `json:"locations,omitempty"`
	RawInput   json.RawMessage    `json:"rawInput,omitempty"`
	RawOutput  json.RawMessage    `json:"rawOutput,omitempty"`
	// ToolContent is "content" on the wire. sessionUpdate decodes it into
	// Content because the chunk variants use the same key.
	ToolContent []toolCallContent `json:"-"`
}

type toolCallLocation struct {
	Path string `json:"path"`
	Line *int   `json:"line,omitempty"`
}

type toolCallContent struct {
	Type       string          `json:"type"`
	Content    json.RawMessage `json:"content,omitempty"`
	Path       string          `json:"path,omitempty"`
	OldText    *string         `json:"oldText,omitempty"`
	NewText    string          `json:"newText,omitempty"`
	TerminalID string          `json:"terminalId,omitempty"`
}

type planEntry struct {
	Content  string `json:"content"`
	Priority string `json:"priority"`
	Status   string `json:"status"`
}

type permissionOption struct {
	OptionID string `json:"optionId"`
	Name     string `json:"name"`
	Kind     string `json:"kind"`
}

// Permission option kinds.
const (
	optionAllowOnce    = "allow_once"
	optionAllowAlways  = "allow_always"
	optionRejectOnce   = "reject_once"
	optionRejectAlways = "reject_always"
)

type requestPermissionParams struct {
	SessionID string             `json:"sessionId"`
	ToolCall  toolCallWire       `json:"toolCall"`
	Options   []permissionOption `json:"options"`
}

// toolCallWire decodes a ToolCallUpdate with its content array.
type toolCallWire struct {
	toolCallFields
	Content []toolCallContent `json:"content,omitempty"`
}

func (w toolCallWire) fields() toolCallFields {
	f := w.toolCallFields
	f.ToolContent = w.Content
	return f
}

type permissionOutcome struct {
	Outcome  string `json:"outcome"`
	OptionID string `json:"optionId,omitempty"`
}

type requestPermissionResult struct {
	Outcome permissionOutcome `json:"outcome"`
}

type readTextFileParams struct {
	SessionID string `json:"sessionId"`
	Path      string `json:"path"`
	Line      *int   `json:"line,omitempty"`
	Limit     *int   `json:"limit,omitempty"`
}

type writeTextFileParams struct {
	SessionID string `json:"sessionId"`
	Path      string `json:"path"`
	Content   string `json:"content"`
}
