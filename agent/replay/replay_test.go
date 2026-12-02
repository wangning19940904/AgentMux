package replay

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/user"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/wangning19940904/AgentMux/core"
	"github.com/wangning19940904/AgentMux/sessions"
)

func newTestAgent(t *testing.T, fixture string) *Agent {
	t.Helper()
	a, err := New(Options{Fixture: fixture, Speed: 0})
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func startSession(t *testing.T, a *Agent) *session {
	t.Helper()
	s, err := a.StartSession(context.Background(), "/home/user/acme/app")
	if err != nil {
		t.Fatal(err)
	}
	return s.(*session)
}

func drain(events <-chan *core.Event) []*core.Event {
	var out []*core.Event
	for ev := range events {
		out = append(out, ev)
	}
	return out
}

func lastOfType(events []*core.Event, typ core.EventType) *core.Event {
	for i := len(events) - 1; i >= 0; i-- {
		if events[i].Type == typ {
			return events[i]
		}
	}
	return nil
}

func TestBuiltinFixturesParseAndHoldNoUserData(t *testing.T) {
	lib, err := BuiltinLibrary()
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"approval", "error", "long_stream", "plain_answer", "tool_calls", "usage_limit"}
	if got := lib.Names(); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("fixtures = %v, want %v", got, want)
	}
	files, err := filepath.Glob("testdata/*.ndjson")
	if err != nil {
		t.Fatal(err)
	}
	forbidden := []string{"/Users/", "/private/", "/var/folders/"}
	if home, err := os.UserHomeDir(); err == nil && home != "/home/user" {
		forbidden = append(forbidden, home)
	}
	if u, err := user.Current(); err == nil && len(u.Username) >= 3 && u.Username != "user" {
		forbidden = append(forbidden, u.Username)
	}
	absPath := regexp.MustCompile(`"(/[a-z][^"\s]*)`)
	for _, file := range files {
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for _, word := range forbidden {
			if bytes.Contains(data, []byte(word)) {
				t.Errorf("%s contains %q: use /home/user and acme/app placeholders", file, word)
			}
		}
		for _, m := range absPath.FindAllSubmatch(data, -1) {
			if !strings.HasPrefix(string(m[1]), PlaceholderHome) {
				t.Errorf("%s has absolute path %q outside %s", file, m[1], PlaceholderHome)
			}
		}
	}
}

func TestPlainAnswerStreamsAccumulatedTextAndCycles(t *testing.T) {
	s := startSession(t, newTestAgent(t, "plain_answer"))
	events, err := s.Send(context.Background(), "what is this?")
	if err != nil {
		t.Fatal(err)
	}
	got := drain(events)
	var outputs []string
	for _, ev := range got {
		if ev.Type == core.EventOutput {
			outputs = append(outputs, ev.Text)
		}
		if !strings.HasPrefix(ev.TurnID, s.ID()+"-turn-1") {
			t.Fatalf("turn id %q", ev.TurnID)
		}
	}
	if len(outputs) < 3 || !strings.HasPrefix(outputs[len(outputs)-1], outputs[0]) {
		t.Fatalf("outputs do not accumulate: %q", outputs)
	}
	final := lastOfType(got, core.EventFinal)
	if final == nil || final.Text != outputs[len(outputs)-1] || final.Usage == nil || final.Usage.OutputTokens == 0 {
		t.Fatalf("final = %+v, last output %q", final, outputs[len(outputs)-1])
	}
	second := lastOfType(drainSend(t, s, "thanks"), core.EventFinal)
	if second == nil || !strings.Contains(second.Text, "welcome") {
		t.Fatalf("second turn final = %+v", second)
	}
	// Two turns: the third send starts over.
	third := lastOfType(drainSend(t, s, "again"), core.EventFinal)
	if third == nil || third.Text != final.Text {
		t.Fatalf("third turn final = %+v", third)
	}
}

func drainSend(t *testing.T, s *session, text string) []*core.Event {
	t.Helper()
	events, err := s.Send(context.Background(), text)
	if err != nil {
		t.Fatal(err)
	}
	return drain(events)
}

func TestDirectiveSwitchesFixture(t *testing.T) {
	s := startSession(t, newTestAgent(t, "plain_answer"))
	got := drainSend(t, s, "please replay:usage_limit now")
	errEvent := lastOfType(got, core.EventError)
	if errEvent == nil || !strings.Contains(errEvent.Err.Error(), "usage limit") {
		t.Fatalf("events = %+v", got)
	}
	if _, err := s.Send(context.Background(), "replay:nope"); err == nil || !strings.Contains(err.Error(), "unknown fixture") {
		t.Fatalf("unknown fixture err = %v", err)
	}
}

