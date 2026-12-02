package replay

import (
	"bytes"
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/wangning19940904/AgentMux/core"
)

// scriptedSession is a stand-in for a real adapter: it emits a fixed turn
// and blocks on its permission request until answered.
type scriptedSession struct {
	workDir  string
	answered chan string
}

func (s *scriptedSession) ID() string                                    { return "scripted" }
func (s *scriptedSession) NativeSessionID() string                       { return "native-1" }
func (s *scriptedSession) RespondPermission(context.Context, bool) error { return nil }
func (s *scriptedSession) Close(context.Context) error                   { return nil }
func (s *scriptedSession) Steer(context.Context, string) error           { return nil }
func (s *scriptedSession) Interrupt(context.Context) error               { return nil }
func (s *scriptedSession) ActiveTurnID() string                          { return "t1" }
func (s *scriptedSession) ResolveInteraction(_ context.Context, _ string, r core.AgentInteractionResponse) error {
	s.answered <- r.Decision
	return nil
}

func (s *scriptedSession) Send(_ context.Context, _ string) (<-chan *core.Event, error) {
	out := make(chan *core.Event)
	go func() {
		defer close(out)
		out <- &core.Event{Type: core.EventThinking, ItemID: "r", Text: "Reading " + s.workDir + "/main.go"}
		out <- &core.Event{Type: core.EventOutput, ItemID: "m", Text: "Hello"}
		out <- &core.Event{Type: core.EventOutput, ItemID: "m", Text: "Hello world"}
		out <- &core.Event{Type: core.EventPermission, Interaction: &core.AgentInteraction{
			ID: "native-req-7", Kind: core.AgentInteractionCommandApproval, Command: "make", Cwd: s.workDir,
			RawParams: map[string]any{"secret": "x"},
		}}
		decision := <-s.answered
		out <- &core.Event{Type: core.EventToolUse, ToolName: "Bash", ToolInput: "make", ToolResult: "ok " + decision}
		out <- &core.Event{Type: core.EventFinal, Final: true, Text: "Hello world", Usage: &core.TurnUsage{Model: "corp-gateway/model-x", OutputTokens: 3}}
	}()
	return out, nil
}

func TestRecorderRoundTripsThroughReplay(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skip("no home directory")
	}
	workDir := home + "/src/secret-project"
	clock := time.Unix(1_700_000_000, 0)
	var buf bytes.Buffer
	rec, err := NewRecorder(&buf, RecordOptions{
		Scenario: "recorded", WorkDir: workDir,
		Now: func() time.Time { clock = clock.Add(100 * time.Millisecond); return clock },
	})
	if err != nil {
		t.Fatal(err)
	}
	inner := &scriptedSession{workDir: workDir, answered: make(chan string, 1)}
	wrapped := rec.Wrap(inner)
	interactive, ok := wrapped.(core.InteractiveAgentSession)
	if !ok {
		t.Fatal("wrapping dropped the interactive capability")
	}
	if wrapped.(core.NativeSessioned).NativeSessionID() != "native-1" {
		t.Fatal("wrapping dropped the native session id")
	}
	events, err := wrapped.Send(context.Background(), "build it in "+workDir)
	if err != nil {
		t.Fatal(err)
	}
	var original []*core.Event
	for ev := range events {
		original = append(original, ev)
		if ev.Type == core.EventPermission {
			if err := interactive.ResolveInteraction(context.Background(), ev.Interaction.ID, core.AgentInteractionResponse{Decision: "accept"}); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := rec.Err(); err != nil {
		t.Fatal(err)
	}
	recorded := buf.String()
	if strings.Contains(recorded, home) || strings.Contains(recorded, "secret-project") || strings.Contains(recorded, "corp-gateway") || strings.Contains(recorded, `"secret"`) {
		t.Fatalf("recording leaks local data:\n%s", recorded)
	}
	for _, want := range []string{`"delta":" world"`, `"after_ms":100`, `"when":"accept"`, PlaceholderWorkDir} {
		if !strings.Contains(recorded, want) {
			t.Fatalf("recording lacks %s:\n%s", want, recorded)
		}
	}

	fixture, err := ParseFixture(strings.NewReader(recorded))
	if err != nil {
		t.Fatal(err)
	}
	lib := &Library{}
	lib.Add(fixture)
	a, err := New(Options{Library: lib, Fixture: "recorded"})
	if err != nil {
		t.Fatal(err)
	}
	s := startSession(t, a)
	perm, rest := func() (*core.Event, <-chan *core.Event) {
		events, err := s.Send(context.Background(), "again")
		if err != nil {
			t.Fatal(err)
		}
		var seen []*core.Event
		for ev := range events {
			seen = append(seen, ev)
			if ev.Type == core.EventPermission {
				return ev, events
			}
		}
		t.Fatalf("replay has no permission: %+v", seen)
		return nil, nil
	}()
	if perm.Interaction.Cwd != PlaceholderWorkDir {
		t.Fatalf("cwd = %q", perm.Interaction.Cwd)
	}
	if err := s.ResolveInteraction(context.Background(), perm.Interaction.ID, core.AgentInteractionResponse{Decision: "decline"}); err != nil {
		t.Fatal(err)
	}
	if after := drain(rest); len(after) != 0 {
		t.Fatalf("declining replayed the accepted branch: %+v", after)
	}

	// Accepting replays every event with the original text.
	s2 := startSession(t, a)
	events, err = s2.Send(context.Background(), "again")
	if err != nil {
		t.Fatal(err)
	}
	var replayed []*core.Event
	for ev := range events {
		replayed = append(replayed, ev)
		if ev.Type == core.EventPermission {
			if err := s2.RespondPermission(context.Background(), true); err != nil {
				t.Fatal(err)
			}
		}
	}
	if len(replayed) != len(original) {
		t.Fatalf("replayed %d events, recorded %d", len(replayed), len(original))
	}
	for i := range original {
		want := strings.ReplaceAll(original[i].Text, workDir, PlaceholderWorkDir)
		if replayed[i].Type != original[i].Type || replayed[i].Text != want {
			t.Fatalf("event %d = %s %q, want %s %q", i, replayed[i].Type, replayed[i].Text, original[i].Type, want)
		}
	}
	if final := replayed[len(replayed)-1]; final.Usage == nil || final.Usage.OutputTokens != 3 || final.Usage.Model != PlaceholderModel {
		t.Fatalf("final usage = %+v", final.Usage)
	}
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errors.New("disk full") }

func TestRecorderReportsWriteErrors(t *testing.T) {
	if _, err := NewRecorder(failingWriter{}, RecordOptions{Scenario: "x"}); err == nil {
		t.Fatal("write error not reported")
	}
	if _, err := NewRecorder(&bytes.Buffer{}, RecordOptions{}); err == nil {
		t.Fatal("missing scenario accepted")
	}
}
