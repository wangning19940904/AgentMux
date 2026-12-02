package acp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"

	"github.com/wangning19940904/AgentMux/agent/internal/runner"
	"github.com/wangning19940904/AgentMux/core"
)

// eventBuffer lets the agent run ahead of a slow renderer without blocking
// the connection's reader.
const eventBuffer = 256

const (
	toolInputLimit  = 240
	toolResultLimit = 2000
	rawLimit        = 16 << 10
)

type toolState struct {
	fields   toolCallFields
	terminal bool
}

// turn maps one session/prompt's updates to core events. Its methods are
// called from the connection reader (updates), the permission handlers and
// the turn runner, so everything goes through mu.
type turn struct {
	id     string
	cancel context.CancelFunc
	events chan *core.Event
	done   chan struct{}

	mu     sync.Mutex
	closed bool

	tools map[string]*toolState
	order []string

	// The answer is the text of the current agent message. A tool call or a
	// new messageId starts a new message; the final answer is the last
	// non-empty one.
	message     strings.Builder
	messageOpen bool
	messageID   string
	answer      string
	thought     strings.Builder
	thoughtOpen bool

	usage *sessionUpdate

	// cancelling is set once session/cancel has been sent. resendCancel is
	// called, once, on the first update after that: an agent that had not
	// yet registered the prompt when the first cancel arrived may have
	// dropped it, and an update proves the prompt is now running.
	cancelling   bool
	resendCancel func()
}

// markCancelling records that session/cancel was sent.
func (t *turn) markCancelling(resend func()) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.cancelling, t.resendCancel = true, resend
}

func (t *turn) isCancelling() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.cancelling
}

func newTurn(cancel context.CancelFunc) *turn {
	return &turn{
		id: "acp-turn-" + runner.RandID(), cancel: cancel,
		events: make(chan *core.Event, eventBuffer), done: make(chan struct{}),
		tools: map[string]*toolState{},
	}
}

// emit sends an event unless the turn already finished.
func (t *turn) emit(ev *core.Event) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.emitLocked(ev)
}

func (t *turn) emitLocked(ev *core.Event) {
	if t.closed {
		return
	}
	if ev.TurnID == "" {
		ev.TurnID = t.id
	}
	t.events <- ev
}

func (t *turn) apply(u sessionUpdate) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return
	}
	if t.resendCancel != nil {
		resend := t.resendCancel
		t.resendCancel = nil
		go resend()
	}
	switch u.SessionUpdate {
	case "agent_message_chunk":
		text := contentText(u.Content)
		if text == "" {
			return
		}
		if !t.messageOpen || (u.MessageID != "" && t.messageID != "" && u.MessageID != t.messageID) {
			t.message.Reset()
		}
		t.messageOpen, t.thoughtOpen = true, false
		if u.MessageID != "" {
			t.messageID = u.MessageID
		}
		t.message.WriteString(text)
		t.answer = t.message.String()
		t.emitLocked(&core.Event{Type: core.EventOutput, ItemID: t.messageID, Text: t.answer})
	case "agent_thought_chunk":
		text := contentText(u.Content)
		if text == "" {
			return
		}
		if !t.thoughtOpen {
			t.thought.Reset()
		}
		t.thoughtOpen = true
		t.thought.WriteString(text)
		t.emitLocked(&core.Event{Type: core.EventThinking, Text: t.thought.String()})
	case "tool_call", "tool_call_update":
		if u.ToolCallID == "" {
			return
		}
		fields := u.toolCallFields
		if len(u.Content) > 0 && string(u.Content) != "null" {
			var content []toolCallContent
			if json.Unmarshal(u.Content, &content) == nil {
				fields.ToolContent = content
				if fields.ToolContent == nil {
					fields.ToolContent = []toolCallContent{}
				}
			}
		}
		t.messageOpen, t.thoughtOpen = false, false
		t.trackToolLocked(fields)
	case "plan":
		t.thoughtOpen = false
		t.emitLocked(&core.Event{Type: core.EventThinking, Text: renderPlan(u.Entries), Metadata: map[string]string{"acp_update": "plan"}})
	case "usage_update":
		usage := u
		t.usage = &usage
	}
	// available_commands_update, current_mode_update, config_option_update,
	// session_info_update and user_message_chunk have no core.Event
	// counterpart; variants needing client capabilities this client does not
	// advertise must not arrive.
}

