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

// Frames below follow what `doubao -p --output-format stream-json` writes
// (Doubao CLI 2.37): text deltas, the complete message, tool calls as
// assistant/user content blocks and a final result object.
func TestDoubaoStreamMapsRepliesToolsAndResult(t *testing.T) {
	m := newDoubaoStreamMapper()
	var events []*core.Event
	for _, line := range []string{
		`{"type":"system","subtype":"init","session_id":"7301"}`,
		`{"type":"stream_event","session_id":"7301","message_id":"m1","event":{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"Look"}}}`,
		`{"type":"stream_event","session_id":"7301","message_id":"m1","event":{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"ing"}}}`,
		`{"type":"assistant","session_id":"7301","message":{"id":"m1","role":"assistant","content":[{"type":"text","text":"Looking."}]}}`,
		`{"type":"assistant","session_id":"7301","message":{"id":"m1:tool_use:t1","role":"assistant","content":[{"type":"tool_use","id":"t1","name":"Bash","input":{"command":"ls -a"},"input_status":"available"}]}}`,
		`{"type":"user","session_id":"7301","message":{"id":"m1:tool_result:t1","role":"user","content":[{"type":"tool_result","tool_use_id":"t1","is_error":false,"content":[{"type":"text","text":"a.txt"}],"content_status":"available"}]}}`,
		`{"type":"stream_event","session_id":"7301","message_id":"m2","event":{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"Done"}}}`,
		`{"type":"result","subtype":"success","is_error":false,"session_id":"7301","result":{"type":"text","content":"Done: a.txt"},"message_id":"m2"}`,
	} {
		events = append(events, m([]byte(line))...)
	}

	var outputs []string
	var toolStart, toolDone *core.Event
	var final string
	for _, event := range events {
		switch event.Type {
		case core.EventOutput:
			outputs = append(outputs, event.Text)
		case core.EventToolUse:
			if event.Status == "in_progress" {
				toolStart = event
			} else {
				toolDone = event
			}
		case core.EventFinal:
			final = event.Text
		default:
			t.Fatalf("unexpected event %+v", event)
		}
	}
	if want := []string{"Look", "Looking", "Looking.", "Done"}; !reflect.DeepEqual(outputs, want) {
		t.Fatalf("outputs = %q, want %q", outputs, want)
	}
	if toolStart == nil || toolStart.ToolCallID != "t1" || toolStart.ToolName != "Bash" || toolStart.ToolInput != "ls -a" {
		t.Fatalf("tool start = %+v", toolStart)
	}
	if toolDone == nil || toolDone.ToolCallID != "t1" || toolDone.ToolResult != "a.txt" || toolDone.Err != nil {
		t.Fatalf("tool result = %+v", toolDone)
	}
	if final != "Done: a.txt" {
		t.Fatalf("final = %q", final)
	}
	if got := doubaoSessionID([]byte(`{"type":"system","subtype":"init","session_id":"7301"}`)); got != "7301" {
		t.Fatalf("session id = %q", got)
	}
}

func TestDoubaoStreamFallsBackToStreamedTextAndMarksToolErrors(t *testing.T) {
	m := newDoubaoStreamMapper()
	m([]byte(`{"type":"stream_event","message_id":"m1","event":{"type":"content_block_delta","delta":{"type":"text_delta","text":"only streamed"}}}`))
	failed := m([]byte(`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t2","is_error":true,"content":"permission denied"}]}}`))
	if len(failed) != 1 || failed[0].Status != "failed" || failed[0].Err == nil || failed[0].ToolResult != "permission denied" {
		t.Fatalf("failed tool = %+v", failed)
	}
	final := m([]byte(`{"type":"result","subtype":"success","is_error":false,"session_id":"1","result":{"type":"text","content":""}}`))
	if len(final) != 1 || final[0].Type != core.EventFinal || final[0].Text != "only streamed" {
		t.Fatalf("final = %+v", final)
	}
}

func TestDoubaoStreamExplainsFailures(t *testing.T) {
	tests := []struct {
		line string
		want []string
	}{
		{
			`{"type":"result","subtype":"error_during_execution","is_error":true,"session_id":"1","errors":["需要确认"],"error":{"code":"interaction_required"},"permission_denials":[{"tool_name":"Write"}]}`,
			[]string{"需要确认", "less strict approval mode", "Write"},
		},
		{
			`{"type":"result","subtype":"error_during_execution","is_error":true,"errors":["当前未登录"],"error":{"code":"login_required"}}`,
			[]string{"当前未登录", "doubao login"},
		},
		{
			`{"type":"result","subtype":"error_during_execution","is_error":true,"errors":[],"error":{"code":"timed_out"}}`,
			[]string{"Doubao CLI run failed: timed_out"},
		},
	}
	for _, test := range tests {
		events := newDoubaoStreamMapper()([]byte(test.line))
		if len(events) != 1 || events[0].Type != core.EventError {
			t.Fatalf("events for %s = %+v", test.line, events)
		}
		for _, want := range test.want {
			if !strings.Contains(events[0].Err.Error(), want) {
				t.Errorf("error %q lacks %q", events[0].Err, want)
			}
		}
	}
}

