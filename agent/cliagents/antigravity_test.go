package cliagents

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/wangning19940904/AgentMux/core"
)

// Frames below follow the stream-json events documented for agy's headless
// mode (antigravity.google/docs/cli/headless): init, step_update and result.
func TestAntigravityStreamMapsRepliesToolsUsageAndResult(t *testing.T) {
	m := newAntigravityStreamMapper()
	var events []*core.Event
	for _, line := range []string{
		`{"event":"init","conversation_id":"055a398f-db14-4c5f-abbb-1bf03f8120a7","init":{"cwd":"/repo","tools":["run_command"],"permission_mode":"request-review","model":"gemini-3.8-pro"}}`,
		`{"event":"step_update","step_update":{"conversation_id":"055a","step_index":0,"state":"DONE","step_type":"user_input"}}`,
		`{"event":"step_update","step_update":{"conversation_id":"055a","step_index":1,"state":"ACTIVE","step_type":"agent_response","text_delta":"Check"}}`,
		`{"event":"step_update","step_update":{"conversation_id":"055a","step_index":1,"state":"DONE","step_type":"agent_response","text_delta":"ing."}}`,
		`{"event":"step_update","step_update":{"conversation_id":"055a","step_index":2,"state":"ACTIVE","step_type":"tool","tool_name":"run_command","tool_info":{"name":"run_command","parameters":{"CommandLine":"ls -a"}}}}`,
		`{"event":"step_update","step_update":{"conversation_id":"055a","step_index":2,"state":"DONE","step_type":"tool","tool_name":"run_command","duration_seconds":0.5,"tool_info":{"name":"run_command","parameters":{"CommandLine":"ls -a"},"output":"a.txt"}}}`,
		`{"event":"step_update","step_update":{"conversation_id":"055a","step_index":3,"state":"DONE","step_type":"agent_response","text_delta":"Done"}}`,
		`{"event":"result","result":{"conversation_id":"055a398f-db14-4c5f-abbb-1bf03f8120a7","status":"SUCCESS","response":"Done: a.txt\n","duration_seconds":3.2,"num_turns":1,"usage":{"input_tokens":100,"output_tokens":20,"thinking_tokens":5,"cache_read_tokens":40,"total_tokens":125}}}`,
	} {
		events = append(events, m([]byte(line))...)
	}

	var outputs []string
	var tools []*core.Event
	var usage *core.TurnUsage
	var final string
	for _, event := range events {
		switch event.Type {
		case core.EventOutput:
			outputs = append(outputs, event.Text)
		case core.EventToolUse:
			tools = append(tools, event)
		case core.EventModelResponse:
			usage = event.Usage
		case core.EventFinal:
			final = event.Text
		default:
			t.Fatalf("unexpected event %+v", event)
		}
	}
	if want := []string{"Check", "Checking.", "Done"}; !reflect.DeepEqual(outputs, want) {
		t.Fatalf("outputs = %q, want %q", outputs, want)
	}
	if len(tools) != 2 || tools[0].Status != "in_progress" || tools[0].ToolName != "run_command" || tools[0].ToolInput != "ls -a" ||
		tools[1].Status != "completed" || tools[1].ToolResult != "a.txt" || tools[1].DurationMs != 500 || tools[0].ToolCallID != tools[1].ToolCallID {
		t.Fatalf("tool events = %+v / %+v", tools[0], tools[len(tools)-1])
	}
	if usage == nil || usage.TotalTokens != 125 || usage.ReasoningTokens != 5 || usage.CacheReadTokens != 40 || usage.Model != "gemini-3.8-pro" {
		t.Fatalf("usage = %+v", usage)
	}
	if final != "Done: a.txt" {
		t.Fatalf("final = %q", final)
	}
	if got := antigravitySessionID([]byte(`{"event":"init","conversation_id":"055a398f","init":{}}`)); got != "055a398f" {
		t.Fatalf("session id = %q", got)
	}
}