// trackToolLocked records a tool call or an update to one, emitting its
// start the first time it is seen and its result when it reaches a terminal
// status.
func (t *turn) trackToolLocked(fields toolCallFields) {
	state, known := t.tools[fields.ToolCallID]
	if !known {
		state = &toolState{fields: fields}
		t.tools[fields.ToolCallID] = state
		t.order = append(t.order, fields.ToolCallID)
		t.emitLocked(toolStartEvent(state.fields))
	} else {
		mergeToolFields(&state.fields, fields)
	}
	if state.terminal || state.fields.Status == nil {
		return
	}
	switch status := *state.fields.Status; status {
	case "completed", "failed":
		state.terminal = true
		var err error
		if status == "failed" {
			err = errors.New(firstNonEmpty(toolResultText(state.fields), "tool call failed"))
		}
		t.emitLocked(toolResultEvent(state.fields, status, "", err))
	}
}

// toolCall returns what this turn knows about a tool call, merged with the
// fields of a permission request about it.
func (t *turn) toolCall(fields toolCallFields) toolCallFields {
	t.mu.Lock()
	defer t.mu.Unlock()
	state, ok := t.tools[fields.ToolCallID]
	if !ok {
		return fields
	}
	merged := state.fields
	mergeToolFields(&merged, fields)
	return merged
}

// settleTools ends every tool call still open, so no renderer is left with
// a spinner: status is the reported status, text the result, err an error.
func (t *turn) settleTools(status, text string, err error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, id := range t.order {
		state := t.tools[id]
		if state.terminal {
			continue
		}
		state.terminal = true
		t.emitLocked(toolResultEvent(state.fields, status, text, err))
	}
}

func (t *turn) finish(stopReason string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	text := t.answer
	if text == "" && stopReason != "" && stopReason != "end_turn" {
		text = "(agent stopped: " + stopReason + ")"
	}
	meta := t.usageMetadataLocked()
	meta["stop_reason"] = stopReason
	t.emitLocked(&core.Event{Type: core.EventFinal, Final: true, Text: text, Status: stopReason, Metadata: meta})
	t.closeLocked()
}

func (t *turn) finishError(err error, status string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	meta := t.usageMetadataLocked()
	meta["stop_reason"] = status
	t.emitLocked(&core.Event{Type: core.EventError, Err: err, Status: status, Metadata: meta})
	t.closeLocked()
}

func (t *turn) closeLocked() {
	if t.closed {
		return
	}
	t.closed = true
	close(t.events)
	close(t.done)
}

// usageMetadataLocked reports the last usage_update. ACP's usage is the
// session's context-window occupancy and cumulative cost, not per-turn
// input and output tokens, so it travels as metadata rather than as a
// core.TurnUsage that token accounting would add up.
func (t *turn) usageMetadataLocked() map[string]string {
	meta := map[string]string{}
	if t.usage == nil {
		return meta
	}
	if t.usage.Used != nil {
		meta["acp_context_used"] = strconv.FormatUint(*t.usage.Used, 10)
	}
	if t.usage.Size != nil {
		meta["acp_context_size"] = strconv.FormatUint(*t.usage.Size, 10)
	}
	if t.usage.Cost != nil {
		meta["acp_cost_amount"] = strconv.FormatFloat(t.usage.Cost.Amount, 'f', -1, 64)
		meta["acp_cost_currency"] = t.usage.Cost.Currency
	}
	return meta
}

func mergeToolFields(dst *toolCallFields, src toolCallFields) {
	if src.Title != nil {
		dst.Title = src.Title
	}
	if src.Name != nil {
		dst.Name = src.Name
	}
	if src.Kind != nil {
		dst.Kind = src.Kind
	}
	if src.Status != nil {
		dst.Status = src.Status
	}
	if src.Locations != nil {
		dst.Locations = src.Locations
	}
	if present(src.RawInput) {
		dst.RawInput = src.RawInput
	}
	if present(src.RawOutput) {
		dst.RawOutput = src.RawOutput
	}
	if src.ToolContent != nil {
		dst.ToolContent = src.ToolContent
	}
}

func present(raw json.RawMessage) bool {
	return len(raw) > 0 && string(raw) != "null"
}

func toolStartEvent(f toolCallFields) *core.Event {
	name, input := toolDisplay(f)
	status := "pending"
	if f.Status != nil {
		status = *f.Status
	}
	meta := map[string]string{}
	if f.Kind != nil {
		meta["acp_tool_kind"] = *f.Kind
	}
	if f.Title != nil {
		meta["acp_tool_title"] = *f.Title
	}
	return &core.Event{
		Type: core.EventToolUse, ItemID: f.ToolCallID, ToolCallID: f.ToolCallID,
		ToolName: name, ToolInput: input, ToolInputRaw: rawText(f.RawInput),
		Status: status, Metadata: meta,
	}
}

