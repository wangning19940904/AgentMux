package claudecode

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"testing"
	"time"

	"github.com/wangning19940904/AgentMux/core"
)

func steerOff() map[string]any {
	return map[string]any{"model": "sonnet", "supported_models": []string{"sonnet"}}
}

func startSteerSession(t *testing.T, cfg map[string]any) core.InteractiveAgentSession {
	t.Helper()
	sess, ok := startRelaySession(t, cfg).(core.InteractiveAgentSession)
	if !ok {
		t.Fatal("claude 2.1.334 sessions must steer")
	}
	return sess
}

// collectTurn sends text, calls each for every event as it arrives, and
// returns every event of the turn.
func collectTurn(t *testing.T, sess core.AgentSession, text string, each func(*core.Event)) []*core.Event {
	t.Helper()
	events, err := sess.Send(context.Background(), text)
	if err != nil {
		t.Fatal(err)
	}
	var all []*core.Event
	timeout := time.After(20 * time.Second)
	for {
		select {
		case ev, ok := <-events:
			if !ok {
				return all
			}
			all = append(all, ev)
			if each != nil {
				each(ev)
			}
		case <-timeout:
			t.Fatal("turn did not finish")
		}
	}
}

// stdinUsers returns the user messages the host wrote, as {uuid, text}.
func stdinUsers(t *testing.T, entries []fakeLogEntry) [][2]string {
	t.Helper()
	var out [][2]string
	for _, entry := range entries {
		var msg struct {
			Type    string `json:"type"`
			UUID    string `json:"uuid"`
			Message struct {
				Content []struct {
					Text string `json:"text"`
				} `json:"content"`
			} `json:"message"`
		}
		if json.Unmarshal(entry.Stdin, &msg) == nil && msg.Type == "user" && len(msg.Message.Content) > 0 {
			out = append(out, [2]string{msg.UUID, msg.Message.Content[0].Text})
		}
	}
	return out
}

func requireNoError(t *testing.T, events []*core.Event) {
	t.Helper()
	if errs := eventsOf(events, core.EventError); len(errs) > 0 {
		t.Fatalf("unexpected error event: %v", errs[0].Err)
	}
}

func TestSteerTransportWithoutRelay(t *testing.T) {
	logPath := installRelayClaude(t, "plain", "2.1.334")
	sess := startSteerSession(t, steerOff())
	if sess.(*steerSession).RelaysApprovals() {
		t.Fatal("approvals stay denied in-process without the relay")
	}
	if got := sess.ActiveTurnID(); got != "" {
		t.Fatalf("idle session reports turn %q", got)
	}
	events := collectTurn(t, sess, "hi", nil)
	requireNoError(t, events)
	if finalText(events) != "hello" {
		t.Fatalf("events = %+v", events)
	}
	entries := readFakeLog(t, logPath)
	args := turnArgs(entries)
	if len(args) != 1 || !slices.Contains(args[0], "--input-format") || slices.Contains(args[0], "--permission-prompt-tool") || slices.Contains(args[0], "hi") {
		t.Fatalf("args = %v", args)
	}
	users := stdinUsers(t, entries)
	if len(users) != 1 || users[0][0] == "" || users[0][1] != "hi" {
		t.Fatalf("the prompt goes to stdin with a uuid: %v", users)
	}
}

func TestSteerTransportKeepsTheRelay(t *testing.T) {
	logPath := installRelayClaude(t, "bash", "2.1.334")
	sess := startSteerSession(t, relayOn())
	if !sess.(*steerSession).RelaysApprovals() {
		t.Fatal("the relay must stay on")
	}
	events := collectTurn(t, sess, "hi", func(ev *core.Event) {
		if ev.Type == core.EventPermission {
			if err := sess.ResolveInteraction(context.Background(), ev.Interaction.ID, core.AgentInteractionResponse{Decision: "accept"}); err != nil {
				t.Error(err)
			}
		}
	})
	if finalText(events) != "done: allowed" {
		t.Fatalf("events = %+v", events)
	}
	if args := turnArgs(readFakeLog(t, logPath)); !slices.Contains(args[0], "--permission-prompt-tool") {
		t.Fatalf("args = %v", args)
	}
}

// A steer written while a tool runs joins the running native turn: one
// result answers it.
func TestSteerWhileToolRuns(t *testing.T) {
	logPath := installRelayClaude(t, "steer-tool", "2.1.334")
	sess := startSteerSession(t, steerOff())
	var turnID string
	events := collectTurn(t, sess, "start", func(ev *core.Event) {
		if ev.Type == core.EventToolUse && ev.Status == "in_progress" {
			turnID = sess.ActiveTurnID()
			if err := sess.Steer(context.Background(), "also say hi"); err != nil {
				t.Error(err)
			}
		}
	})
	requireNoError(t, events)
	if turnID == "" {
		t.Fatal("a running turn must report its id")
	}
	if finals := eventsOf(events, core.EventFinal); len(finals) != 1 || finals[0].Text != "saw: also say hi" {
		t.Fatalf("finals = %+v", finals)
	}
	users := stdinUsers(t, readFakeLog(t, logPath))
	if len(users) != 2 || users[1][1] != "also say hi" || users[1][0] == "" || users[1][0] == users[0][0] {
		t.Fatalf("stdin users = %v", users)
	}
}

