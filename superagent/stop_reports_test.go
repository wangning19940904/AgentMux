package superagent

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/wangning19940904/AgentMux/core"
)

func (h *harness) stopEvents() []core.SuperAgentTrigger {
	h.store.mu.Lock()
	defer h.store.mu.Unlock()
	var out []core.SuperAgentTrigger
	for _, trigger := range h.store.triggers {
		if strings.HasPrefix(trigger.DedupeKey, "stop:") {
			out = append(out, trigger)
		}
	}
	return out
}

func TestFailureStopReasons(t *testing.T) {
	for _, test := range []struct {
		err       string
		confirmed bool
		want      string
	}{
		{"You've hit your usage limit. Try again at 5pm.", true, core.SuperAgentStopUsageLimit},
		{"codex: exit status 1", true, core.SuperAgentStopExited},
		{"worker process exited unexpectedly", false, core.SuperAgentStopExited},
		{"dial tcp: connection refused", false, core.SuperAgentStopStartUnconfirmed},
		{"tests failed", true, core.SuperAgentStopErrored},
	} {
		if got := failureStop(errors.New(test.err), test.confirmed); got != test.want {
			t.Errorf("%q (confirmed %v) = %s, want %s", test.err, test.confirmed, got, test.want)
		}
	}
}

func TestATurnThatEndsWithoutAReportWakesTheBrainOnce(t *testing.T) {
	h := newHarness(t)
	h.workers.run = func(context.Context, workerCall) (string, error) { return "  ", nil }
	var heard []string
	h.router.answer = func(req core.InvocationRequest) (string, error) {
		if strings.Contains(req.Input, `"kind": "supervision"`) {
			heard = append(heard, req.Input)
			return "", nil
		}
		return acceptAnswer("local"), nil
	}
	h.ingest("alice", "github:o/r#1", "fix it", true)
	h.settle()
	ticket := h.store.allTickets()[0]
	if ticket.Status != core.SuperAgentTicketReady || len(ticket.Stops) != 1 || ticket.Stops[0].Reason != core.SuperAgentStopFinishedWithoutReport || ticket.Stops[0].WokeAt.IsZero() {
		t.Fatalf("ticket = %+v", ticket)
	}
	if len(heard) != 1 || !strings.Contains(heard[0], "Stop reason (from AgentMux's records): finished_without_report") || !strings.Contains(heard[0], ticket.ID) {
		t.Fatalf("heard = %q", heard)
	}
	// The same end seen again records and sends nothing.
	h.service.reportStop(context.Background(), h.agent, ticket, ticket.Stops[0].At, core.SuperAgentStopFinishedWithoutReport, "")
	before := len(h.stopEvents())
	stop := ticket.Stops[0]
	if _, added := h.service.recordStop(context.Background(), ticket.ID, time.Time{}, core.SuperAgentStopFinishedWithoutReport, "", false); !added {
		t.Fatal("a different turn is a different stop")
	}
	if got := stopID(ticket.ID, time.Time{}, core.SuperAgentStopFinishedWithoutReport); got == stop.ID {
		t.Fatal("stop ids must differ by turn")
	}
	h.settle()
	if after := len(h.stopEvents()); after != before {
		t.Fatalf("stop events %d -> %d", before, after)
	}
	if replies := h.replies.sent(); len(replies) != 1 || replies[0] != "on it" {
		t.Fatalf("people were told %q", replies)
	}
}

func TestReportingTheSameStopTwiceIsANoOp(t *testing.T) {
	h := newHarness(t)
	h.ingest("alice", "github:o/r#1", "fix it", true)
	h.settle()
	ticket := h.store.allTickets()[0]
	start := time.Date(2026, 11, 3, 1, 0, 0, 0, time.UTC)
	h.service.reportStop(context.Background(), h.agent, ticket, start, core.SuperAgentStopLost, "gone")
	h.service.reportStop(context.Background(), h.agent, ticket, start, core.SuperAgentStopLost, "gone")
	if events := h.stopEvents(); len(events) != 1 || !strings.Contains(events[0].Text, "lost") {
		t.Fatalf("events = %+v", events)
	}
	if stops := h.ticket(ticket.ID).Stops; len(stops) != 1 {
		t.Fatalf("stops = %+v", stops)
	}
}

func TestFailedAndWaitingTurnsCarryTheirStopReasonInTheUpdate(t *testing.T) {
	for name, test := range map[string]struct {
		answer string
		err    error
		want   string
	}{
		"exited":      {err: errors.New("claude: exit status 137"), want: "Stop reason (from AgentMux's records): exited"},
		"usage limit": {err: errors.New("Claude AI usage limit reached|1764000000"), want: "Stop reason (from AgentMux's records): usage_limit"},
		"needs input": {answer: "Did half.\nDECISION NEEDED: which rate? A or B. I recommend A.", want: "Stop reason (from AgentMux's records): needs_input"},
		"ended well":  {answer: "Done, tests pass."},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			h.workers.run = func(context.Context, workerCall) (string, error) { return test.answer, test.err }
			h.ingest("alice", "github:o/r#1", "fix it", true)
			h.settle()
			if len(h.router.updatePrompts) != 1 {
				t.Fatalf("updates = %d", len(h.router.updatePrompts))
			}
			update := h.router.updatePrompts[0]
			ticket := h.store.allTickets()[0]
			if test.want == "" {
				if strings.Contains(update, "Stop reason") || len(ticket.Stops) != 0 {
					t.Fatalf("a turn that ended well has a stop: %+v\n%s", ticket.Stops, update)
				}
				return
			}
			if !strings.Contains(update, test.want) {
				t.Fatalf("update lacks %q:\n%s", test.want, update)
			}
			if len(ticket.Stops) != 1 || ticket.Stops[0].WokeAt.IsZero() || len(h.stopEvents()) != 0 {
				t.Fatalf("stops = %+v, events = %d", ticket.Stops, len(h.stopEvents()))
			}
		})
	}
}

func TestStallingIsNeverTakenForAnExit(t *testing.T) {
	h := newHarness(t)
	release := h.blockWorkers()
	h.ingest("alice", "github:o/r#1", "fix it", true)
	ticket := h.waitRunning()
	h.advance(3 * stallFloor)
	if err := h.service.supervise(context.Background()); err != nil {
		t.Fatal(err)
	}
	current := h.ticket(ticket.ID)
	if len(current.Stops) != 0 || len(openSignals(current)) != 1 || openSignals(current)[0].Kind != core.SuperAgentSignalStalled {
		t.Fatalf("a quiet worker is stalled, not stopped: signals %+v, stops %+v", current.Signals, current.Stops)
	}
	release()
	h.settle()
}
