package acp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"sync"
)

// JSON-RPC 2.0 over newline-delimited stdio, the only transport ACP v1
// defines: every message is one line and carries no embedded newline.

// Error codes ACP v1 names (schema ErrorCode).
const (
	codeParseError       = -32700
	codeInvalidRequest   = -32600
	codeMethodNotFound   = -32601
	codeInvalidParams    = -32602
	codeInternalError    = -32603
	codeRequestCancelled = -32800
	codeAuthRequired     = -32000
	codeResourceNotFound = -32002
)

// maxLineBytes bounds one inbound message. A diff or a file read can be
// large, so the limit is generous; a longer line fails the connection.
const maxLineBytes = 64 << 20

// RPCError is a JSON-RPC error object returned by the peer.
type RPCError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

func (e *RPCError) Error() string {
	if len(e.Data) > 0 && string(e.Data) != "null" {
		return fmt.Sprintf("acp error %d: %s (%s)", e.Code, e.Message, truncate(string(e.Data), 300))
	}
	return fmt.Sprintf("acp error %d: %s", e.Code, e.Message)
}

// wireMessage is the union of request, notification and response shapes.
type wireMessage struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *RPCError       `json:"error,omitempty"`
}

// requestHandler answers one request from the peer. It runs on its own
// goroutine, so it may block (a permission request waits for a human). The
// returned error is sent as the JSON-RPC error; an *RPCError keeps its code.
type requestHandler func(ctx context.Context, method string, params json.RawMessage) (any, error)

// notificationHandler runs inline on the reader goroutine so notifications
// are applied in the order the peer sent them. It must not block for long.
type notificationHandler func(method string, params json.RawMessage)

type callResult struct {
	result json.RawMessage
	err    error
}

// conn is one JSON-RPC connection to an ACP agent process.
type conn struct {
	w       io.Writer
	writeMu sync.Mutex

	onRequest      requestHandler
	onNotification notificationHandler

	mu      sync.Mutex
	nextID  int64
	pending map[string]chan callResult
	closed  bool
	err     error
	done    chan struct{}

	// handlerCtx is cancelled when the connection ends so blocked request
	// handlers return.
	handlerCtx    context.Context
	cancelHandler context.CancelFunc
}

func newConn(w io.Writer, onRequest requestHandler, onNotification notificationHandler) *conn {
	ctx, cancel := context.WithCancel(context.Background())
	return &conn{
		w: w, onRequest: onRequest, onNotification: onNotification,
		pending: map[string]chan callResult{}, done: make(chan struct{}),
		handlerCtx: ctx, cancelHandler: cancel,
	}
}

// serve reads messages from r until it ends and returns why. It does not
// shut the connection down: the owner does, with the better reason it knows
// (the process's exit status and stderr).
func (c *conn) serve(r io.Reader) error {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 64*1024), maxLineBytes)
	for scanner.Scan() {
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 {
			continue
		}
		var msg wireMessage
		if err := json.Unmarshal(line, &msg); err != nil {
			// The agent MUST NOT write non-ACP output to stdout. Report it
			// once and keep reading: a stray log line should not end a turn.
			c.dispatchNotification("$/agentmux/invalid_line", mustJSON(map[string]string{"line": truncate(string(line), 300)}))
			continue
		}
		c.dispatch(msg)
	}
	reason := scanner.Err()
	if reason == nil {
		reason = io.EOF
	}
	return reason
}

func (c *conn) dispatch(msg wireMessage) {
	switch {
	case msg.Method != "" && len(msg.ID) > 0:
		go c.answer(msg)
	case msg.Method != "":
		c.dispatchNotification(msg.Method, msg.Params)
	case len(msg.ID) > 0:
		key := idKey(msg.ID)
		c.mu.Lock()
		ch := c.pending[key]
		delete(c.pending, key)
		c.mu.Unlock()
		if ch == nil {
			return
		}
		if msg.Error != nil {
			ch <- callResult{err: msg.Error}
		} else {
			ch <- callResult{result: msg.Result}
		}
	}
}

