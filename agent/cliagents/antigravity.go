package cliagents

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"

	"github.com/wangning19940904/AgentMux/agent/cliagent"
	"github.com/wangning19940904/AgentMux/core"
)

// antigravityReasoningEfforts is every value `agy --effort` accepts; which
// ones a model takes depends on the model.
var antigravityReasoningEfforts = []string{"low", "medium", "high", "xhigh", "max"}

// registerAntigravity drives Google's Antigravity CLI (`agy`) through its
// headless mode, `agy --prompt=<prompt> --output-format stream-json`.
// Follow-up turns resume the conversation with `--conversation=<id>`.
//
// agy is a Go program, so every value is passed in `--flag=value` form: a
// prompt that starts with "-" or an empty `--mode=` stays a value.
func registerAntigravity() {
	core.RegisterAgent("antigravity", func(cfg map[string]any) (core.Agent, error) {
		return cliagent.New(cliagent.Spec{
			Name: "antigravity", Binary: "agy",
			Args: antigravityArgs, ResumeArgs: antigravityResumeArgs, SettingsArgs: antigravitySettingsArgs,
			SessionIDFromLine: antigravitySessionID,
			NewEventMapper:    newAntigravityStreamMapper,
			SupportsModel:     true,
			ApprovalModes:     core.ApprovalModeValuesForRuntime("antigravity"), DefaultApprovalMode: core.ApprovalModeAutoEdit,
			ModelCatalogArgs: []string{"models"}, ParseModelCatalog: parseAntigravityModelCatalog,
			EmbeddedModelSettings: antigravityEmbeddedModelSettings,
			ReasoningEfforts:      antigravityReasoningEfforts,
		}, cfg), nil
	})
}

func antigravityArgs(prompt, systemPrompt, model, approvalMode string) []string {
	// Headless mode has no system prompt flag, and a resumed conversation
	// already carries the instructions from its first turn.
	if systemPrompt = strings.TrimSpace(systemPrompt); systemPrompt != "" {
		prompt = systemPrompt + "\n\n" + prompt
	}
	return antigravityTurnArgs(nil, prompt, model, approvalMode)
}

func antigravityResumeArgs(conversationID, prompt, _, model, approvalMode string) []string {
	return antigravityTurnArgs([]string{"--conversation=" + conversationID}, prompt, model, approvalMode)
}

func antigravityTurnArgs(args []string, prompt, model, approvalMode string) []string {
	// A message such as "/model" must reach the agent, not run agy's own
	// slash command.
	args = append(args, "--output-format=stream-json", "--disable-slash-commands")
	if model = strings.TrimSpace(model); model != "" {
		args = append(args, "--model="+model)
	}
	args = append(args, antigravityApprovalArgs(approvalMode)...)
	return append(args, "--prompt="+prompt)
}

// antigravityApprovalArgs maps AgentMux approval modes onto agy's modes.
// Headless mode cannot ask anyone, so a tool that needs a review is denied
// and the turn carries on without it. Since agy 1.5.7 headless runs default
// to auto mode, so manual names the default mode explicitly.
func antigravityApprovalArgs(approvalMode string) []string {
	switch approvalMode {
	case core.ApprovalModeAutoEdit:
		return []string{"--mode=accept-edits"}
	case core.ApprovalModeAuto:
		return []string{"--mode=auto"}
	case core.ApprovalModePlan:
		return []string{"--mode=plan"}
	case core.ApprovalModeYolo:
		return []string{"--dangerously-skip-permissions"}
	default:
		return []string{"--mode="}
	}
}

func antigravitySettingsArgs(settings core.RuntimeSettings) []string {
	effort := strings.TrimSpace(settings.ReasoningEffort)
	if effort == "" || antigravityEmbeddedModelSettings(settings.Model).ReasoningEffort != "" {
		return nil
	}
	return []string{"--effort=" + effort}
}

// antigravityEmbeddedModelSettings recognizes catalog slugs that already fix
// the thinking level, such as `gemini-3.8-flash-medium`.
func antigravityEmbeddedModelSettings(model string) core.RuntimeSettings {
	model = strings.ToLower(strings.TrimSpace(model))
	for _, effort := range antigravityReasoningEfforts {
		if strings.HasSuffix(model, "-"+effort) {
			return core.RuntimeSettings{ReasoningEffort: effort}
		}
	}
	return core.RuntimeSettings{}
}

func antigravitySessionID(line []byte) string {
	var frame antigravityFrame
	if json.Unmarshal(line, &frame) != nil {
		return ""
	}
	switch frame.Event {
	case "init":
		return strings.TrimSpace(firstNonEmpty(frame.ConversationID, frame.Init.ConversationID))
	case "result":
		if frame.Result != nil {
			return strings.TrimSpace(frame.Result.ConversationID)
		}
	}
	return ""
}

