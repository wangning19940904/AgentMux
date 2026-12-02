package acp

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/wangning19940904/AgentMux/core"
)

type fakeOptions struct {
	env               map[string]string
	approvalMode      string
	permissionTimeout string
	initializeTimeout string
	cancelGrace       string
	systemPrompt      string
}

type harness struct {
	t       *testing.T
	agent   *Agent
	workDir string
	logPath string
}

func newHarness(t *testing.T, o fakeOptions) *harness {
	t.Helper()
	workDir := t.TempDir()
	state := t.TempDir()
	logPath := filepath.Join(t.TempDir(), "fake.log")
	env := map[string]string{"ACP_FAKE_AGENT": "1", "ACP_FAKE_STATE": state, "ACP_FAKE_LOG": logPath}
	for key, value := range o.env {
		env[key] = value
	}
	cfg := map[string]any{
		cfgCommand: os.Args[0],
		cfgArgs:    []string{"-test.run=^$"},
		"env":      env,
	}
	if o.approvalMode != "" {
		cfg["approval_mode"] = o.approvalMode
	}
	if o.permissionTimeout != "" {
		cfg[cfgPermissionTimeout] = o.permissionTimeout
	}
	if o.initializeTimeout != "" {
		cfg[cfgInitializeTimeout] = o.initializeTimeout
	}
	cfg[cfgCancelGrace] = "3s"
	if o.cancelGrace != "" {
		cfg[cfgCancelGrace] = o.cancelGrace
	}
	if o.systemPrompt != "" {
		cfg["system_prompt"] = o.systemPrompt
	}
	agent, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = agent.Stop(context.Background()) })
	return &harness{t: t, agent: agent, workDir: workDir, logPath: logPath}
}

func (h *harness) start(resumeID string) *session {
	h.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	s, err := h.agent.StartSessionResume(ctx, h.workDir, resumeID)
	if err != nil {
		h.t.Fatalf("start session: %v", err)
	}
	return s.(*session)
}

func (h *harness) log() string {
	data, _ := os.ReadFile(h.logPath)
	return string(data)
}

// collect reads events until the channel closes. onEvent may act on an
// event (answer a permission) while the turn runs.
func collect(t *testing.T, events <-chan *core.Event, onEvent func(*core.Event)) []*core.Event {
	t.Helper()
	var out []*core.Event
	timeout := time.After(20 * time.Second)
	for {
		select {
		case ev, ok := <-events:
			if !ok {
				return out
			}
			out = append(out, ev)
			if onEvent != nil {
				onEvent(ev)
			}
		case <-timeout:
			t.Fatalf("turn did not finish; events so far: %s", describe(out))
		}
	}
}

func describe(events []*core.Event) string {
	var b strings.Builder
	for _, ev := range events {
		b.WriteString("\n  " + string(ev.Type) + " status=" + ev.Status + " text=" + ev.Text + " tool=" + ev.ToolName + " result=" + ev.ToolResult)
		if ev.Err != nil {
			b.WriteString(" err=" + ev.Err.Error())
		}
	}
	return b.String()
}

func last(t *testing.T, events []*core.Event) *core.Event {
	t.Helper()
	if len(events) == 0 {
		t.Fatal("no events")
	}
	return events[len(events)-1]
}

func ofType(events []*core.Event, typ core.EventType) []*core.Event {
	var out []*core.Event
	for _, ev := range events {
		if ev.Type == typ {
			out = append(out, ev)
		}
	}
	return out
}

func send(t *testing.T, s *session, text string, onEvent func(*core.Event)) []*core.Event {
	t.Helper()
	events, err := s.Send(context.Background(), text)
	if err != nil {
		t.Fatalf("send %q: %v", text, err)
	}
	return collect(t, events, onEvent)
}

func TestRegistered(t *testing.T) {
	if !core.HasAgent(Name) {
		t.Fatalf("%q is not registered", Name)
	}
	want := []string{core.ApprovalModeManual, core.ApprovalModeAutoEdit, core.ApprovalModeAuto, core.ApprovalModeYolo}
	if strings.Join(ApprovalModes, ",") != strings.Join(want, ",") {
		t.Fatalf("approval modes = %v, want %v", ApprovalModes, want)
	}
}

