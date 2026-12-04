package cliagents

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/wangning19940904/AgentMux/agent/cliagent"
	"github.com/wangning19940904/AgentMux/core"
)

// doubaoReasoningEfforts is every value `doubao --effort` accepts. The live
// model catalog narrows it to what each model supports.
var doubaoReasoningEfforts = []string{"none", "minimal", "low", "medium", "high", "xhigh", "max"}

// registerDoubao drives ByteDance's Doubao CLI (@bytedance/doubao-cli)
// through its one-shot mode, `doubao -p <prompt> --output-format stream-json`.
// Follow-up turns resume the Doubao session with `--resume <session-id>`.
//
// The process runs in the conversation's work directory, which Doubao uses
// as its read-write workspace, so `-C` is not needed.
func registerDoubao() {
	core.RegisterAgent("doubao", func(cfg map[string]any) (core.Agent, error) {
		return cliagent.New(cliagent.Spec{
			Name: "doubao", Binary: "doubao",
			Args: doubaoArgs, ResumeArgs: doubaoResumeArgs, SettingsArgs: doubaoSettingsArgs,
			SessionIDFromLine: doubaoSessionID,
			NewEventMapper:    newDoubaoStreamMapper,
			SupportsModel:     true,
			ApprovalModes:     core.ApprovalModeValuesForRuntime("doubao"), DefaultApprovalMode: core.ApprovalModeManual,
			ModelCatalogArgs: []string{"model", "list", "--json"}, ParseModelCatalog: parseDoubaoModelCatalog,
			ReasoningEfforts: doubaoReasoningEfforts,
		}, cfg), nil
	})
}

func doubaoArgs(prompt, systemPrompt, model, approvalMode string) []string {
	// One-shot mode has no system prompt flag, and a resumed session already
	// carries the instructions from its first turn.
	if systemPrompt = strings.TrimSpace(systemPrompt); systemPrompt != "" {
		prompt = systemPrompt + "\n\n" + prompt
	}
	return doubaoTurnArgs(nil, prompt, model, approvalMode)
}

func doubaoResumeArgs(sessionID, prompt, _, model, approvalMode string) []string {
	return doubaoTurnArgs([]string{"--resume", sessionID}, prompt, model, approvalMode)
}

func doubaoTurnArgs(args []string, prompt, model, approvalMode string) []string {
	args = append(args, "--output-format", "stream-json")
	if model = strings.TrimSpace(model); model != "" {
		args = append(args, "--model", model)
	}
	args = append(args, "--permission-mode", doubaoPermissionMode(approvalMode))
	// `-p -` reads the prompt from standard input instead.
	if prompt == "-" {
		prompt = "- "
	}
	return append(args, "-p", prompt)
}

// doubaoPermissionMode maps AgentMux approval modes onto Doubao's
// permission modes. One-shot mode has nobody to answer a confirmation, so an
// action that needs one ends the turn with `interaction_required` instead of
// waiting.
func doubaoPermissionMode(approvalMode string) string {
	switch approvalMode {
	case core.ApprovalModeAuto:
		return "ask_risky"
	case core.ApprovalModeYolo:
		return "always_allow"
	default:
		return "ask_always"
	}
}

func doubaoSettingsArgs(settings core.RuntimeSettings) []string {
	if effort := strings.TrimSpace(settings.ReasoningEffort); effort != "" {
		return []string{"--effort", effort}
	}
	return nil
}

// doubaoSessionID reads the session id from the `system/init` frame, or from
// the final `result` frame of a run that failed before init.
func doubaoSessionID(line []byte) string {
	var frame struct {
		Type      string `json:"type"`
		Subtype   string `json:"subtype"`
		SessionID string `json:"session_id"`
	}
	if json.Unmarshal(line, &frame) != nil {
		return ""
	}
	if (frame.Type == "system" && frame.Subtype == "init") || frame.Type == "result" {
		return strings.TrimSpace(frame.SessionID)
	}
	return ""
}