// playApproval starts the approval fixture and returns the permission event
// and the remaining event stream.
func playApproval(t *testing.T, s *session) (*core.Event, <-chan *core.Event) {
	t.Helper()
	events, err := s.Send(context.Background(), "replay:approval")
	if err != nil {
		t.Fatal(err)
	}
	for ev := range events {
		if ev.Type == core.EventPermission {
			return ev, events
		}
	}
	t.Fatal("no permission event")
	return nil, nil
}

func TestApprovalWaitsAndBranchesOnTheAnswer(t *testing.T) {
	for _, tc := range []struct {
		decision string
		want     string
	}{
		{"accept", "was rebuilt"},
		{"acceptForSession", "was rebuilt"},
		{"decline", "You declined"},
	} {
		t.Run(tc.decision, func(t *testing.T) {
			s := startSession(t, newTestAgent(t, "plain_answer"))
			perm, rest := playApproval(t, s)
			in := perm.Interaction
			if in.Kind != core.AgentInteractionCommandApproval || in.Command == "" || in.TurnID != s.ActiveTurnID() || !strings.HasPrefix(in.ID, in.TurnID+":") {
				t.Fatalf("interaction = %+v, active turn %q", in, s.ActiveTurnID())
			}
			if err := s.ResolveInteraction(context.Background(), "other", core.AgentInteractionResponse{Decision: "accept"}); err == nil {
				t.Fatal("resolving an unknown interaction succeeded")
			}
			if err := s.ResolveInteraction(context.Background(), in.ID, core.AgentInteractionResponse{Decision: tc.decision}); err != nil {
				t.Fatal(err)
			}
			final := lastOfType(drain(rest), core.EventFinal)
			if final == nil || !strings.Contains(final.Text, tc.want) {
				t.Fatalf("final = %+v", final)
			}
			if s.ActiveTurnID() != "" {
				t.Fatal("turn still active")
			}
		})
	}
}