func TestStreamedAnswer(t *testing.T) {
	h := newHarness(t, fakeOptions{})
	s := h.start("")
	events := send(t, s, "hello", nil)

	final := last(t, events)
	if final.Type != core.EventFinal || final.Text != "Hello, world" || final.Status != "end_turn" {
		t.Fatalf("final = %+v; events: %s", final, describe(events))
	}
	if final.Metadata["acp_context_used"] != "100" || final.Metadata["acp_context_size"] != "1000" ||
		final.Metadata["acp_cost_amount"] != "0.01" || final.Metadata["acp_cost_currency"] != "USD" {
		t.Fatalf("usage metadata = %v", final.Metadata)
	}
	outputs := ofType(events, core.EventOutput)
	if len(outputs) != 2 || outputs[0].Text != "Hello" || outputs[1].Text != "Hello, world" || outputs[1].ItemID != "m1" {
		t.Fatalf("outputs: %s", describe(outputs))
	}
	thinking := ofType(events, core.EventThinking)
	if len(thinking) != 3 || thinking[1].Text != "Thinking hard" {
		t.Fatalf("thinking: %s", describe(thinking))
	}
	if plan := thinking[2]; plan.Metadata["acp_update"] != "plan" || plan.Text != "Plan:\n[x] Greet\n[ ] Wave" {
		t.Fatalf("plan event: %+v", plan)
	}
	if !strings.Contains(h.log(), "client-capabilities fs.read=true fs.write=true terminal=false") {
		t.Fatalf("client capabilities not as advertised:\n%s", h.log())
	}
	// A second turn reuses the same process and session.
	if again := last(t, send(t, s, "hello", nil)); again.Text != "Hello, world" {
		t.Fatalf("second turn final = %+v", again)
	}
	if n := strings.Count(h.log(), "initialize"); n != 1 {
		t.Fatalf("initialize called %d times", n)
	}
}

func TestToolCallReadsWorkspaceFile(t *testing.T) {
	h := newHarness(t, fakeOptions{})
	if err := os.WriteFile(filepath.Join(h.workDir, "a.txt"), []byte("content-A"), 0o644); err != nil {
		t.Fatal(err)
	}
	s := h.start("")
	events := send(t, s, "tool", nil)
	tools := ofType(events, core.EventToolUse)
	if len(tools) != 2 {
		t.Fatalf("tool events: %s", describe(events))
	}
	start, result := tools[0], tools[1]
	if start.ToolCallID != "t1" || start.ToolName != "read_file" || !strings.HasSuffix(start.ToolInput, "a.txt") || start.Metadata["acp_tool_kind"] != "read" {
		t.Fatalf("tool start = %+v", start)
	}
	if result.ToolCallID != "t1" || result.ToolName != "" || result.ToolResult != "content-A" || result.Status != "completed" || result.Err != nil {
		t.Fatalf("tool result = %+v", result)
	}
	final := last(t, events)
	if final.Type != core.EventFinal || final.Text != "done" {
		t.Fatalf("final = %+v", final)
	}
}

func TestPermissionAllowAndDeny(t *testing.T) {
	for _, tc := range []struct {
		name    string
		allow   bool
		outcome string
		failed  bool
	}{
		{"allow", true, "outcome:selected:yes-once", false},
		{"deny", false, "outcome:selected:no-once", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t, fakeOptions{})
			s := h.start("")
			var asked *core.Event
			events := send(t, s, "permission", func(ev *core.Event) {
				if ev.Type == core.EventPermission {
					asked = ev
					if err := s.RespondPermission(context.Background(), tc.allow); err != nil {
						t.Errorf("respond: %v", err)
					}
				}
			})
			if asked == nil || asked.Interaction == nil {
				t.Fatalf("no permission event: %s", describe(events))
			}
			in := asked.Interaction
			if in.Kind != core.AgentInteractionCommandApproval || in.Command != "rm -rf build" || in.ItemID != "t2" || in.Cwd != s.root.dir {
				t.Fatalf("interaction = %+v", in)
			}
			if !strings.Contains(asked.Metadata["acp_permission_options"], `"optionId":"yes-always"`) {
				t.Fatalf("options metadata = %q", asked.Metadata["acp_permission_options"])
			}
			if final := last(t, events); final.Text != tc.outcome {
				t.Fatalf("final = %q, want %q", final.Text, tc.outcome)
			}
			tools := ofType(events, core.EventToolUse)
			if result := tools[len(tools)-1]; (result.Err != nil) != tc.failed {
				t.Fatalf("tool result = %+v", result)
			}
			if err := s.RespondPermission(context.Background(), true); err == nil {
				t.Fatal("RespondPermission with nothing pending should fail")
			}
		})
	}
}

