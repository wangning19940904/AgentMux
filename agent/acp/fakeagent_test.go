package acp

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// The fake ACP agent is this test binary run again with ACP_FAKE_AGENT=1. It
// speaks ACP v1 over stdio and acts out a scenario named by each prompt's
// text. Environment knobs:
//
//	ACP_FAKE_LOAD=1          advertise loadSession
//	ACP_FAKE_RESUME=1        advertise sessionCapabilities.resume
//	ACP_FAKE_SYSTEM_PROMPT=1 advertise sessionCapabilities.systemPrompt
//	ACP_FAKE_HANG_INIT=1     never answer initialize
//	ACP_FAKE_STATE=dir       where turn counts survive a process restart
//	ACP_FAKE_LOG=file        append every method the agent receives
func TestMain(m *testing.M) {
	if os.Getenv("ACP_FAKE_AGENT") == "1" {
		runFakeAgent()
		os.Exit(0)
	}
	os.Exit(m.Run())
}

type fakeAgent struct {
	outMu sync.Mutex
	out   *os.File

	mu        sync.Mutex
	nextID    int
	pending   map[string]chan fakeMessage
	cancelled map[string]chan struct{}
	opened    map[string]string
	systemMsg map[string]string
	cwd       map[string]string
}

type fakeMessage struct {
	ID     json.RawMessage `json:"id,omitempty"`
	Method string          `json:"method,omitempty"`
	Params json.RawMessage `json:"params,omitempty"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  *RPCError       `json:"error,omitempty"`
}

func runFakeAgent() {
	f := &fakeAgent{
		out: os.Stdout, pending: map[string]chan fakeMessage{}, cancelled: map[string]chan struct{}{},
		opened: map[string]string{}, systemMsg: map[string]string{}, cwd: map[string]string{},
	}
	fmt.Fprintln(os.Stderr, "fake agent: started")
	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 1<<20), 16<<20)
	for scanner.Scan() {
		var msg fakeMessage
		if err := json.Unmarshal(scanner.Bytes(), &msg); err != nil {
			continue
		}
		switch {
		case msg.Method != "" && len(msg.ID) > 0:
			f.log(msg.Method)
			go f.handle(msg)
		case msg.Method != "":
			f.log(msg.Method)
			if msg.Method == "session/cancel" {
				var p sessionIDParams
				_ = json.Unmarshal(msg.Params, &p)
				f.mu.Lock()
				if ch := f.cancelled[p.SessionID]; ch != nil {
					close(ch)
					delete(f.cancelled, p.SessionID)
				}
				f.mu.Unlock()
			}
		default:
			f.mu.Lock()
			ch := f.pending[string(msg.ID)]
			delete(f.pending, string(msg.ID))
			f.mu.Unlock()
			if ch != nil {
				ch <- msg
			}
		}
	}
	fmt.Fprintln(os.Stderr, "fake agent: stdin closed")
}

func (f *fakeAgent) log(line string) {
	path := os.Getenv("ACP_FAKE_LOG")
	if path == "" {
		return
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	defer file.Close()
	fmt.Fprintln(file, line)
}

func (f *fakeAgent) send(v any) {
	data, _ := json.Marshal(v)
	f.outMu.Lock()
	defer f.outMu.Unlock()
	_, _ = f.out.Write(append(data, '\n'))
}

func (f *fakeAgent) reply(id json.RawMessage, result any) {
	f.send(map[string]any{"jsonrpc": "2.0", "id": id, "result": result})
}

func (f *fakeAgent) fail(id json.RawMessage, code int, message string) {
	f.send(map[string]any{"jsonrpc": "2.0", "id": id, "error": map[string]any{"code": code, "message": message}})
}

func (f *fakeAgent) update(sessionID string, update map[string]any) {
	f.send(map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{"sessionId": sessionID, "update": update}})
}

// call sends a request to the client and waits for its response.
func (f *fakeAgent) call(method string, params any) fakeMessage {
	f.mu.Lock()
	f.nextID++
	id := strconv.Itoa(f.nextID)
	ch := make(chan fakeMessage, 1)
	f.pending[id] = ch
	f.mu.Unlock()
	f.send(map[string]any{"jsonrpc": "2.0", "id": f.nextID, "method": method, "params": params})
	return <-ch
}

func (f *fakeAgent) handle(msg fakeMessage) {
	switch msg.Method {
	case "initialize":
		if os.Getenv("ACP_FAKE_HANG_INIT") == "1" {
			fmt.Fprintln(os.Stderr, "fake agent: ignoring initialize")
			return
		}
		var p initializeParams
		_ = json.Unmarshal(msg.Params, &p)
		f.log(fmt.Sprintf("client-capabilities fs.read=%v fs.write=%v terminal=%v", p.ClientCapabilities.FS.ReadTextFile, p.ClientCapabilities.FS.WriteTextFile, p.ClientCapabilities.Terminal))
		sessionCaps := map[string]any{}
		if os.Getenv("ACP_FAKE_RESUME") == "1" {
			sessionCaps["resume"] = map[string]any{}
		}
		if os.Getenv("ACP_FAKE_SYSTEM_PROMPT") == "1" {
			sessionCaps["systemPrompt"] = map[string]any{}
		}
		f.reply(msg.ID, map[string]any{
			"protocolVersion": 1,
			"agentCapabilities": map[string]any{
				"loadSession":         os.Getenv("ACP_FAKE_LOAD") == "1",
				"sessionCapabilities": sessionCaps,
			},
			"agentInfo":   map[string]any{"name": "fake-acp", "version": "0.0.1"},
			"authMethods": []any{},
		})
	case "session/new", "session/load", "session/resume":
		var p sessionSetupParams
		_ = json.Unmarshal(msg.Params, &p)
		id := p.SessionID
		if msg.Method == "session/new" {
			id = "fake-" + strconv.FormatInt(time.Now().UnixNano(), 36)
		} else if fakeTurns(id) == 0 {
			f.fail(msg.ID, codeResourceNotFound, "unknown session "+id)
			return
		}
		f.mu.Lock()
		f.opened[id] = strings.TrimPrefix(msg.Method, "session/")
		f.cwd[id] = p.Cwd
		if p.SystemPrompt != nil && len(p.SystemPrompt.Content) > 0 {
			f.systemMsg[id] = p.SystemPrompt.Mode + ":" + p.SystemPrompt.Content[0].Text
		}
		f.mu.Unlock()
		if msg.Method == "session/load" {
			for i := 0; i < fakeTurns(id); i++ {
				f.update(id, map[string]any{"sessionUpdate": "user_message_chunk", "content": map[string]any{"type": "text", "text": "old question"}})
				f.update(id, map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": "REPLAYED"}})
			}
		}
		if msg.Method == "session/new" {
			f.reply(msg.ID, map[string]any{"sessionId": id})
		} else {
			f.reply(msg.ID, map[string]any{})
		}
	case "session/close":
		f.reply(msg.ID, map[string]any{})
	case "session/prompt":
		var p promptParams
		_ = json.Unmarshal(msg.Params, &p)
		cancel := make(chan struct{})
		f.mu.Lock()
		f.cancelled[p.SessionID] = cancel
		f.mu.Unlock()
		text := ""
		if len(p.Prompt) > 0 {
			text = p.Prompt[0].Text
		}
		stop := f.prompt(p.SessionID, text, cancel)
		f.mu.Lock()
		delete(f.cancelled, p.SessionID)
		f.mu.Unlock()
		if stop == "" {
			return
		}
		f.reply(msg.ID, map[string]any{"stopReason": stop})
	default:
		f.fail(msg.ID, codeMethodNotFound, "method not found: "+msg.Method)
	}
}

func (f *fakeAgent) say(sessionID, messageID, text string) {
	f.update(sessionID, map[string]any{"sessionUpdate": "agent_message_chunk", "messageId": messageID, "content": map[string]any{"type": "text", "text": text}})
}

var fakePermissionOptions = []map[string]any{
	{"optionId": "yes-once", "name": "Allow once", "kind": "allow_once"},
	{"optionId": "yes-always", "name": "Always allow in this project", "kind": "allow_always"},
	{"optionId": "no-once", "name": "Reject", "kind": "reject_once"},
}

func outcomeString(resp fakeMessage) string {
	if resp.Error != nil {
		return "error:" + resp.Error.Message
	}
	var r requestPermissionResult
	_ = json.Unmarshal(resp.Result, &r)
	if r.Outcome.OptionID != "" {
		return r.Outcome.Outcome + ":" + r.Outcome.OptionID
	}
	return r.Outcome.Outcome
}

// prompt acts out a scenario and returns the stop reason, or "" to never
// answer the prompt.
func (f *fakeAgent) prompt(sessionID, text string, cancel chan struct{}) string {
	f.mu.Lock()
	cwd := f.cwd[sessionID]
	f.mu.Unlock()
	switch {
	case text == "hello":
		f.update(sessionID, map[string]any{"sessionUpdate": "agent_thought_chunk", "content": map[string]any{"type": "text", "text": "Thinking "}})
		f.update(sessionID, map[string]any{"sessionUpdate": "agent_thought_chunk", "content": map[string]any{"type": "text", "text": "hard"}})
		f.update(sessionID, map[string]any{"sessionUpdate": "plan", "entries": []any{
			map[string]any{"content": "Greet", "priority": "high", "status": "completed"},
			map[string]any{"content": "Wave", "priority": "low", "status": "pending"},
		}})
		f.say(sessionID, "m1", "Hello")
		f.say(sessionID, "m1", ", world")
		f.update(sessionID, map[string]any{"sessionUpdate": "available_commands_update", "availableCommands": []any{}})
		f.update(sessionID, map[string]any{"sessionUpdate": "usage_update", "used": 100, "size": 1000, "cost": map[string]any{"amount": 0.01, "currency": "USD"}})
		return "end_turn"
	case text == "tool":
		path := filepath.Join(cwd, "a.txt")
		f.say(sessionID, "m1", "Let me read it.")
		f.update(sessionID, map[string]any{"sessionUpdate": "tool_call", "toolCallId": "t1", "title": "Read a.txt", "name": "read_file", "kind": "read", "status": "pending", "rawInput": map[string]any{"path": path}})
		f.update(sessionID, map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "t1", "status": "in_progress"})
		resp := f.call("fs/read_text_file", map[string]any{"sessionId": sessionID, "path": path})
		var read struct{ Content string }
		_ = json.Unmarshal(resp.Result, &read)
		f.update(sessionID, map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "t1", "status": "completed", "content": []any{
			map[string]any{"type": "content", "content": map[string]any{"type": "text", "text": read.Content}},
		}})
		f.say(sessionID, "m2", "done")
		return "end_turn"
	case text == "permission" || text == "permission-noreject":
		options := fakePermissionOptions
		if text == "permission-noreject" {
			options = fakePermissionOptions[:1]
		}
		f.update(sessionID, map[string]any{"sessionUpdate": "tool_call", "toolCallId": "t2", "title": "Run rm -rf build", "kind": "execute", "status": "pending", "rawInput": map[string]any{"command": "rm -rf build"}})
		resp := f.call("session/request_permission", map[string]any{"sessionId": sessionID, "toolCall": map[string]any{"toolCallId": "t2"}, "options": options})
		outcome := outcomeString(resp)
		if strings.HasPrefix(outcome, "selected:yes") {
			f.update(sessionID, map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "t2", "status": "completed", "rawOutput": "ran"})
		} else {
			f.update(sessionID, map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "t2", "status": "failed", "rawOutput": "not allowed"})
		}
		f.say(sessionID, "m1", "outcome:"+outcome)
		return "end_turn"
	case strings.HasPrefix(text, "edit:"):
		path := strings.TrimPrefix(text, "edit:")
		f.update(sessionID, map[string]any{"sessionUpdate": "tool_call", "toolCallId": "t5", "title": "Edit file", "kind": "edit", "status": "pending",
			"locations": []any{map[string]any{"path": path}},
			"content":   []any{map[string]any{"type": "diff", "path": path, "oldText": nil, "newText": "new"}}})
		resp := f.call("session/request_permission", map[string]any{"sessionId": sessionID, "toolCall": map[string]any{"toolCallId": "t5"}, "options": fakePermissionOptions})
		outcome := outcomeString(resp)
		result := "skipped"
		if strings.HasPrefix(outcome, "selected:yes") {
			write := f.call("fs/write_text_file", map[string]any{"sessionId": sessionID, "path": path, "content": "new"})
			if write.Error != nil {
				result = "write-error:" + write.Error.Message
			} else {
				result = "written"
			}
		}
		f.update(sessionID, map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "t5", "status": "completed"})
		f.say(sessionID, "m1", "outcome:"+outcome+" "+result)
		return "end_turn"
	case text == "slow" || text == "slow-stubborn":
		f.say(sessionID, "m1", "working")
		f.update(sessionID, map[string]any{"sessionUpdate": "tool_call", "toolCallId": "t3", "title": "Long command", "kind": "execute", "status": "in_progress", "rawInput": map[string]any{"command": "sleep 1000"}})
		resp := f.call("session/request_permission", map[string]any{"sessionId": sessionID, "toolCall": map[string]any{"toolCallId": "t3"}, "options": fakePermissionOptions})
		f.log("permission-outcome:" + outcomeString(resp))
		if text == "slow-stubborn" {
			select {} // ignores the cancellation and never answers
		}
		<-cancel
		return "cancelled"
	case text == "crash":
		f.say(sessionID, "m1", "partial")
		f.update(sessionID, map[string]any{"sessionUpdate": "tool_call", "toolCallId": "t4", "title": "Risky", "kind": "execute", "status": "pending", "rawInput": map[string]any{"command": "make risky"}})
		go f.call("session/request_permission", map[string]any{"sessionId": sessionID, "toolCall": map[string]any{"toolCallId": "t4"}, "options": fakePermissionOptions})
		time.Sleep(300 * time.Millisecond)
		fmt.Fprintln(os.Stderr, "fatal: boom")
		os.Exit(3)
	case text == "remember":
		turns := fakeTurns(sessionID) + 1
		setFakeTurns(sessionID, turns)
		f.mu.Lock()
		via := f.opened[sessionID]
		f.mu.Unlock()
		f.say(sessionID, "m1", fmt.Sprintf("turns=%d via=%s", turns, via))
		return "end_turn"
	case text == "sysprompt":
		f.mu.Lock()
		got := f.systemMsg[sessionID]
		f.mu.Unlock()
		if got == "" {
			got = "none"
		}
		f.say(sessionID, "m1", "system="+got)
		return "end_turn"
	}
	f.say(sessionID, "m1", "unknown scenario "+text)
	return "end_turn"
}

func fakeTurns(sessionID string) int {
	dir := os.Getenv("ACP_FAKE_STATE")
	if dir == "" || sessionID == "" {
		return 0
	}
	data, err := os.ReadFile(filepath.Join(dir, sessionID))
	if err != nil {
		return 0
	}
	n, _ := strconv.Atoi(strings.TrimSpace(string(data)))
	return n
}

func setFakeTurns(sessionID string, n int) {
	dir := os.Getenv("ACP_FAKE_STATE")
	if dir == "" {
		return
	}
	_ = os.WriteFile(filepath.Join(dir, sessionID), []byte(strconv.Itoa(n)), 0o644)
}
