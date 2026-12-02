package claudecode

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// The fake claude below replays the stdio permission protocol as Claude Code
// 2.1.330 spoke it when probed (docs/architecture/claude-permission-relay.md).
// The test binary plays it: installRelayClaude puts a `claude` script on PATH
// that re-executes this binary with fakeClaudeEnv set, and TestMain hands
// control to fakeClaudeMain.

const fakeClaudeEnv = "AGENTMUX_FAKE_CLAUDE"

func TestMain(m *testing.M) {
	if os.Getenv(fakeClaudeEnv) == "1" {
		os.Exit(fakeClaudeMain())
	}
	os.Exit(m.Run())
}

// installRelayClaude installs the fake for one scenario and returns the path
// of its log: one JSON object per line, {"args":[...]} per run and
// {"stdin":...} per line read.
func installRelayClaude(t *testing.T, scenario, version string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("shell mock is unix-only")
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	logPath := filepath.Join(bin, "log.jsonl")
	script := fmt.Sprintf("#!/bin/sh\nexec env %s=1 FAKE_CLAUDE_SCENARIO=%q FAKE_CLAUDE_VERSION=%q FAKE_CLAUDE_LOG=%q %q \"$@\"\n",
		fakeClaudeEnv, scenario, version, logPath, self)
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	return logPath
}

type fakeLogEntry struct {
	Args  []string        `json:"args,omitempty"`
	Stdin json.RawMessage `json:"stdin,omitempty"`
}

func readFakeLog(t *testing.T, path string) []fakeLogEntry {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var out []fakeLogEntry
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		var entry fakeLogEntry
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			t.Fatalf("log line %q: %v", line, err)
		}
		out = append(out, entry)
	}
	return out
}

// turnArgs returns the args of each turn run (not --version or the model
// catalog probe).
func turnArgs(entries []fakeLogEntry) [][]string {
	var out [][]string
	for _, entry := range entries {
		if entry.Args != nil && !slices.Contains(entry.Args, "--version") && !slices.Contains(entry.Args, "--no-session-persistence") {
			out = append(out, entry.Args)
		}
	}
	return out
}

// permissionResponses returns the "response" bodies of control_responses the
// host sent for can_use_tool requests (request ids starting with "req-").
func permissionResponses(t *testing.T, entries []fakeLogEntry) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, entry := range entries {
		var msg struct {
			Type     string `json:"type"`
			Response struct {
				RequestID string         `json:"request_id"`
				Response  map[string]any `json:"response"`
			} `json:"response"`
		}
		if json.Unmarshal(entry.Stdin, &msg) == nil && msg.Type == "control_response" && strings.HasPrefix(msg.Response.RequestID, "req-") {
			out = append(out, msg.Response.Response)
		}
	}
	return out
}