func TestPermissionPassesAgentOptionIDs(t *testing.T) {
	h := newHarness(t, fakeOptions{})
	s := h.start("")
	events := send(t, s, "permission", func(ev *core.Event) {
		if ev.Type != core.EventPermission {
			return
		}
		if err := s.ResolveInteraction(context.Background(), ev.Interaction.ID, core.AgentInteractionResponse{Decision: "made-up"}); err == nil {
			t.Error("an option the agent did not offer was accepted")
		}
		if err := s.ResolveInteraction(context.Background(), ev.Interaction.ID, core.AgentInteractionResponse{Decision: "yes-always"}); err != nil {
			t.Errorf("resolve: %v", err)
		}
	})
	if final := last(t, events); final.Text != "outcome:selected:yes-always" {
		t.Fatalf("final = %q", final.Text)
	}
}

// A channel card's "allow for this session" lasts until AgentMux restarts;
// the agent's allow_always may last longer, so it is not chosen.
func TestCardSessionApprovalIsOneTime(t *testing.T) {
	h := newHarness(t, fakeOptions{})
	s := h.start("")
	var resolver core.InteractionResolver = s
	events := send(t, s, "permission", func(ev *core.Event) {
		if ev.Type == core.EventPermission {
			if err := resolver.ResolveInteraction(context.Background(), ev.Interaction.ID, core.AgentInteractionResponse{Decision: "acceptForSession"}); err != nil {
				t.Errorf("resolve: %v", err)
			}
		}
	})
	if final := last(t, events); final.Text != "outcome:selected:yes-once" {
		t.Fatalf("final = %q", final.Text)
	}
	if _, steerable := any(s).(core.InteractiveAgentSession); steerable {
		t.Fatal("an ACP session must not claim it can steer")
	}
}

func TestPermissionDeclinableWithoutRejectOption(t *testing.T) {
	h := newHarness(t, fakeOptions{})
	s := h.start("")
	events := send(t, s, "permission-noreject", func(ev *core.Event) {
		if ev.Type == core.EventPermission {
			if err := s.RespondPermission(context.Background(), false); err != nil {
				t.Errorf("respond: %v", err)
			}
		}
	})
	if final := last(t, events); final.Text != "outcome:cancelled" {
		t.Fatalf("final = %q", final.Text)
	}
}

func TestPermissionTimeoutDeclines(t *testing.T) {
	h := newHarness(t, fakeOptions{permissionTimeout: "200ms"})
	s := h.start("")
	events := send(t, s, "permission", nil)
	if len(ofType(events, core.EventPermission)) != 1 {
		t.Fatalf("events: %s", describe(events))
	}
	if final := last(t, events); final.Text != "outcome:selected:no-once" {
		t.Fatalf("final = %q", final.Text)
	}
}