func TestAntigravityStreamReportsToolAndRunFailures(t *testing.T) {
	m := newAntigravityStreamMapper()
	failed := m([]byte(`{"event":"step_update","step_update":{"step_index":4,"state":"DONE","step_type":"tool","tool_name":"write_file","tool_info":{"name":"write_file","parameters":{"file_path":"/etc/hosts"},"error":{"type":"PERMISSION","message":"denied by policy"}}}}`))
	if len(failed) != 2 || failed[1].Status != "failed" || failed[1].Err == nil || failed[1].ToolResult != "denied by policy" || failed[0].ToolInput != "/etc/hosts" {
		t.Fatalf("failed tool = %+v", failed)
	}
	for line, want := range map[string]string{
		`{"event":"result","result":{"conversation_id":"","status":"ERROR","response":"","error":"invalid model selection: nope"}}`: "invalid model selection: nope",
		`{"event":"result","result":{"status":"ERROR","error":"authentication required"}}`:                                          "run `agy` once in a terminal",
		`{"event":"result","result":{"status":"INTERRUPTED"}}`:                                                                      "status INTERRUPTED",
	} {
		events := newAntigravityStreamMapper()([]byte(line))
		if len(events) != 1 || events[0].Type != core.EventError || !strings.Contains(events[0].Err.Error(), want) {
			t.Fatalf("events for %s = %+v", line, events)
		}
	}
	// With no response in the result, the streamed reply is the answer.
	m = newAntigravityStreamMapper()
	m([]byte(`{"event":"step_update","step_update":{"step_index":1,"state":"ACTIVE","step_type":"agent_response","text_delta":"streamed"}}`))
	final := m([]byte(`{"event":"result","result":{"status":"SUCCESS","response":""}}`))
	if len(final) != 1 || final[0].Type != core.EventFinal || final[0].Text != "streamed" {
		t.Fatalf("final = %+v", final)
	}
}

func TestAntigravityArgs(t *testing.T) {
	got := antigravityArgs("-v please", "be brief", "gemini-3.8-pro", core.ApprovalModeAutoEdit)
	want := []string{"--output-format=stream-json", "--disable-slash-commands", "--model=gemini-3.8-pro", "--mode=accept-edits", "--prompt=be brief\n\n-v please"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("args = %q, want %q", got, want)
	}
	got = antigravityResumeArgs("055a", "next", "be brief", "", core.ApprovalModeYolo)
	want = []string{"--conversation=055a", "--output-format=stream-json", "--disable-slash-commands", "--dangerously-skip-permissions", "--prompt=next"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("resume args = %q, want %q", got, want)
	}
	for mode, flag := range map[string]string{
		core.ApprovalModeManual: "--mode=", core.ApprovalModeAuto: "--mode=auto", core.ApprovalModePlan: "--mode=plan",
	} {
		if args := antigravityApprovalArgs(mode); !reflect.DeepEqual(args, []string{flag}) {
			t.Errorf("approval %s = %q, want %q", mode, args, flag)
		}
	}
	if got := antigravitySettingsArgs(core.RuntimeSettings{Model: "gemini-3.8-pro", ReasoningEffort: "high"}); !reflect.DeepEqual(got, []string{"--effort=high"}) {
		t.Fatalf("settings args = %q", got)
	}
	if got := antigravitySettingsArgs(core.RuntimeSettings{Model: "gemini-3.8-flash-medium", ReasoningEffort: "medium"}); got != nil {
		t.Fatalf("a model slug that fixes the effort must not get --effort: %q", got)
	}
}

func TestParseAntigravityModelCatalog(t *testing.T) {
	catalog, err := parseAntigravityModelCatalog([]byte("Available models:\n" +
		"  gemini-3.8-pro                 Gemini 3.8 Pro\n" +
		"* gemini-3.8-flash-medium        Gemini 3.8 Flash (Medium)\n" +
		"  claude-sonnet-5-5              Claude Sonnet 5.5\n" +
		"...\n"))
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"gemini-3.8-pro", "gemini-3.8-flash-medium", "claude-sonnet-5-5"}; !reflect.DeepEqual(catalog.Models, want) {
		t.Fatalf("models = %q, want %q", catalog.Models, want)
	}
	if catalog.DefaultModel != "gemini-3.8-flash-medium" {
		t.Fatalf("default = %q", catalog.DefaultModel)
	}
	if got := antigravityEmbeddedModelSettings("gemini-3.8-flash-medium").ReasoningEffort; got != "medium" {
		t.Fatalf("embedded effort = %q", got)
	}
	if _, err := parseAntigravityModelCatalog([]byte("Error: authentication required\n")); err == nil {
		t.Fatal("an error message must not parse as a model list")
	}
}