var (
	antigravityModelSlug = regexp.MustCompile(`^[a-z0-9][a-z0-9._:/-]*$`)
	antigravityANSI      = regexp.MustCompile(`\x1b\[[0-?]*[ -/]*[@-~]`)
)

// parseAntigravityModelCatalog reads `agy models`, which prints one model per
// line: its slug, then its display name.
func parseAntigravityModelCatalog(output []byte) (cliagent.ModelCatalog, error) {
	catalog := cliagent.ModelCatalog{}
	seen := map[string]bool{}
	text := antigravityANSI.ReplaceAllString(string(output), "")
	for _, raw := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		line := strings.TrimSpace(raw)
		marked := strings.HasPrefix(line, "*") || strings.HasPrefix(line, "●") || strings.HasPrefix(line, ">")
		line = strings.TrimSpace(strings.TrimLeft(line, "*●> "))
		fields := strings.Fields(line)
		if len(fields) == 0 || !antigravityModelSlug.MatchString(fields[0]) || seen[fields[0]] {
			continue
		}
		slug := fields[0]
		seen[slug] = true
		catalog.Models = append(catalog.Models, slug)
		lower := strings.ToLower(line)
		if catalog.DefaultModel == "" && (marked || strings.Contains(lower, "(default)") || strings.Contains(lower, "(current)")) {
			catalog.DefaultModel = slug
		}
	}
	if len(catalog.Models) == 0 {
		return cliagent.ModelCatalog{}, fmt.Errorf("Antigravity model catalog contained no models")
	}
	return catalog, nil
}

type antigravityFrame struct {
	Event          string `json:"event"`
	ConversationID string `json:"conversation_id"`
	Init           struct {
		ConversationID string `json:"conversation_id"`
		Model          string `json:"model"`
	} `json:"init"`
	StepUpdate *antigravityStep   `json:"step_update"`
	Result     *antigravityResult `json:"result"`
}

type antigravityStep struct {
	StepIndex int    `json:"step_index"`
	State     string `json:"state"`
	StepType  string `json:"step_type"`
	ToolName  string `json:"tool_name"`
	TextDelta string `json:"text_delta"`
	ToolInfo  *struct {
		Name       string          `json:"name"`
		Parameters json.RawMessage `json:"parameters"`
		Output     json.RawMessage `json:"output"`
		Error      *struct {
			Type    string `json:"type"`
			Message string `json:"message"`
		} `json:"error"`
	} `json:"tool_info"`
	DurationSeconds float64 `json:"duration_seconds"`
}

type antigravityResult struct {
	ConversationID string            `json:"conversation_id"`
	Status         string            `json:"status"`
	Response       string            `json:"response"`
	Error          string            `json:"error"`
	Usage          *antigravityUsage `json:"usage"`
}

type antigravityUsage struct {
	InputTokens     int64 `json:"input_tokens"`
	OutputTokens    int64 `json:"output_tokens"`
	ThinkingTokens  int64 `json:"thinking_tokens"`
	CacheReadTokens int64 `json:"cache_read_tokens"`
	TotalTokens     int64 `json:"total_tokens"`
}

// antigravityTurns numbers turns so tool call ids stay unique when step
// indexes start again in a later process.
var antigravityTurns atomic.Uint64

// antigravityStreamMapper maps one turn of agy's stream-json output. Reply
// text arrives as deltas on an agent_response step; each output event
// carries the whole step's text so far.
type antigravityStreamMapper struct {
	turn       uint64
	model      string
	replyStep  int
	reply      string
	toolsShown map[int]bool
}

func newAntigravityStreamMapper() cliagent.EventMapper {
	m := &antigravityStreamMapper{turn: antigravityTurns.Add(1), replyStep: -1, toolsShown: map[int]bool{}}
	return m.mapLine
}

func (m *antigravityStreamMapper) mapLine(line []byte) []*core.Event {
	var frame antigravityFrame
	if json.Unmarshal(line, &frame) != nil {
		return nil
	}
	switch frame.Event {
	case "init":
		m.model = strings.TrimSpace(frame.Init.Model)
		return nil
	case "step_update":
		if frame.StepUpdate == nil {
			return nil
		}
		return m.mapStep(*frame.StepUpdate)
	case "result":
		if frame.Result == nil {
			return nil
		}
		return m.mapResult(*frame.Result)
	default:
		return nil
	}
}

func (m *antigravityStreamMapper) mapStep(step antigravityStep) []*core.Event {
	switch step.StepType {
	case "agent_response":
		if step.StepIndex != m.replyStep {
			m.replyStep, m.reply = step.StepIndex, ""
		}
		if step.TextDelta == "" {
			return nil
		}
		m.reply += step.TextDelta
		status := "in_progress"
		if step.State == "DONE" {
			status = "completed"
		}
		return []*core.Event{{Type: core.EventOutput, Text: m.reply, Status: status, Metadata: antigravityMetadata("streaming")}}
	case "tool":
		return m.mapTool(step)
	default:
		return nil
	}
}