func TestApprovalModes(t *testing.T) {
	outside := filepath.Join(t.TempDir(), "outside.txt")
	for _, tc := range []struct {
		name    string
		mode    string
		prompt  func(workDir string) string
		asks    bool
		outcome string
	}{
		{"manual asks for an edit", core.ApprovalModeManual, func(w string) string { return "edit:" + filepath.Join(w, "f.txt") }, true, "outcome:selected:yes-once written"},
		{"auto_edit approves an edit inside", core.ApprovalModeAutoEdit, func(w string) string { return "edit:" + filepath.Join(w, "sub", "f.txt") }, false, "outcome:selected:yes-once written"},
		{"auto_edit asks for an edit outside", core.ApprovalModeAutoEdit, func(string) string { return "edit:" + outside }, true, "outcome:selected:yes-once write-error:path is outside the session's workspace root"},
		{"auto_edit asks for a command", core.ApprovalModeAutoEdit, func(string) string { return "permission" }, true, "outcome:selected:yes-once"},
		{"auto approves a command", core.ApprovalModeAuto, func(string) string { return "permission" }, false, "outcome:selected:yes-once"},
		{"yolo approves a command", core.ApprovalModeYolo, func(string) string { return "permission" }, false, "outcome:selected:yes-once"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t, fakeOptions{approvalMode: tc.mode})
			s := h.start("")
			if got := s.CurrentRuntimeSettings().ApprovalMode; got != tc.mode {
				t.Fatalf("mode = %q", got)
			}
			asked := false
			events := send(t, s, tc.prompt(h.workDir), func(ev *core.Event) {
				if ev.Type == core.EventPermission {
					asked = true
					_ = s.RespondPermission(context.Background(), true)
				}
			})
			if asked != tc.asks {
				t.Fatalf("asked = %v, want %v: %s", asked, tc.asks, describe(events))
			}
			if final := last(t, events); final.Text != tc.outcome {
				t.Fatalf("final = %q, want %q", final.Text, tc.outcome)
			}
		})
	}
	if _, err := os.Stat(outside); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a write outside the workspace happened: %v", err)
	}
}

func TestApprovalModeCanChangeBetweenTurns(t *testing.T) {
	h := newHarness(t, fakeOptions{})
	s := h.start("")
	if err := s.SetRuntimeSetting(core.RuntimeSettingApprovalMode, core.ApprovalModePlan); err == nil {
		t.Fatal("plan mode should not be offered")
	}
	if err := s.SetRuntimeSetting(core.RuntimeSettingApprovalMode, core.ApprovalModeAuto); err != nil {
		t.Fatal(err)
	}
	events := send(t, s, "permission", nil)
	if len(ofType(events, core.EventPermission)) != 0 || last(t, events).Text != "outcome:selected:yes-once" {
		t.Fatalf("events: %s", describe(events))
	}
}

func TestCancelMidTurn(t *testing.T) {
	h := newHarness(t, fakeOptions{})
	s := h.start("")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	events, err := s.Send(ctx, "slow")
	if err != nil {
		t.Fatal(err)
	}
	got := collect(t, events, func(ev *core.Event) {
		if ev.Type == core.EventPermission {
			cancel()
		}
	})
	final := last(t, got)
	if final.Type != core.EventError || final.Status != "cancelled" || !errors.Is(final.Err, context.Canceled) {
		t.Fatalf("final = %+v: %s", final, describe(got))
	}
	tools := ofType(got, core.EventToolUse)
	if len(tools) != 2 || tools[1].Status != "cancelled" {
		t.Fatalf("tool calls not settled as cancelled: %s", describe(tools))
	}
	waitFor(t, func() bool { return strings.Contains(h.log(), "permission-outcome:cancelled") }, "the pending permission was not answered with cancelled:\n"+h.log())
	if !strings.Contains(h.log(), "session/cancel") {
		t.Fatalf("session/cancel not sent:\n%s", h.log())
	}
	if err := s.RespondPermission(context.Background(), true); err == nil {
		t.Fatal("a cancelled permission request is still pending")
	}
	// The session is still usable.
	if final := last(t, send(t, s, "hello", nil)); final.Text != "Hello, world" {
		t.Fatalf("turn after cancel: %+v", final)
	}
}

func TestInterruptStopsAgentThatIgnoresCancel(t *testing.T) {
	h := newHarness(t, fakeOptions{cancelGrace: "300ms"})
	s := h.start("")
	events, err := s.Send(context.Background(), "slow-stubborn")
	if err != nil {
		t.Fatal(err)
	}
	got := collect(t, events, func(ev *core.Event) {
		if ev.Type == core.EventPermission {
			if err := s.Interrupt(context.Background()); err != nil {
				t.Errorf("interrupt: %v", err)
			}
		}
	})
	if final := last(t, got); final.Type != core.EventError || final.Status != "cancelled" {
		t.Fatalf("final = %+v", final)
	}
	if s.proc.alive() {
		t.Fatal("an agent that ignored session/cancel is still running")
	}
	// The next turn restarts the agent; it could not resume, so it says so.
	next := send(t, s, "hello", nil)
	if notice := next[0]; notice.Type != core.EventThinking || notice.Metadata["acp_notice"] != "session_reset" {
		t.Fatalf("first event after restart = %+v", notice)
	}
	if last(t, next).Text != "Hello, world" {
		t.Fatalf("turn after restart: %s", describe(next))
	}
}