func TestDoubaoArgs(t *testing.T) {
	got := doubaoArgs("task", "be brief", "seed-pro", core.ApprovalModeAuto)
	want := []string{"--output-format", "stream-json", "--model", "seed-pro", "--permission-mode", "ask_risky", "-p", "be brief\n\ntask"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("args = %q, want %q", got, want)
	}
	got = doubaoResumeArgs("7301", "next", "be brief", "", core.ApprovalModeYolo)
	want = []string{"--resume", "7301", "--output-format", "stream-json", "--permission-mode", "always_allow", "-p", "next"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("resume args = %q, want %q", got, want)
	}
	if got := doubaoArgs("-", "", "", core.ApprovalModeManual); got[len(got)-1] != "- " || got[len(got)-3] != "ask_always" {
		t.Fatalf("a bare dash prompt must not read standard input: %q", got)
	}
	if got := doubaoSettingsArgs(core.RuntimeSettings{ReasoningEffort: "high"}); !reflect.DeepEqual(got, []string{"--effort", "high"}) {
		t.Fatalf("settings args = %q", got)
	}
}

func TestParseDoubaoModelCatalog(t *testing.T) {
	catalog, err := parseDoubaoModelCatalog([]byte(`{"type":"result","subtype":"success","is_error":false,"result":{"type":"model_list","models":[` +
		`{"id":"seed-lite","name":"Seed Lite","is_default":false,"efforts":[],"default_effort":null},` +
		`{"id":"seed-pro","name":"Seed Pro","is_default":true,"efforts":["low","high"],"default_effort":"high"}]}}`))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(catalog.Models, []string{"seed-lite", "seed-pro"}) || catalog.DefaultModel != "seed-pro" || catalog.DefaultReasoningEffort != "high" {
		t.Fatalf("catalog = %+v", catalog)
	}
	if efforts := catalog.ModelCapabilities["seed-pro"].ReasoningEfforts; len(efforts) != 2 || efforts[1].Value != "high" {
		t.Fatalf("seed-pro efforts = %+v", efforts)
	}
	if _, ok := catalog.ModelCapabilities["seed-lite"]; ok {
		t.Fatal("a model without efforts must not narrow the effort list to nothing")
	}
	if _, err := parseDoubaoModelCatalog([]byte(`{"type":"result","is_error":true,"errors":["当前未登录"]}`)); err == nil || !strings.Contains(err.Error(), "当前未登录") {
		t.Fatalf("failed catalog error = %v", err)
	}
}

// Doubao 2.37 logs to stderr before the result, and the catalog is read with
// stderr merged in.
func TestParseDoubaoModelCatalogSkipsLogLines(t *testing.T) {
	output := `[cli-chat] {"level":"info","eventName":"cli_task_started","meta":{"request_id":"script-1"}}
[cli-chat] {"level":"info","eventName":"cli_device_ready","meta":{"request_id":"script-1"}}
{"type":"result","subtype":"success","is_error":false,"result":{"type":"model_list","models":[{"id":"9","name":"Auto","is_default":true,"efforts":["low","medium","high"],"default_effort":"medium"}]}}
`
	catalog, err := parseDoubaoModelCatalog([]byte(output))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(catalog.Models, []string{"9"}) || catalog.DefaultModel != "9" || catalog.DefaultReasoningEffort != "medium" {
		t.Fatalf("catalog = %+v", catalog)
	}
	if _, err := parseDoubaoModelCatalog([]byte("internal_error: 无法连接后台任务服务\n")); err == nil || !strings.Contains(err.Error(), "parse Doubao model catalog") {
		t.Fatalf("non-JSON output error = %v", err)
	}
}

// fakeDoubao answers `model list --json` and replays a one-shot turn, logging
// each turn's argv so the real subprocess path is exercised end to end.
const fakeDoubao = `#!/bin/sh
if [ "$1" = "model" ]; then
  printf '{"type":"result","subtype":"success","is_error":false,"result":{"type":"model_list","models":[{"id":"seed-pro","name":"Seed Pro","is_default":true,"efforts":["low","high"],"default_effort":"low"}]}}\n'
  exit 0
fi
printf '%s\n' "$*" | tr '\n' ' ' >> "$FAKE_DOUBAO_LOG"
echo >> "$FAKE_DOUBAO_LOG"
session="7301"
while [ $# -gt 0 ]; do
  [ "$1" = "--resume" ] && session="$2"
  shift
done
printf '{"type":"system","subtype":"init","session_id":"%s"}\n' "$session"
printf '{"type":"stream_event","session_id":"%s","message_id":"m1","event":{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"hi"}}}\n' "$session"
printf '{"type":"result","subtype":"success","is_error":false,"session_id":"%s","result":{"type":"text","content":"the whole answer"}}\n' "$session"
`

func TestDoubaoProcessRunsAndResumesItsSession(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script test")
	}
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "doubao"), []byte(fakeDoubao), 0o755); err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(bin, "argv.log")
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("FAKE_DOUBAO_LOG", log)
	agent, err := core.CreateAgent("doubao", map[string]any{"system_prompt": "be brief"})
	if err != nil {
		t.Fatal(err)
	}
	session, err := agent.StartSession(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	settings, ok := core.RuntimeSettingsForSession(session)
	if !ok {
		t.Fatal("Doubao session does not expose runtime settings")
	}
	if current := settings.CurrentRuntimeSettings(); current.Model != "seed-pro" || current.ApprovalMode != core.ApprovalModeManual {
		t.Fatalf("default settings = %+v", current)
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
	for _, want := range []string{"--output-format stream-json", "--model seed-pro", "--permission-mode ask_always", "--effort high", "-p be brief", "first task"} {
		if !strings.Contains(first, want) {
			t.Errorf("first turn lacks %q: %s", want, first)
		}
	}
	if strings.Contains(first, "--resume") {
		t.Errorf("first turn must start a new session: %s", first)
	}
	if !strings.Contains(second, "--resume 7301") || strings.Contains(second, "be brief") || !strings.Contains(second, "second task") {
		t.Errorf("second turn must resume without repeating the system prompt: %s", second)
	}
}
