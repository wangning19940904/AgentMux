package superagent

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/wangning19940904/AgentMux/core"
)

func isWorkerAsk(prompt string) bool {
	return strings.Contains(prompt, `"kind": "`+core.SuperAgentTriggerWorkerAsk+`"`)
}

// withWorkerAsks lets workers reach this machine, blocks their turns, and
// makes the router answer worker questions with answer.
func (h *harness) withWorkerAsks(answer func(prompt string) (string, error)) func() {
	h.t.Helper()
	h.service.SetDispatchHost(DispatchHost{Addr: "127.0.0.1:8765", Command: "/usr/local/bin/amux"})
	release := h.blockWorkers()
	h.router.answer = func(req core.InvocationRequest) (string, error) {
		if isWorkerAsk(req.Input) {
			return answer(req.Input)
		}
		return acceptAnswer("local"), nil
	}
	return release
}

// passUntil runs routing passes until done holds.
func (h *harness) passUntil(done func() bool) {
	h.t.Helper()
	for range 3000 {
		h.service.Pass(context.Background())
		if done() {
			return
		}
		time.Sleep(time.Millisecond)
	}
	h.t.Fatal("condition never held")
}

func (h *harness) askEvents() []core.SuperAgentTrigger {
	h.store.mu.Lock()
	defer h.store.mu.Unlock()
	var out []core.SuperAgentTrigger
	for _, trigger := range h.store.triggers {
		if trigger.Kind == core.SuperAgentTriggerWorkerAsk {
			out = append(out, trigger)
		}
	}
	return out
}

// askAndWait asks a question and reads it until the router's turn on it is
// over.
func (h *harness) askAndWait(token, question string) WorkerAskResult {
	h.t.Helper()
	started, err := h.service.WorkerAsk(context.Background(), WorkerAskCallStart, WorkerAskRequest{Token: token, Question: question})
	if err != nil {
		h.t.Fatal(err)
	}
	if started.Status != core.SuperAgentWorkerAskWaiting || !strings.HasPrefix(started.ID, workerAskPrefix) {
		h.t.Fatalf("started = %+v", started)
	}
	h.passUntil(func() bool {
		for _, event := range h.askEvents() {
			if strings.HasSuffix(event.DedupeKey, started.ID) && event.Disposition != core.SuperAgentDispositionPending {
				return true
			}
		}
		return false
	})
	read, err := h.service.WorkerAsk(context.Background(), WorkerAskCallRead, WorkerAskRequest{Token: token, ID: started.ID, PollSeconds: 1})
	if err != nil {
		h.t.Fatal(err)
	}
	return read
}

func TestWorkerAskBriefIsGivenWithoutDispatch(t *testing.T) {
	h := newHarness(t)
	release := h.withWorkerAsks(func(string) (string, error) { return "", nil })
	h.ingest("alice", "github:o/r#1", "fix it", true)
	ticket := h.waitRunning()
	input := h.workerCalls()[0].input
	token := h.ticketToken(ticket)
	for _, want := range []string{"ASK THE ROUTER", "/usr/local/bin/amux ask --addr 127.0.0.1:8765 --token " + token, "At most 3 questions a turn", "DECISION NEEDED"} {
		if !strings.Contains(input, want) {
			t.Errorf("brief lacks %q:\n%s", want, input)
		}
	}
	if strings.Contains(input, "HELPERS") {
		t.Fatalf("an agent without dispatch offers helpers:\n%s", input)
	}
	if _, err := h.startHelper(token, "local"); dispatchStatus(err) != http.StatusForbidden {
		t.Fatalf("the ask token starts helpers: %v", err)
	}
	release()
	h.settle()
}

func TestWorkerAskIsAnsweredByTheRoutersReplyWhichIsNotSent(t *testing.T) {
	h := newHarness(t)
	var prompt string
	release := h.withWorkerAsks(func(input string) (string, error) {
		prompt = input
		return "Use option B: the team chose it last week.", nil
	})
	h.ingest("alice", "github:o/r#1", "fix it", true)
	ticket := h.waitRunning()
	token := h.ticketToken(ticket)
	sentBefore := len(h.replies.sent())

	read := h.askAndWait(token, "Option A or option B for the cache?")
	if read.Status != core.SuperAgentWorkerAskAnswered || read.Message != "Use option B: the team chose it last week." || read.AsksLeft != 2 {
		t.Fatalf("read = %+v", read)
	}
	if !strings.Contains(prompt, "Option A or option B for the cache?") || !strings.Contains(prompt, "not sent to anyone") || !strings.Contains(prompt, ticket.ID) {
		t.Fatalf("router prompt:\n%s", prompt)
	}
	if sent := h.replies.sent(); len(sent) != sentBefore {
		t.Fatalf("the answer went to the thread: %q", sent[sentBefore:])
	}
	event := h.askEvents()[0]
	if event.Disposition != core.SuperAgentDispositionAnswered || !strings.Contains(event.Reason, "answered the worker") {
		t.Fatalf("event = %+v", event)
	}
	saved := h.ticket(ticket.ID)
	if len(saved.WorkerAsks) != 1 || saved.WorkerAsks[0].Answer == "" || saved.WorkerAsks[0].AnsweredAt.IsZero() {
		t.Fatalf("asks = %+v", saved.WorkerAsks)
	}
	release()
	h.settle()
}