func TestResumeWhenAdvertised(t *testing.T) {
	for _, tc := range []struct {
		name string
		env  map[string]string
		via  string
	}{
		{"session/resume", map[string]string{"ACP_FAKE_RESUME": "1"}, "resume"},
		{"session/load", map[string]string{"ACP_FAKE_LOAD": "1"}, "load"},
		{"resume preferred over load", map[string]string{"ACP_FAKE_RESUME": "1", "ACP_FAKE_LOAD": "1"}, "resume"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t, fakeOptions{env: tc.env})
			first := h.start("")
			if final := last(t, send(t, first, "remember", nil)); final.Text != "turns=1 via=new" {
				t.Fatalf("first turn = %q", final.Text)
			}
			id := first.NativeSessionID()
			if id == "" || id != first.ID() {
				t.Fatalf("NativeSessionID = %q, ID = %q", id, first.ID())
			}
			if err := first.Close(context.Background()); err != nil {
				t.Fatal(err)
			}
			resumed := h.start(id)
			events := send(t, resumed, "remember", nil)
			if final := last(t, events); final.Text != "turns=2 via="+tc.via {
				t.Fatalf("resumed turn = %q", final.Text)
			}
			for _, ev := range events {
				if strings.Contains(ev.Text, "REPLAYED") {
					t.Fatalf("history replayed by session/load leaked into the turn: %s", describe(events))
				}
			}
			if resumed.NativeSessionID() != id {
				t.Fatalf("resumed NativeSessionID = %q, want %q", resumed.NativeSessionID(), id)
			}
		})
	}
}

func TestNoResumeWhenNotAdvertised(t *testing.T) {
	h := newHarness(t, fakeOptions{})
	s := h.start("")
	if final := last(t, send(t, s, "remember", nil)); final.Text != "turns=1 via=new" {
		t.Fatalf("final = %q", final.Text)
	}
	if id := s.NativeSessionID(); id != "" {
		t.Fatalf("NativeSessionID = %q for an agent that cannot resume", id)
	}
	again := h.start(s.ID())
	if final := last(t, send(t, again, "remember", nil)); final.Text != "turns=1 via=new" {
		t.Fatalf("final = %q", final.Text)
	}
	log := h.log()
	if strings.Contains(log, "session/load") || strings.Contains(log, "session/resume") || strings.Contains(log, "session/close") {
		t.Fatalf("called a method the agent did not advertise:\n%s", log)
	}
}

func TestResumeFailureStartsNewSessionWithNotice(t *testing.T) {
	h := newHarness(t, fakeOptions{env: map[string]string{"ACP_FAKE_RESUME": "1"}})
	s := h.start("no-such-session")
	events := send(t, s, "remember", nil)
	if notice := events[0]; notice.Type != core.EventThinking || !strings.Contains(notice.Text, "could not continue") {
		t.Fatalf("no notice: %s", describe(events))
	}
	if final := last(t, events); final.Text != "turns=1 via=new" {
		t.Fatalf("final = %q", final.Text)
	}
}

func TestSystemPromptOnlyWhenAdvertised(t *testing.T) {
	plain := newHarness(t, fakeOptions{systemPrompt: "Be brief."})
	if final := last(t, send(t, plain.start(""), "sysprompt", nil)); final.Text != "system=none" {
		t.Fatalf("final = %q", final.Text)
	}
	capable := newHarness(t, fakeOptions{systemPrompt: "Be brief.", env: map[string]string{"ACP_FAKE_SYSTEM_PROMPT": "1"}})
	if final := last(t, send(t, capable.start(""), "sysprompt", nil)); final.Text != "system=append:Be brief." {
		t.Fatalf("final = %q", final.Text)
	}
}