func fakeClaudeMain() int {
	logFile, err := os.OpenFile(os.Getenv("FAKE_CLAUDE_LOG"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return 3
	}
	defer logFile.Close()
	logJSON := func(v any) {
		data, _ := json.Marshal(v)
		_, _ = logFile.Write(append(data, '\n'))
	}
	args := os.Args[1:]
	logJSON(map[string]any{"args": args})
	out := bufio.NewWriter(os.Stdout)
	emit := func(line string) {
		_, _ = out.WriteString(line + "\n")
		_ = out.Flush()
	}
	if slices.Contains(args, "--version") {
		emit(os.Getenv("FAKE_CLAUDE_VERSION") + " (Claude Code)")
		return 0
	}
	scenario := os.Getenv("FAKE_CLAUDE_SCENARIO")
	if !slices.Contains(args, "--input-format") {
		// One-shot --print mode: the prompt is the last argument.
		emit(`{"type":"system","subtype":"init","session_id":"native-legacy"}`)
		emit(`{"type":"assistant","uuid":"a1","message":{"role":"assistant","model":"claude-test","content":[{"type":"text","text":"legacy: ` + args[len(args)-1] + `"}],"usage":{"input_tokens":3,"output_tokens":2}},"session_id":"native-legacy"}`)
		emit(`{"type":"result","subtype":"success","result":"legacy: ` + args[len(args)-1] + `","session_id":"native-legacy"}`)
		return 0
	}

	in := bufio.NewScanner(os.Stdin)
	in.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	type message struct {
		Type      string          `json:"type"`
		RequestID string          `json:"request_id"`
		Request   map[string]any  `json:"request"`
		Response  json.RawMessage `json:"response"`
	}
	next := func() (message, bool) {
		if !in.Scan() {
			return message{}, false
		}
		logJSON(map[string]any{"stdin": json.RawMessage(append([]byte(nil), in.Bytes()...))})
		var msg message
		_ = json.Unmarshal(in.Bytes(), &msg)
		return msg, true
	}
	// waitResponse reads until the host answers requestID; an interrupt
	// arriving first cancels the request the way Claude does.
	waitResponse := func(requestID string) (map[string]any, string) {
		for {
			msg, ok := next()
			if !ok {
				return nil, "eof"
			}
			if msg.Type == "control_request" && msg.Request["subtype"] == "interrupt" {
				emit(`{"type":"control_cancel_request","request_id":"` + requestID + `"}`)
				emit(`{"type":"control_response","response":{"subtype":"success","request_id":"` + msg.RequestID + `","response":{"still_queued":[]}}}`)
				return nil, "interrupted"
			}
			if msg.Type != "control_response" {
				continue
			}
			var resp struct {
				Subtype   string         `json:"subtype"`
				RequestID string         `json:"request_id"`
				Response  map[string]any `json:"response"`
			}
			_ = json.Unmarshal(msg.Response, &resp)
			if resp.RequestID == requestID {
				return resp.Response, ""
			}
		}
	}
	result := func(text string, isError bool) {
		data, _ := json.Marshal(map[string]any{"type": "result", "subtype": "success", "is_error": isError, "result": text, "session_id": "native-1"})
		emit(string(data))
	}
	waitEOF := func() int {
		for {
			if _, ok := next(); !ok {
				return 0
			}
		}
	}

	for {
		msg, ok := next()
		if !ok {
			return 0
		}
		switch {
		case msg.Type == "control_request" && msg.Request["subtype"] == "initialize":
			emit(`{"type":"control_response","response":{"subtype":"success","request_id":"` + msg.RequestID + `","response":{"commands":[],"models":[{"value":"sonnet","displayName":"Sonnet"}]}}}`)
			continue
		case msg.Type != "user":
			continue
		}
		emit(`{"type":"system","subtype":"init","session_id":"native-1","permissionMode":"default"}`)
		switch scenario {
		case "plain":
			emit(`{"type":"stream_event","event":{"type":"content_block_delta","delta":{"type":"text_delta","text":"hel"}},"session_id":"native-1"}`)
			emit(`{"type":"assistant","uuid":"a1","message":{"role":"assistant","model":"claude-test","content":[{"type":"text","text":"hello"}],"usage":{"input_tokens":3,"output_tokens":2}},"session_id":"native-1"}`)
			result("hello", false)
			return waitEOF()
		case "unknown-control":
			emit(`{"type":"control_request","request_id":"hook-1","request":{"subtype":"hook_callback","callback_id":"x"}}`)
			for {
				msg, ok := next()
				if !ok {
					return 0
				}
				if msg.Type == "control_response" {
					break
				}
			}
			result("answered", false)
			return waitEOF()
		case "ask":
			emit(`{"type":"assistant","uuid":"a1","message":{"role":"assistant","content":[{"type":"tool_use","id":"toolu_q","name":"AskUserQuestion","input":{"questions":[{"question":"Which color?","header":"Color","options":[{"label":"Red","description":"warm"},{"label":"Blue","description":"cool"}],"multiSelect":false}]}}]},"session_id":"native-1"}`)
			emit(`{"type":"control_request","request_id":"req-1","request":{"subtype":"can_use_tool","tool_name":"AskUserQuestion","display_name":"AskUserQuestion","input":{"questions":[{"question":"Which color?","header":"Color","options":[{"label":"Red","description":"warm"},{"label":"Blue","description":"cool"}],"multiSelect":false}]},"tool_use_id":"toolu_q","requires_user_interaction":true}}`)
			resp, _ := waitResponse("req-1")
			if resp["behavior"] == "allow" {
				input, _ := resp["updatedInput"].(map[string]any)
				answers, _ := json.Marshal(input["answers"])
				result("answers: "+string(answers), false)
			} else {
				result(fmt.Sprintf("declined: %v", resp["message"]), false)
			}
			return waitEOF()
		default: // bash
			cwd, _ := os.Getwd()
			blockedJSON, _ := json.Marshal(filepath.Join(cwd, "probe-out.txt"))
			blocked := string(blockedJSON)
			emit(`{"type":"assistant","uuid":"a1","message":{"role":"assistant","content":[{"type":"tool_use","id":"toolu_b","name":"Bash","input":{"command":"echo probe-ok > probe-out.txt","description":"Write probe"}}]},"session_id":"native-1"}`)
			emit(`{"type":"control_request","request_id":"req-1","request":{"subtype":"can_use_tool","tool_name":"Bash","display_name":"Bash","input":{"command":"echo probe-ok > probe-out.txt","description":"Write probe"},"description":"Write probe","permission_suggestions":[{"type":"addRules","rules":[{"toolName":"Bash","ruleContent":"echo probe-ok *"}],"behavior":"allow","destination":"localSettings"},{"type":"addDirectories","directories":["/tmp/extra"],"destination":"session"}],"blocked_path":` + blocked + `,"tool_use_id":"toolu_b"}}`)
			resp, outcome := waitResponse("req-1")
			switch {
			case outcome == "interrupted":
				emit(`{"type":"user","message":{"role":"user","content":[{"type":"tool_result","content":"rejected","is_error":true,"tool_use_id":"toolu_b"}]},"session_id":"native-1"}`)
				result("", true)
				waitEOF()
				return 1 // as the real CLI does after an interrupted turn
			case outcome == "eof":
				return 1
			case resp["behavior"] == "allow":
				emit(`{"type":"user","message":{"role":"user","content":[{"type":"tool_result","content":"probe-ok","is_error":false,"tool_use_id":"toolu_b"}]},"session_id":"native-1"}`)
				result("done: allowed", false)
			default:
				emit(`{"type":"user","message":{"role":"user","content":[{"type":"tool_result","content":"declined","is_error":true,"tool_use_id":"toolu_b"}]},"session_id":"native-1"}`)
				result(fmt.Sprintf("done: denied: %v", resp["message"]), false)
			}
			return waitEOF()
		}
	}
}