func (m *antigravityStreamMapper) mapTool(step antigravityStep) []*core.Event {
	id := "agy-" + strconv.FormatUint(m.turn, 10) + "-" + strconv.Itoa(step.StepIndex)
	name := strings.TrimSpace(step.ToolName)
	var parameters, output json.RawMessage
	var toolErr string
	if info := step.ToolInfo; info != nil {
		name = firstNonEmpty(name, info.Name)
		parameters, output = info.Parameters, info.Output
		if info.Error != nil {
			toolErr = firstNonEmpty(info.Error.Message, info.Error.Type, "tool failed")
		}
	}
	var events []*core.Event
	if !m.toolsShown[step.StepIndex] {
		m.toolsShown[step.StepIndex] = true
		events = append(events, &core.Event{
			Type: core.EventToolUse, ItemID: id, ToolCallID: id, ToolName: name, ToolUse: name,
			ToolInput: truncateCodex(antigravityToolInputSummary(parameters), 600), ToolInputRaw: string(parameters),
			Status: "in_progress", Metadata: antigravityMetadata("started"),
		})
	}
	if step.State != "DONE" {
		return events
	}
	result := antigravityText(output)
	done := &core.Event{
		Type: core.EventToolUse, ItemID: id, ToolCallID: id,
		ToolResult: truncateCodex(firstNonEmpty(toolErr, result), 800), ToolResultRaw: string(output),
		Status: "completed", DurationMs: int64(step.DurationSeconds * 1000), Metadata: antigravityMetadata("completed"),
	}
	if toolErr != "" {
		done.Status = "failed"
		done.Err = errors.New(toolErr)
	}
	return append(events, done)
}

func (m *antigravityStreamMapper) mapResult(result antigravityResult) []*core.Event {
	if result.Status != "SUCCESS" {
		return []*core.Event{{Type: core.EventError, Err: errors.New(antigravityFailure(result)), Metadata: antigravityMetadata("failed")}}
	}
	var events []*core.Event
	if usage := result.Usage.turnUsage(m.model); usage != nil {
		events = append(events, &core.Event{Type: core.EventModelResponse, Status: "completed", Usage: usage, Metadata: antigravityMetadata("completed")})
	}
	text := strings.TrimRight(result.Response, " \t\r\n")
	if strings.TrimSpace(text) == "" {
		text = m.reply
	}
	return append(events, &core.Event{Type: core.EventFinal, Text: text, Final: true, Metadata: antigravityMetadata("completed")})
}

func (u *antigravityUsage) turnUsage(model string) *core.TurnUsage {
	if u == nil || (u.InputTokens == 0 && u.OutputTokens == 0 && u.TotalTokens == 0) {
		return nil
	}
	usage := &core.TurnUsage{
		Model: model, RequestedModel: model, ResolvedModel: model,
		InputTokens: u.InputTokens, OutputTokens: u.OutputTokens, TotalTokens: u.TotalTokens,
		CacheReadTokens: u.CacheReadTokens, ReasoningTokens: u.ThinkingTokens,
	}
	if usage.TotalTokens == 0 {
		usage.TotalTokens = usage.InputTokens + usage.OutputTokens + usage.ReasoningTokens
	}
	return usage
}

// antigravityFailure explains a turn that did not succeed, adding what to do
// when agy has no sign-in.
func antigravityFailure(result antigravityResult) string {
	message := strings.TrimSpace(result.Error)
	if message == "" {
		message = "Antigravity CLI run ended with status " + firstNonEmpty(result.Status, "unknown")
	}
	if strings.Contains(strings.ToLower(message), "authentication required") {
		message += " (run `agy` once in a terminal on this machine to sign in)"
	}
	return message
}

func antigravityToolInputSummary(raw json.RawMessage) string {
	var input map[string]any
	if json.Unmarshal(raw, &input) == nil {
		if summary := firstString(input, "command", "CommandLine", "cmd", "file_path", "AbsolutePath", "path", "pattern", "Query", "query", "url", "Url"); summary != "" {
			return summary
		}
	}
	return string(raw)
}

// antigravityText reads a tool output that is a string or any JSON value.
func antigravityText(raw json.RawMessage) string {
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return text
	}
	return string(raw)
}

func antigravityMetadata(lifecycle string) map[string]string {
	return map[string]string{
		"runtime": "antigravity", "transport": "agy-stream-json",
		"coverage": "native", "lifecycle": lifecycle,
	}
}