// fakeAgy answers `agy models` and replays a headless turn, logging each
// turn's argv so the real subprocess path is exercised end to end.
const fakeAgy = `#!/bin/sh
if [ "$1" = "models" ]; then
  printf 'gemini-3.8-pro    Gemini 3.8 Pro\n'
  exit 0
fi
for arg in "$@"; do printf '[%s]' "$arg" | tr '\n' ' ' >> "$FAKE_AGY_LOG"; done
echo >> "$FAKE_AGY_LOG"
conversation="conv-1"
for arg in "$@"; do
  case "$arg" in --conversation=*) conversation="${arg#--conversation=}" ;; esac
done
printf '{"event":"init","conversation_id":"%s","init":{"cwd":"/repo","permission_mode":"request-review"}}\n' "$conversation"
printf '{"event":"step_update","step_update":{"conversation_id":"%s","step_index":1,"state":"DONE","step_type":"agent_response","text_delta":"hi"}}\n' "$conversation"
printf '{"event":"result","result":{"conversation_id":"%s","status":"SUCCESS","response":"the whole answer\\n","num_turns":1}}\n' "$conversation"
`

func TestAntigravityProcessRunsAndResumesItsConversation(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script test")
	}
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "agy"), []byte(fakeAgy), 0o755); err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(bin, "argv.log")
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("FAKE_AGY_LOG", log)
	agent, err := core.CreateAgent("antigravity", map[string]any{"system_prompt": "be brief"})
	if err != nil {
		t.Fatal(err)
	}
	session, err := agent.StartSession(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	settings, ok := core.RuntimeSettingsForSession(session)
	if !ok {
		t.Fatal("Antigravity session does not expose runtime settings")
	}
	// agy marks no default model, so agy keeps choosing its own until one is
	// picked from the live catalog.
	if current := settings.CurrentRuntimeSettings(); current.Model != "" || current.ApprovalMode != core.ApprovalModeAutoEdit {
		t.Fatalf("default settings = %+v", current)
	}
	if models := settings.RuntimeSettingsCapabilities().Models; len(models) != 1 || models[0].Value != "gemini-3.8-pro" {
		t.Fatalf("models = %+v", models)
	}
	if err := settings.SetRuntimeSetting(core.RuntimeSettingModel, "gemini-3.8-pro"); err != nil {
		t.Fatal(err)
	}
	if err := settings.SetRuntimeSetting(core.RuntimeSettingReasoningEffort, "high"); err != nil {
		t.Fatal(err)
	}

	var final string
	for _, event := range collect(t, session, "first task") {
		switch event.Type {
		case core.EventFinal:
			final = event.Text
		case core.EventError:
			t.Fatalf("unexpected error: %v", event.Err)
		}
	}
	if final != "the whole answer" {
		t.Fatalf("final = %q", final)
	}
	collect(t, session, "second task")

	data, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(lines) != 2 {
		t.Fatalf("argv log = %q", data)
	}
	first, second := lines[0], lines[1]
	for _, want := range []string{"[--output-format=stream-json]", "[--disable-slash-commands]", "[--model=gemini-3.8-pro]", "[--mode=accept-edits]", "[--effort=high]", "[--prompt=be brief"} {
		if !strings.Contains(first, want) {
			t.Errorf("first turn lacks %q: %s", want, first)
		}
	}
	if strings.Contains(first, "--conversation") {
		t.Errorf("first turn must start a new conversation: %s", first)
	}
	if !strings.Contains(second, "[--conversation=conv-1]") || strings.Contains(second, "be brief") || !strings.Contains(second, "[--prompt=second task]") {
		t.Errorf("second turn must resume without repeating the system prompt: %s", second)
	}
}