func parseDoubaoModelCatalog(output []byte) (cliagent.ModelCatalog, error) {
	var payload struct {
		IsError bool     `json:"is_error"`
		Errors  []string `json:"errors"`
		Result  struct {
			Models []struct {
				ID            string   `json:"id"`
				IsDefault     bool     `json:"is_default"`
				Efforts       []string `json:"efforts"`
				DefaultEffort string   `json:"default_effort"`
			} `json:"models"`
		} `json:"result"`
	}
	if err := json.Unmarshal(doubaoResultLine(output), &payload); err != nil {
		return cliagent.ModelCatalog{}, fmt.Errorf("parse Doubao model catalog: %w", err)
	}
	if payload.IsError {
		return cliagent.ModelCatalog{}, fmt.Errorf("Doubao model catalog: %s", firstNonEmpty(strings.Join(payload.Errors, "; "), "request failed"))
	}
	catalog := cliagent.ModelCatalog{ModelCapabilities: map[string]cliagent.ModelRuntimeCapabilities{}}
	for _, model := range payload.Result.Models {
		id := strings.TrimSpace(model.ID)
		if id == "" {
			continue
		}
		catalog.Models = append(catalog.Models, id)
		if len(model.Efforts) > 0 {
			catalog.ModelCapabilities[id] = cliagent.ModelRuntimeCapabilities{ReasoningEfforts: core.RuntimeOptions(model.Efforts)}
		}
		if model.IsDefault && catalog.DefaultModel == "" {
			catalog.DefaultModel = id
			catalog.DefaultReasoningEffort = strings.TrimSpace(model.DefaultEffort)
		}
	}
	if len(catalog.Models) == 0 {
		return cliagent.ModelCatalog{}, fmt.Errorf("Doubao model catalog contained no models")
	}
	return catalog, nil
}

// doubaoResultLine picks the `{"type":"result",…}` line out of a Doubao
// command's output. The catalog is read with stderr merged in, and Doubao
// 2.37 logs lines such as `[cli-chat] {"level":"info",…}` there first.
// Without such a line the whole output is returned, so the parse error
// still shows what the CLI printed.
func doubaoResultLine(output []byte) []byte {
	lines := strings.Split(string(output), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		if !strings.HasPrefix(line, "{") {
			continue
		}
		var frame struct {
			Type string `json:"type"`
		}
		if json.Unmarshal([]byte(line), &frame) == nil && frame.Type == "result" {
			return []byte(line)
		}
	}
	return output
}

// doubaoStreamMapper maps one turn of Doubao's stream-json output. Text
// arrives as deltas and then as the complete message; each output event
// carries the whole message so far.
type doubaoStreamMapper struct {
	messageID string
	text      string
}

func newDoubaoStreamMapper() cliagent.EventMapper {
	return (&doubaoStreamMapper{}).mapLine
}