func toolResultEvent(f toolCallFields, status, text string, err error) *core.Event {
	result := firstNonEmpty(text, toolResultText(f))
	if result == "" && err != nil {
		result = err.Error()
	}
	if result == "" {
		result = status
	}
	return &core.Event{
		Type: core.EventToolUse, ItemID: f.ToolCallID, ToolCallID: f.ToolCallID,
		ToolResult: truncate(result, toolResultLimit), ToolResultRaw: rawText(f.RawOutput),
		Status: status, Err: err,
	}
}

// toolDisplay names a tool call for renderers: the tool's programmatic name
// when the agent gives one, else its title; the input summary is its command
// or paths, else its title.
func toolDisplay(f toolCallFields) (name, input string) {
	title := deref(f.Title)
	name = firstNonEmpty(deref(f.Name), title, deref(f.Kind), "tool")
	input = rawInputSummary(f.RawInput)
	if input == "" {
		var paths []string
		for _, location := range f.Locations {
			paths = append(paths, location.Path)
		}
		input = strings.Join(paths, ", ")
	}
	if input == "" && name != title {
		input = title
	}
	return name, truncate(input, toolInputLimit)
}

func rawInputSummary(raw json.RawMessage) string {
	if !present(raw) {
		return ""
	}
	var input map[string]any
	if json.Unmarshal(raw, &input) != nil {
		return truncate(string(raw), toolInputLimit)
	}
	for _, key := range []string{"command", "cmd"} {
		switch value := input[key].(type) {
		case string:
			return value
		case []any:
			parts := make([]string, 0, len(value))
			for _, part := range value {
				parts = append(parts, fmt.Sprint(part))
			}
			return strings.Join(parts, " ")
		}
	}
	for _, key := range append(append([]string(nil), rawInputPathKeys...), "pattern", "query", "url") {
		if value, ok := input[key].(string); ok && value != "" {
			return value
		}
	}
	return truncate(string(raw), toolInputLimit)
}

func toolResultText(f toolCallFields) string {
	var parts []string
	for _, item := range f.ToolContent {
		switch item.Type {
		case "content":
			if text := contentText(item.Content); text != "" {
				parts = append(parts, text)
			}
		case "diff":
			parts = append(parts, "edited "+item.Path)
		case "terminal":
			parts = append(parts, "terminal "+item.TerminalID)
		}
	}
	if len(parts) > 0 {
		return strings.Join(parts, "\n")
	}
	if present(f.RawOutput) {
		var text string
		if json.Unmarshal(f.RawOutput, &text) == nil {
			return text
		}
		return truncate(string(f.RawOutput), toolResultLimit)
	}
	return ""
}

// contentText renders one ContentBlock as text. Text blocks contribute
// their text; links and embedded resources a reference; media a marker.
func contentText(raw json.RawMessage) string {
	if !present(raw) {
		return ""
	}
	var block struct {
		Type     string `json:"type"`
		Text     string `json:"text"`
		URI      string `json:"uri"`
		Name     string `json:"name"`
		Resource *struct {
			URI  string `json:"uri"`
			Text string `json:"text"`
		} `json:"resource"`
	}
	if json.Unmarshal(raw, &block) != nil {
		return ""
	}
	switch block.Type {
	case "text":
		return block.Text
	case "resource_link":
		return "[" + firstNonEmpty(block.Name, block.URI) + "](" + block.URI + ")"
	case "resource":
		if block.Resource != nil {
			return firstNonEmpty(block.Resource.Text, block.Resource.URI)
		}
	case "image", "audio":
		return "[" + block.Type + "]"
	}
	return ""
}

func renderPlan(entries []planEntry) string {
	var b strings.Builder
	b.WriteString("Plan:")
	for _, entry := range entries {
		mark := "[ ]"
		switch entry.Status {
		case "completed":
			mark = "[x]"
		case "in_progress":
			mark = "[~]"
		}
		b.WriteString("\n" + mark + " " + entry.Content)
	}
	return b.String()
}

func rawText(raw json.RawMessage) string {
	if !present(raw) {
		return ""
	}
	return truncate(string(raw), rawLimit)
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}