func TestWorkerAskEscalatedTellsTheWorkerToEndItsTurn(t *testing.T) {
	h := newHarness(t)
	release := h.withWorkerAsks(func(string) (string, error) {
		return "I asked Bob in the team chat.\n<agentmux-action>{\"action\":\"answer\",\"escalate\":true,\"text\":\"I asked Bob, who owns pricing.\"}</agentmux-action>", nil
	})
	h.ingest("alice", "github:o/r#1", "fix it", true)
	ticket := h.waitRunning()
	read := h.askAndWait(h.ticketToken(ticket), "Should the discount apply to renewals?")
	if read.Status != core.SuperAgentWorkerAskEscalated || !strings.Contains(read.Message, "I asked Bob, who owns pricing.") || !strings.Contains(read.Message, "DECISION NEEDED") {
		t.Fatalf("read = %+v", read)
	}
	release()
	h.settle()
}

func TestWorkerAskLimits(t *testing.T) {
	h := newHarness(t)
	release := h.withWorkerAsks(func(string) (string, error) { return "yes", nil })
	h.ingest("alice", "github:o/r#1", "fix it", true)
	ticket := h.waitRunning()
	token := h.ticketToken(ticket)
	ctx := context.Background()

	if _, err := h.service.WorkerAsk(ctx, WorkerAskCallStart, WorkerAskRequest{Token: token}); dispatchStatus(err) != http.StatusBadRequest {
		t.Fatalf("an empty question: %v", err)
	}
	forged := strings.Join([]string{dispatchTokenPrefix, "", ticket.ID, "guess"}, ".")
	if _, err := h.service.WorkerAsk(ctx, WorkerAskCallStart, WorkerAskRequest{Token: forged, Question: "x"}); dispatchStatus(err) != http.StatusUnauthorized {
		t.Fatalf("a forged token: %v", err)
	}
	first, err := h.service.WorkerAsk(ctx, WorkerAskCallStart, WorkerAskRequest{Token: token, Question: "one"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.service.WorkerAsk(ctx, WorkerAskCallStart, WorkerAskRequest{Token: token, Question: "two"}); dispatchStatus(err) != http.StatusConflict {
		t.Fatalf("a second question while one waits: %v", err)
	}
	h.passUntil(func() bool {
		ask, _ := findWorkerAsk(h.ticket(ticket.ID), first.ID)
		return ask.Status == core.SuperAgentWorkerAskAnswered
	})
	h.askAndWait(token, "two")
	read := h.askAndWait(token, "three")
	if read.AsksLeft != 0 {
		t.Fatalf("read = %+v", read)
	}
	if _, err := h.service.WorkerAsk(ctx, WorkerAskCallStart, WorkerAskRequest{Token: token, Question: "four"}); dispatchStatus(err) != http.StatusTooManyRequests {
		t.Fatalf("a fourth question in one turn: %v", err)
	}
	release()
	h.settle()
	if _, err := h.service.WorkerAsk(ctx, WorkerAskCallStart, WorkerAskRequest{Token: token, Question: "after"}); dispatchStatus(err) != http.StatusConflict {
		t.Fatalf("a question after the turn: %v", err)
	}
}

func TestWorkerAskWithoutAnswerExpiresAndALateAnswerIsAttached(t *testing.T) {
	h := newHarness(t)
	answer := make(chan string, 1)
	release := h.withWorkerAsks(func(string) (string, error) { return <-answer, nil })
	h.ingest("alice", "github:o/r#1", "fix it", true)
	ticket := h.waitRunning()
	token := h.ticketToken(ticket)
	ctx := context.Background()

	started, err := h.service.WorkerAsk(ctx, WorkerAskCallStart, WorkerAskRequest{Token: token, Question: "where is the config?", WaitSeconds: 120})
	if err != nil {
		t.Fatal(err)
	}
	if started.Deadline.Sub(started.AskedAt) != 2*time.Minute {
		t.Fatalf("deadline = %v", started.Deadline.Sub(started.AskedAt))
	}
	long, _ := h.service.WorkerAsk(ctx, WorkerAskCallRead, WorkerAskRequest{Token: token, ID: started.ID})
	if long.Status != core.SuperAgentWorkerAskWaiting {
		t.Fatalf("read before the deadline = %+v", long)
	}
	// The router is slow; the worker stops waiting.
	h.service.Pass(ctx)
	h.advance(3 * time.Minute)
	expired, err := h.service.WorkerAsk(ctx, WorkerAskCallRead, WorkerAskRequest{Token: token, ID: started.ID, PollSeconds: 5})
	if err != nil || expired.Status != core.SuperAgentWorkerAskExpired || !strings.Contains(expired.Message, "No answer came within 2m") || !strings.Contains(expired.Message, "DECISION NEEDED") {
		t.Fatalf("expired = %+v, %v", expired, err)
	}
	answer <- "It is in deploy/config.yaml."
	h.passUntil(func() bool { return h.askEvents()[0].Disposition != core.SuperAgentDispositionPending })
	if event := h.askEvents()[0]; !strings.Contains(event.Reason, "late answer") {
		t.Fatalf("event = %+v", event)
	}
	saved := h.ticket(ticket.ID)
	if len(saved.Inputs) < 2 || !strings.Contains(saved.Inputs[len(saved.Inputs)-1], "It is in deploy/config.yaml.") || !strings.Contains(saved.Inputs[len(saved.Inputs)-1], "after you stopped waiting") {
		t.Fatalf("inputs = %q", saved.Inputs)
	}
	release()
	h.settle()
}

func TestWorkerAskClosesWhenTheTurnEnds(t *testing.T) {
	h := newHarness(t)
	answer := make(chan string)
	release := h.withWorkerAsks(func(string) (string, error) { return <-answer, nil })
	h.ingest("alice", "github:o/r#1", "fix it", true)
	ticket := h.waitRunning()
	token := h.ticketToken(ticket)
	started, err := h.service.WorkerAsk(context.Background(), WorkerAskCallStart, WorkerAskRequest{Token: token, Question: "which branch?"})
	if err != nil {
		t.Fatal(err)
	}
	h.service.Pass(context.Background())
	release()
	h.passUntil(func() bool {
		ask, _ := findWorkerAsk(h.ticket(ticket.ID), started.ID)
		return ask.Status != core.SuperAgentWorkerAskWaiting
	})
	read, _ := h.service.WorkerAsk(context.Background(), WorkerAskCallRead, WorkerAskRequest{Token: token, ID: started.ID})
	if read.Status != core.SuperAgentWorkerAskClosed || !strings.Contains(read.Message, "turn ended") {
		t.Fatalf("read = %+v", read)
	}
	answer <- "main"
	h.settle()
}

func TestWorkerAskRouterFailureTellsTheWorker(t *testing.T) {
	h := newHarness(t)
	release := h.withWorkerAsks(func(string) (string, error) { return "", context.DeadlineExceeded })
	h.ingest("alice", "github:o/r#1", "fix it", true)
	ticket := h.waitRunning()
	token := h.ticketToken(ticket)
	started, err := h.service.WorkerAsk(context.Background(), WorkerAskCallStart, WorkerAskRequest{Token: token, Question: "which branch?"})
	if err != nil {
		t.Fatal(err)
	}
	for range maxRouterAttempts {
		h.passUntil(func() bool {
			h.service.mu.Lock()
			defer h.service.mu.Unlock()
			return len(h.service.evaluating) == 0 && h.service.routerAttempts[h.askEvents()[0].ID] > 0 || h.askEvents()[0].Disposition != core.SuperAgentDispositionPending
		})
		h.advance(retryDelay + time.Second)
	}
	h.passUntil(func() bool { return h.askEvents()[0].Disposition == core.SuperAgentDispositionFailed })
	read, _ := h.service.WorkerAsk(context.Background(), WorkerAskCallRead, WorkerAskRequest{Token: token, ID: started.ID})
	if read.Status != core.SuperAgentWorkerAskExpired || !strings.Contains(read.Message, "could not answer") {
		t.Fatalf("read = %+v", read)
	}
	release()
	h.settle()
}

func TestWorkerAskCountsAsProgress(t *testing.T) {
	now := time.Date(2026, 11, 3, 12, 0, 0, 0, time.UTC)
	ticket := core.SuperAgentTicket{WorkerAsks: []core.SuperAgentWorkerAsk{{Status: core.SuperAgentWorkerAskWaiting, AskedAt: now.Add(-25 * time.Minute), Deadline: now.Add(5 * time.Minute)}}}
	if got := askProgress(ticket, now); !got.Equal(now) {
		t.Fatalf("a waiting question counts from %v", got)
	}
	ticket.WorkerAsks[0].Status, ticket.WorkerAsks[0].AnsweredAt = core.SuperAgentWorkerAskAnswered, now.Add(-time.Minute)
	if got := askProgress(ticket, now); !got.Equal(now.Add(-time.Minute)) {
		t.Fatalf("an answered question counts from %v", got)
	}
}

func TestAnswerActionNeedsText(t *testing.T) {
	if _, err := parseRouterDecision(`<agentmux-action>{"action":"answer","ticket_id":"tkt_1"}</agentmux-action>`); err == nil {
		t.Fatal("an answer without text was accepted")
	}
	if _, err := parseRouterDecision(`<agentmux-action>{"action":"answer","ticket_id":"tkt_1","text":"yes"}</agentmux-action>`); err != nil {
		t.Fatal(err)
	}
}