type doubaoFrame struct {
	Type    string `json:"type"`
	Subtype string `json:"subtype"`
	// stream_event
	MessageID string `json:"message_id"`
	Event     struct {
		Type  string `json:"type"`
		Delta struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"delta"`
	} `json:"event"`
	// assistant and user
	Message struct {
		ID      string          `json:"id"`
		Content []doubaoContent `json:"content"`
	} `json:"message"`
	// result
	IsError bool            `json:"is_error"`
	Result  json.RawMessage `json:"result"`
	Errors  []string        `json:"errors"`
	Error   struct {
		Code string `json:"code"`
	} `json:"error"`
	PermissionDenials []struct {
		ToolName string `json:"tool_name"`
	} `json:"permission_denials"`
}

type doubaoContent struct {
	Type          string          `json:"type"`
	Text          string          `json:"text"`
	ID            string          `json:"id"`
	Name          string          `json:"name"`
	Input         json.RawMessage `json:"input"`
	ToolUseID     string          `json:"tool_use_id"`
	IsError       bool            `json:"is_error"`
	Content       json.RawMessage `json:"content"`
	ContentStatus string          `json:"content_status"`
}

func (m *doubaoStreamMapper) mapLine(line []byte) []*core.Event {
	var frame doubaoFrame
	if json.Unmarshal(line, &frame) != nil {
		return nil
	}
	switch frame.Type {
	case "stream_event":
		if frame.Event.Type != "content_block_delta" || frame.Event.Delta.Type != "text_delta" || frame.Event.Delta.Text == "" {
			return nil
		}
		m.startMessage(frame.MessageID)
		m.text += frame.Event.Delta.Text
		return []*core.Event{{Type: core.EventOutput, Text: m.text, Status: "in_progress", Metadata: doubaoMetadata("streaming")}}
	case "assistant":
		return m.mapAssistant(frame)
	case "user":
		return doubaoToolResults(frame)
	case "result":
		return m.mapResult(frame)
	default:
		return nil
	}
}

// startMessage resets the reply buffer when a new message begins, so text
// written before a tool call is not repeated in front of the next message.
func (m *doubaoStreamMapper) startMessage(id string) {
	if id != m.messageID {
		m.messageID, m.text = id, ""
	}
}

func (m *doubaoStreamMapper) mapAssistant(frame doubaoFrame) []*core.Event {
	var events []*core.Event
	var text strings.Builder
	for _, block := range frame.Message.Content {
		switch block.Type {
		case "text":
			text.WriteString(block.Text)
		case "tool_use":
			input := string(block.Input)
			events = append(events, &core.Event{
				Type: core.EventToolUse, ItemID: block.ID, ToolCallID: block.ID, ToolName: block.Name, ToolUse: block.Name,
				ToolInput: truncateCodex(doubaoToolInputSummary(block.Input), 600), ToolInputRaw: input,
				Status: "in_progress", Metadata: doubaoMetadata("started"),
			})
		}
	}
	if text.Len() > 0 {
		// The complete message is authoritative over the deltas before it.
		m.startMessage(frame.Message.ID)
		m.text = text.String()
		events = append(events, &core.Event{Type: core.EventOutput, Text: m.text, Status: "completed", Metadata: doubaoMetadata("completed")})
	}
	return events
}

func doubaoToolResults(frame doubaoFrame) []*core.Event {
	var events []*core.Event
	for _, block := range frame.Message.Content {
		if block.Type != "tool_result" {
			continue
		}
		result := doubaoToolResultText(block)
		event := &core.Event{
			Type: core.EventToolUse, ItemID: block.ToolUseID, ToolCallID: block.ToolUseID,
			ToolResult: truncateCodex(result, 800), ToolResultRaw: string(block.Content),
			Status: "completed", Metadata: doubaoMetadata("completed"),
		}
		if block.IsError {
			event.Status = "failed"
			event.Err = errors.New(firstNonEmpty(result, "tool failed"))
		}
		events = append(events, event)
	}
	return events
}

func (m *doubaoStreamMapper) mapResult(frame doubaoFrame) []*core.Event {
	if frame.IsError || frame.Subtype == "error_during_execution" {
		return []*core.Event{{Type: core.EventError, Err: errors.New(doubaoFailure(frame)), Metadata: doubaoMetadata("failed")}}
	}
	text := doubaoResultText(frame.Result)
	if strings.TrimSpace(text) == "" {
		text = m.text
	}
	return []*core.Event{{Type: core.EventFinal, Text: text, Final: true, Metadata: doubaoMetadata("completed")}}
}

// doubaoResultText reads the final reply, `{"type":"text","content":"..."}`,
// tolerating a plain string.
func doubaoResultText(raw json.RawMessage) string {
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return text
	}
	var result struct {
		Content string `json:"content"`
	}
	if json.Unmarshal(raw, &result) == nil {
		return result.Content
	}
	return ""
}

// doubaoFailure explains a failed run, adding what to do for the failures
// that AgentMux settings or a login can fix.
func doubaoFailure(frame doubaoFrame) string {
	var message []string
	for _, item := range frame.Errors {
		if item = strings.TrimSpace(item); item != "" {
			message = append(message, item)
		}
	}
	text := strings.Join(message, "; ")
	switch frame.Error.Code {
	case "interaction_required":
		var tools []string
		for _, denial := range frame.PermissionDenials {
			if name := strings.TrimSpace(denial.ToolName); name != "" {
				tools = append(tools, name)
			}
		}
		hint := "Doubao CLI needed a confirmation that a non-interactive run cannot give; choose a less strict approval mode for this Agent"
		if len(tools) > 0 {
			hint += " (blocked: " + strings.Join(tools, ", ") + ")"
		}
		text = joinDoubaoMessages(text, hint)
	case "login_required", "auth_unavailable", "enterprise_required":
		text = joinDoubaoMessages(text, "run `doubao login` on this machine to sign in to Doubao CLI")
	}
	if text == "" {
		text = "Doubao CLI run failed"
		if frame.Error.Code != "" {
			text += ": " + frame.Error.Code
		}
	}
	return text
}

func joinDoubaoMessages(first, second string) string {
	if first == "" {
		return second
	}
	return first + " (" + second + ")"
}

// doubaoToolInputSummary picks the field a person reads first, falling back
// to the whole input.
func doubaoToolInputSummary(raw json.RawMessage) string {
	var input map[string]any
	if json.Unmarshal(raw, &input) == nil {
		if summary := firstString(input, "command", "cmd", "file_path", "path", "pattern", "query", "url", "description"); summary != "" {
			return summary
		}
	}
	return string(raw)
}

func doubaoToolResultText(block doubaoContent) string {
	switch block.ContentStatus {
	case "unavailable":
		return "(result unavailable)"
	case "truncated":
		return "(result too large to show)"
	}
	var text string
	if json.Unmarshal(block.Content, &text) == nil {
		return text
	}
	var parts []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(block.Content, &parts) == nil {
		var out []string
		for _, part := range parts {
			if part.Text != "" {
				out = append(out, part.Text)
			}
		}
		return strings.Join(out, "\n")
	}
	return string(block.Content)
}

func doubaoMetadata(lifecycle string) map[string]string {
	return map[string]string{
		"runtime": "doubao", "transport": "doubao-stream-json",
		"coverage": "native", "lifecycle": lifecycle,
	}
}