func (c *conn) dispatchNotification(method string, params json.RawMessage) {
	if c.onNotification != nil {
		c.onNotification(method, params)
	}
}

func (c *conn) answer(msg wireMessage) {
	var (
		result any
		err    error
	)
	if c.onRequest == nil {
		err = &RPCError{Code: codeMethodNotFound, Message: "method not found: " + msg.Method}
	} else {
		result, err = c.onRequest(c.handlerCtx, msg.Method, msg.Params)
	}
	reply := map[string]any{"jsonrpc": "2.0", "id": msg.ID}
	if err != nil {
		var rpcErr *RPCError
		if !errors.As(err, &rpcErr) {
			rpcErr = &RPCError{Code: codeInternalError, Message: err.Error()}
		}
		reply["error"] = rpcErr
	} else {
		if result == nil {
			result = struct{}{}
		}
		reply["result"] = result
	}
	_ = c.write(reply)
}

// call sends a request and waits for its response, the context or the end of
// the connection, whichever comes first.
func (c *conn) call(ctx context.Context, method string, params any, out any) error {
	c.mu.Lock()
	if c.closed {
		err := c.err
		c.mu.Unlock()
		return err
	}
	id := c.nextID
	c.nextID++
	key := strconv.FormatInt(id, 10)
	ch := make(chan callResult, 1)
	c.pending[key] = ch
	c.mu.Unlock()

	if err := c.write(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params}); err != nil {
		c.mu.Lock()
		delete(c.pending, key)
		c.mu.Unlock()
		return err
	}
	select {
	case res := <-ch:
		if res.err != nil {
			return res.err
		}
		if out != nil && len(res.result) > 0 {
			if err := json.Unmarshal(res.result, out); err != nil {
				return fmt.Errorf("acp: decode %s result: %w", method, err)
			}
		}
		return nil
	case <-ctx.Done():
		c.mu.Lock()
		delete(c.pending, key)
		c.mu.Unlock()
		return ctx.Err()
	}
}

// notify sends a notification; it never waits for an answer.
func (c *conn) notify(method string, params any) error {
	return c.write(map[string]any{"jsonrpc": "2.0", "method": method, "params": params})
}

func (c *conn) write(msg any) error {
	data, err := json.Marshal(msg)
	if err != nil {
		return fmt.Errorf("acp: encode message: %w", err)
	}
	// encoding/json escapes newlines inside strings, so data is one line.
	data = append(data, '\n')
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	c.mu.Lock()
	closed, cerr := c.closed, c.err
	c.mu.Unlock()
	if closed {
		return cerr
	}
	if _, err := c.w.Write(data); err != nil {
		return fmt.Errorf("acp: write to agent: %w", err)
	}
	return nil
}

// shutdown fails every pending call with reason. It is idempotent; the first
// reason wins.
func (c *conn) shutdown(reason error) {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	c.closed = true
	c.err = &connClosedError{reason: reason}
	pending := c.pending
	c.pending = map[string]chan callResult{}
	c.mu.Unlock()
	for _, ch := range pending {
		ch <- callResult{err: c.err}
	}
	c.cancelHandler()
	close(c.done)
}

// connClosedError reports that the agent process's stdout ended.
type connClosedError struct{ reason error }

func (e *connClosedError) Error() string {
	if e.reason == nil || errors.Is(e.reason, io.EOF) {
		return "acp: agent connection closed"
	}
	return "acp: agent connection closed: " + e.reason.Error()
}

func (e *connClosedError) Unwrap() error { return e.reason }

func idKey(raw json.RawMessage) string {
	var n json.Number
	if err := json.Unmarshal(raw, &n); err == nil {
		return n.String()
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return "s:" + s
	}
	return string(raw)
}

func mustJSON(v any) json.RawMessage {
	data, _ := json.Marshal(v)
	return data
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	cut := n
	for cut > 0 && cut < len(s) && s[cut]&0xC0 == 0x80 {
		cut--
	}
	return s[:cut] + "…"
}