// A steer written while the final text streams is answered in a second
// native turn; the turn waits for it and joins both answers.
func TestSteerAfterFinalTextJoinsBothAnswers(t *testing.T) {
	installRelayClaude(t, "steer-text", "2.1.334")
	sess := startSteerSession(t, steerOff())
	steered := false
	events := collectTurn(t, sess, "start", func(ev *core.Event) {
		if ev.Type == core.EventOutput && ev.Text == "first answer" && !steered {
			steered = true
			if err := sess.Steer(context.Background(), "also say hi"); err != nil {
				t.Error(err)
			}
		}
	})
	requireNoError(t, events)
	want := "first answer\n\nsaw: also say hi"
	if finals := eventsOf(events, core.EventFinal); len(finals) != 1 || finals[0].Text != want {
		t.Fatalf("finals = %+v", finals)
	}
	var outputs []string
	for _, ev := range eventsOf(events, core.EventOutput) {
		outputs = append(outputs, ev.Text)
	}
	// The second native turn's output never drops the first answer.
	if !slices.Contains(outputs, "first answer\n\nsaw") || outputs[len(outputs)-1] != want {
		t.Fatalf("outputs = %q", outputs)
	}
}

// A steer Claude drops does not keep the turn open.
func TestDroppedSteerEndsTheTurn(t *testing.T) {
	installRelayClaude(t, "steer-dropped", "2.1.334")
	sess := startSteerSession(t, steerOff())
	events := collectTurn(t, sess, "start", func(ev *core.Event) {
		if ev.Type == core.EventToolUse && ev.Status == "in_progress" {
			if err := sess.Steer(context.Background(), "never mind"); err != nil {
				t.Error(err)
			}
		}
	})
	requireNoError(t, events)
	if finals := eventsOf(events, core.EventFinal); len(finals) != 1 || finals[0].Text != "done" {
		t.Fatalf("finals = %+v", finals)
	}
}

// Once the last result is read the turn is closing: a steer is rejected so
// the engine keeps the message queued.
func TestSteerRejectedOnceTheTurnCloses(t *testing.T) {
	installRelayClaude(t, "plain", "2.1.334")
	sess := startSteerSession(t, steerOff())
	var rejected *core.SteerRejectedError
	var atFinal error
	collectTurn(t, sess, "hi", func(ev *core.Event) {
		if ev.Type == core.EventFinal {
			atFinal = sess.Steer(context.Background(), "too late")
		}
	})
	if !errors.As(atFinal, &rejected) {
		t.Fatalf("steer at the final result = %v", atFinal)
	}
	if err := sess.Steer(context.Background(), "after"); !errors.As(err, &rejected) {
		t.Fatalf("steer after the turn = %v", err)
	}
}

// The closing decision and a steer are serialised by turnMu.
func TestSteerRacingTheLastResult(t *testing.T) {
	r := newRelaySession(&session{id: "claude-test"}, false)
	sess := &steerSession{r}
	reader, writer := io.Pipe()
	defer reader.Close()
	go func() { _, _ = io.Copy(io.Discard, reader) }()
	r.stdin, r.active, r.turnID = writer, true, "turn-1"

	if err := sess.Steer(context.Background(), "first"); err != nil {
		t.Fatal(err)
	}
	if r.settleSteers(true) {
		t.Fatal("a result must not end the turn while a steer is outstanding")
	}
	var steer string
	for id := range r.steers {
		steer = id
	}
	if !r.settleSteers(true, steer) {
		t.Fatal("the result that answers the steer ends the turn")
	}
	var rejected *core.SteerRejectedError
	if err := sess.Steer(context.Background(), "late"); !errors.As(err, &rejected) {
		t.Fatalf("steer after closing = %v", err)
	}
	if sess.ActiveTurnID() != "" {
		t.Fatal("a closing turn takes no steer")
	}
}

func TestInterruptAbortsTheTurn(t *testing.T) {
	logPath := installRelayClaude(t, "interrupt", "2.1.334")
	sess := startSteerSession(t, steerOff())
	events := collectTurn(t, sess, "start", func(ev *core.Event) {
		if ev.Type == core.EventToolUse && ev.Status == "in_progress" {
			if err := sess.Interrupt(context.Background()); err != nil {
				t.Error(err)
			}
		}
	})
	// Claude exits 1 after an interrupt; that is not an error.
	requireNoError(t, events)
	if len(eventsOf(events, core.EventFinal)) != 1 {
		t.Fatalf("events = %+v", events)
	}
	var interrupts int
	for _, entry := range readFakeLog(t, logPath) {
		var msg struct {
			Type    string `json:"type"`
			Request struct {
				Subtype string `json:"subtype"`
			} `json:"request"`
		}
		if json.Unmarshal(entry.Stdin, &msg) == nil && msg.Type == "control_request" && msg.Request.Subtype == "interrupt" {
			interrupts++
		}
	}
	if interrupts != 1 {
		t.Fatalf("interrupt requests = %d", interrupts)
	}
	if err := sess.Interrupt(context.Background()); err != nil {
		t.Fatalf("interrupting an idle session = %v", err)
	}
}