func TestRespondPermissionAnswersThePendingRequest(t *testing.T) {
	s := startSession(t, newTestAgent(t, "plain_answer"))
	if err := s.RespondPermission(context.Background(), true); err == nil {
		t.Fatal("RespondPermission without a pending request succeeded")
	}
	_, rest := playApproval(t, s)
	if err := s.RespondPermission(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	if final := lastOfType(drain(rest), core.EventFinal); final == nil || !strings.Contains(final.Text, "You declined") {
		t.Fatalf("final = %+v", final)
	}
}

func TestInterruptEndsTheTurn(t *testing.T) {
	s := startSession(t, newTestAgent(t, "plain_answer"))
	_, rest := playApproval(t, s)
	if err := s.Interrupt(context.Background()); err != nil {
		t.Fatal(err)
	}
	got := drain(rest)
	last := got[len(got)-1]
	if last.Type != core.EventModelResponse || last.Status != "interrupted" || !errors.Is(last.Err, context.Canceled) {
		t.Fatalf("events after interrupt = %+v", got)
	}
	if err := s.Interrupt(context.Background()); err == nil {
		t.Fatal("interrupting an idle session succeeded")
	}
}

func TestCancelledContextEndsTheTurnWithAnError(t *testing.T) {
	s := startSession(t, newTestAgent(t, "plain_answer"))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	events, err := s.Send(ctx, "replay:approval")
	if err != nil {
		t.Fatal(err)
	}
	for ev := range events {
		if ev.Type == core.EventPermission {
			cancel()
			break
		}
	}
	got := drain(events)
	if last := got[len(got)-1]; last.Type != core.EventError || !errors.Is(last.Err, context.Canceled) {
		t.Fatalf("events after cancel = %+v", got)
	}
}

func TestSteerIsRejected(t *testing.T) {
	s := startSession(t, newTestAgent(t, "plain_answer"))
	var rejected *core.SteerRejectedError
	if err := s.Steer(context.Background(), "also do this"); !errors.As(err, &rejected) {
		t.Fatalf("Steer err = %v", err)
	}
}

func TestResumeContinuesTheFixture(t *testing.T) {
	a := newTestAgent(t, "plain_answer")
	s := startSession(t, a)
	first := lastOfType(drainSend(t, s, "first"), core.EventFinal)
	if err := s.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Send(context.Background(), "closed"); err == nil {
		t.Fatal("send on a closed session succeeded")
	}
	resumed, err := a.StartSessionResume(context.Background(), "/home/user/acme/app", s.NativeSessionID())
	if err != nil {
		t.Fatal(err)
	}
	if resumed.ID() != s.ID() {
		t.Fatalf("resumed id %q, want %q", resumed.ID(), s.ID())
	}
	second := lastOfType(drainSend(t, resumed.(*session), "second"), core.EventFinal)
	if second == nil || second.Text == first.Text {
		t.Fatalf("resumed session replayed the first turn again: %+v", second)
	}
	ids, _ := a.ListSessions(context.Background())
	if len(ids) != 1 || ids[0] != s.ID() {
		t.Fatalf("sessions = %v", ids)
	}
}

func TestSpeedDelaysEvents(t *testing.T) {
	a, err := New(Options{Fixture: "usage_limit", Speed: 100})
	if err != nil {
		t.Fatal(err)
	}
	s := startSession(t, a)
	started := time.Now()
	drainSend(t, s, "go")
	// 700ms recorded at 100x is 7ms; a lower bound only, so it never flakes.
	if elapsed := time.Since(started); elapsed < 5*time.Millisecond {
		t.Fatalf("turn took %s, want the scaled recorded delay", elapsed)
	}
}

// gateChecked limits the gate check to the first run: Register lasts for the
// process, so -count=N would see it registered.
var gateChecked sync.Once

func TestRegistrationIsGatedByTheEnvironment(t *testing.T) {
	gateChecked.Do(func() {
		if core.HasAgent(Name) != Enabled() {
			t.Fatalf("registered = %v, %s enabled = %v", core.HasAgent(Name), EnvEnable, Enabled())
		}
	})
	t.Setenv(sessions.ReplayRootEnv, t.TempDir())
	Register()
	Register() // idempotent
	agent, err := core.CreateAgent(Name, map[string]any{"env": map[string]string{EnvFixture: "tool_calls", EnvSpeed: "0"}})
	if err != nil {
		t.Fatal(err)
	}
	ra := agent.(*Agent)
	if ra.fixture != "tool_calls" || ra.speed != 0 || ra.transcriptDir != sessions.ReplayRoot() {
		t.Fatalf("agent = fixture %q speed %v", ra.fixture, ra.speed)
	}
	if _, err := core.CreateAgent(Name, map[string]any{"env": map[string]string{EnvFixture: "missing"}}); err == nil {
		t.Fatal("unknown fixture accepted")
	}
	if _, err := core.CreateAgent(Name, map[string]any{"env": map[string]string{EnvSpeed: "fast"}}); err == nil {
		t.Fatal("bad speed accepted")
	}
}

func TestFixtureDirOverridesBuiltins(t *testing.T) {
	dir := t.TempDir()
	custom := `{"replay":"header","version":1,"scenario":"plain_answer"}
{"replay":"turn"}
{"type":"final","final":true,"text":"custom"}
`
	if err := os.WriteFile(filepath.Join(dir, "custom.ndjson"), []byte(custom), 0o600); err != nil {
		t.Fatal(err)
	}
	a, err := New(Options{FixtureDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	if final := lastOfType(drainSend(t, startSession(t, a), "hi"), core.EventFinal); final == nil || final.Text != "custom" {
		t.Fatalf("final = %+v", final)
	}
	// The built-in library is not changed for other agents.
	if final := lastOfType(drainSend(t, startSession(t, newTestAgent(t, "")), "hi"), core.EventFinal); final == nil || final.Text == "custom" {
		t.Fatalf("built-in final = %+v", final)
	}
}

func TestParseFixtureRejectsMalformedInput(t *testing.T) {
	for name, input := range map[string]string{
		"empty":            "",
		"no header":        `{"replay":"turn"}`,
		"bad version":      `{"replay":"header","version":9,"scenario":"x"}`,
		"no turns":         `{"replay":"header","version":1,"scenario":"x"}`,
		"event first":      "{\"replay\":\"header\",\"version\":1,\"scenario\":\"x\"}\n{\"type\":\"output\"}",
		"unknown type":     "{\"replay\":\"header\",\"version\":1,\"scenario\":\"x\"}\n{\"replay\":\"turn\"}\n{\"type\":\"bogus\"}",
		"unknown field":    "{\"replay\":\"header\",\"version\":1,\"scenario\":\"x\"}\n{\"replay\":\"turn\"}\n{\"type\":\"output\",\"txt\":\"a\"}",
		"permission no id": "{\"replay\":\"header\",\"version\":1,\"scenario\":\"x\"}\n{\"replay\":\"turn\"}\n{\"type\":\"permission\"}",
	} {
		if _, err := ParseFixture(strings.NewReader(input)); err == nil {
			t.Errorf("%s: parsed", name)
		}
	}
}