func TestInitializeTimeout(t *testing.T) {
	h := newHarness(t, fakeOptions{initializeTimeout: "300ms", env: map[string]string{"ACP_FAKE_HANG_INIT": "1"}})
	start := time.Now()
	_, err := h.agent.StartSession(context.Background(), h.workDir)
	if err == nil {
		t.Fatal("a hung agent started")
	}
	if elapsed := time.Since(start); elapsed > 10*time.Second {
		t.Fatalf("initialize timeout took %s", elapsed)
	}
	for _, want := range []string{"did not answer initialize within 300ms", "fake agent: ignoring initialize"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error %q does not mention %q", err, want)
		}
	}
}

func TestCrashMidTurn(t *testing.T) {
	h := newHarness(t, fakeOptions{})
	s := h.start("")
	var permission *core.Event
	events := send(t, s, "crash", func(ev *core.Event) {
		if ev.Type == core.EventPermission {
			permission = ev
		}
	})
	if permission == nil {
		t.Fatalf("no permission event before the crash: %s", describe(events))
	}
	final := last(t, events)
	if final.Type != core.EventError || final.Err == nil {
		t.Fatalf("final = %+v", final)
	}
	for _, want := range []string{"exit status 3", "fatal: boom"} {
		if !strings.Contains(final.Err.Error(), want) {
			t.Fatalf("error %q does not mention %q", final.Err, want)
		}
	}
	tools := ofType(events, core.EventToolUse)
	if len(tools) != 2 || tools[1].Status != "failed" || tools[1].Err == nil {
		t.Fatalf("open tool call not settled: %s", describe(tools))
	}
	if err := s.ResolveInteraction(context.Background(), permission.Interaction.ID, core.AgentInteractionResponse{Decision: "accept"}); err == nil {
		t.Fatal("permission request of a dead agent is still pending")
	}
	// The next turn starts a fresh agent process.
	if final := last(t, send(t, s, "hello", nil)); final.Text != "Hello, world" {
		t.Fatalf("turn after crash: %+v", final)
	}
}

func TestOneTurnAtATime(t *testing.T) {
	h := newHarness(t, fakeOptions{})
	s := h.start("")
	ctx, cancel := context.WithCancel(context.Background())
	events, err := s.Send(ctx, "slow")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Send(context.Background(), "hello"); err == nil {
		t.Fatal("a second concurrent turn was accepted")
	}
	cancel()
	collect(t, events, nil)
}

func TestCloseStopsAgent(t *testing.T) {
	h := newHarness(t, fakeOptions{env: map[string]string{"ACP_FAKE_RESUME": "1"}})
	s := h.start("")
	proc := s.proc
	if err := s.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	if proc.alive() {
		t.Fatal("agent still running after Close")
	}
	if _, err := s.Send(context.Background(), "hello"); err == nil {
		t.Fatal("Send on a closed session succeeded")
	}
}

func TestConfig(t *testing.T) {
	agent, err := New(map[string]any{"env": map[string]string{
		EnvCommand: " my-agent ", EnvArgs: `["--acp", "--flag=a b"]`, "API_TOKEN": "x",
	}})
	if err != nil {
		t.Fatal(err)
	}
	if agent.opts.command != "my-agent" || strings.Join(agent.opts.args, "|") != "--acp|--flag=a b" {
		t.Fatalf("opts = %+v", agent.opts)
	}
	if _, ok := agent.opts.env[EnvCommand]; ok {
		t.Fatal("the command key would reach the agent's environment")
	}
	if agent.opts.env["API_TOKEN"] != "x" {
		t.Fatal("instance environment dropped")
	}
	if _, err := New(map[string]any{"env": map[string]string{EnvCommand: "x", EnvArgs: "--acp"}}); err == nil {
		t.Fatal("non-JSON args accepted")
	}
	empty, err := New(map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := empty.StartSession(context.Background(), t.TempDir()); err == nil || !strings.Contains(err.Error(), EnvCommand) {
		t.Fatalf("missing command error = %v", err)
	}
	if got := empty.settings().CurrentRuntimeSettings().ApprovalMode; got != core.ApprovalModeManual {
		t.Fatalf("default approval mode = %q", got)
	}
	unsupported, _ := New(map[string]any{"approval_mode": core.ApprovalModePlan})
	if got := unsupported.settings().CurrentRuntimeSettings().ApprovalMode; got != core.ApprovalModeManual {
		t.Fatalf("unsupported default approval mode became %q", got)
	}
}

func waitFor(t *testing.T, cond func() bool, msg string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal(msg)
}
