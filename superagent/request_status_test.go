package superagent

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wangning19940904/AgentMux/core"
)

const teamThread = `{"channel_id":"ch1","chat_id":"oc_team","message_id":"m1"}`

func acceptBlock(title string, more ...string) string {
	actions := append([]string{fmt.Sprintf(`{"action":"accept","worker_id":"local","title":%q,"instructions":"go on"}`, title)}, more...)
	return "\n\n<agentmux-action>\n[" + strings.Join(actions, ",") + "]\n</agentmux-action>"
}

// requestHarness is a Feishu agent whose brain answers the first finished
// turn with first, which starts "Step two", and the next with "all of it is
// done". The worker of "Step two" holds its turn until release is closed.
func requestHarness(t *testing.T, first string) (*harness, *progressStub, chan struct{}) {
	t.Helper()
	h, _ := reactionHarness(t, map[string]string{"channel_id": "ch1", "chat_ids": "oc_team"})
	stub := newProgressStub()
	h.service.progress = stub
	release := make(chan struct{})
	t.Cleanup(func() {
		select {
		case <-release:
		default:
			close(release)
		}
	})
	h.workers.run = func(ctx context.Context, call workerCall) (string, error) {
		if !strings.Contains(call.input, "Step two") {
			return "first part done", nil
		}
		select {
		case <-release:
			return "second part done", nil
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	var updates atomic.Int32
	h.router.updates = func(core.InvocationRequest) (string, error) {
		if updates.Add(1) == 1 {
			return first, nil
		}
		return "all of it is done", nil
	}
	if _, err := h.service.InterceptMessage(context.Background(), groupMessage("m1", "ou_alice", "ship it", true)); err != nil {
		t.Fatal(err)
	}
	// Until the follow-on work runs and the brain has nothing left to take.
	for range 2000 {
		h.service.Pass(context.Background())
		h.service.mu.Lock()
		evaluating := len(h.service.evaluating)
		h.service.mu.Unlock()
		pending, _ := h.store.ListPendingSuperAgentTriggers(context.Background(), 10)
		running, _ := h.store.ListSuperAgentTicketsByStatus(context.Background(), core.SuperAgentTicketRunning)
		if len(running) == 1 && running[0].Title == "Step two" && evaluating == 0 && len(pending) == 0 {
			return h, stub, release
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("the follow-on ticket never ran")
	return nil, nil, nil
}

func requestTrigger(t *testing.T, h *harness) core.SuperAgentTrigger {
	t.Helper()
	h.store.mu.Lock()
	defer h.store.mu.Unlock()
	for _, trigger := range h.store.triggers {
		if trigger.Progress != nil {
			return trigger
		}
	}
	t.Fatal("no request carries progress")
	return core.SuperAgentTrigger{}
}

func TestFollowOnWorkReportsInTheStatusMessage(t *testing.T) {
	h, stub, release := requestHarness(t, `step one checked, <at user_id="ou_bob">Bob</at> reviews next`+acceptBlock("Step two"))
	ctx := context.Background()
	h.service.progressPass(ctx)

	// The brain's words about the first turn are in the status message, and
	// nothing was sent: the request still has work under way.
	if sent := h.replies.sentTo(teamThread); len(sent) != 0 {
		t.Fatalf("sent while the request was open: %q", sent)
	}
	status := stub.lastUpdate()
	for _, want := range []string{"• Fix it：✅ 已完成", "• Step two：⏳ 进行中", "最新进展\n• 00:00 step one checked, @Bob reviews next"} {
		if !strings.Contains(status, want) {
			t.Fatalf("status lacks %q:\n%s", want, status)
		}
	}
	if !strings.HasPrefix(status, "on it\n\n") {
		t.Fatalf("status lost the reply it opened with:\n%s", status)
	}
	if got := stub.liveEmojis(); !slices.Equal(got, []string{"OnIt"}) {
		t.Fatalf("the request shows %v while its follow-on work runs", got)
	}
	root := requestTrigger(t, h)
	for _, ticket := range h.store.allTickets() {
		if ticket.RequestID != root.ID {
			t.Fatalf("ticket %q belongs to request %q, want %q", ticket.Title, ticket.RequestID, root.ID)
		}
	}
	// The brain was told where its reply would go.
	if prompts := h.router.updatePrompts; len(prompts) != 1 || !strings.Contains(prompts[0], "NOTE: "+statusNote) {
		t.Fatalf("the ticket update did not carry the status note")
	}
	h.store.mu.Lock()
	for _, trigger := range h.store.triggers {
		if trigger.Kind == core.SuperAgentTriggerTicketUpdate && (!strings.Contains(trigger.Reason, "status message") || !strings.HasPrefix(trigger.Answer, "step one checked")) {
			h.store.mu.Unlock()
			t.Fatalf("update recorded reason %q answer %q", trigger.Reason, trigger.Answer)
		}
	}
	h.store.mu.Unlock()

	// When the last of it is done the brain's report is sent as a message.
	close(release)
	h.settle()
	h.service.progressPass(ctx)
	if sent := h.replies.sentTo(teamThread); !slices.Equal(sent, []string{"all of it is done"}) {
		t.Fatalf("sent = %q", sent)
	}
	if got := stub.liveEmojis(); !slices.Equal(got, []string{"DONE"}) {
		t.Fatalf("after the work the request shows %v", got)
	}
	if got := stub.lastUpdate(); !strings.Contains(got, "• Step two：✅ 已完成") || !slices.Equal(stub.finals, []string{"done"}) {
		t.Fatalf("final = %q finals = %v", got, stub.finals)
	}
	if progress := requestTrigger(t, h).Progress; !progress.Final || len(progress.Notes) != 1 || progress.NotePending {
		t.Fatalf("progress = %+v", progress)
	}
}

func TestNotifySendsTheReplyWhileWorkGoesOn(t *testing.T) {
	h, _, release := requestHarness(t, "step one needs your call"+acceptBlock("Step two", `{"action":"notify"}`))
	if sent := h.replies.sentTo(teamThread); !slices.Equal(sent, []string{"step one needs your call"}) {
		t.Fatalf("sent = %q", sent)
	}
	if notes := requestTrigger(t, h).Progress.Notes; len(notes) != 0 {
		t.Fatalf("a sent reply was also kept as a note: %+v", notes)
	}
	close(release)
	h.settle()
	if sent := h.replies.sentTo(teamThread); !slices.Equal(sent, []string{"step one needs your call", "all of it is done"}) {
		t.Fatalf("sent = %q", sent)
	}
}

func TestRequestWithoutAStatusMessageStillHearsEveryTurn(t *testing.T) {
	h := newHarness(t)
	h.ingest("alice", "github:o/r#1", "fix it", true)
	h.settle()
	if sent := h.replies.sent(); !slices.Equal(sent, []string{"on it", "done"}) {
		t.Fatalf("sent = %q", sent)
	}
	if prompts := h.router.updatePrompts; len(prompts) != 1 || strings.Contains(prompts[0], "status message in its thread") {
		t.Fatal("a request without a status message was told it has one")
	}
}

func TestTextStatusMovesToANewMessageWhenEditsRunOut(t *testing.T) {
	run := progressHarness(t, "")
	ctx := context.Background()
	progress := &core.SuperAgentProgress{
		Style: core.SuperAgentProgressText, ChannelID: "ch1", ChatID: "oc_team", RequestID: "m1",
		MessageID: "old", Header: "on it", Shown: "on it\n\nearlier", Phase: phaseWorking,
		Edits: textEditLimit - 1, NotePending: true,
	}
	shown, moved := run.h.service.syncMessage(ctx, progress, phaseWorking, "⏳ 进行中", "最新进展\n• 00:00 next step")
	if !shown || moved == "" || progress.MessageID != moved || progress.Edits != 0 || progress.Moved != 1 || progress.Header != "" || progress.NotePending {
		t.Fatalf("shown=%v moved=%q progress=%+v", shown, moved, progress)
	}
	if !slices.Equal(run.stub.posts, []string{"⏳ 进行中\n\n最新进展\n• 00:00 next step"}) {
		t.Fatalf("new message = %q", run.stub.posts)
	}
	if !slices.Equal(run.stub.updates, []string{"on it\n\n" + movedNote}) {
		t.Fatalf("old message = %q", run.stub.updates)
	}

	// The new message keeps its edits for changes: time alone edits nothing.
	run.advance(time.Hour)
	if shown, _ := run.h.service.syncMessage(ctx, progress, phaseWorking, "⏳ 进行中 · 已用 1 小时", "最新进展\n• 00:00 next step"); shown {
		t.Fatal("a refresh was reported as shown")
	}
	if _, updates := run.stub.counts(); updates != 1 {
		t.Fatalf("a moved status was refreshed by time: %q", run.stub.updates)
	}
	// A new line from the brain is shown at once.
	progress.NotePending = true
	if shown, moved := run.h.service.syncMessage(ctx, progress, phaseWorking, "⏳ 进行中 · 已用 1 小时", "最新进展\n• 01:00 another"); !shown || moved != "" || progress.Edits != 1 {
		t.Fatalf("shown=%v moved=%q edits=%d", shown, moved, progress.Edits)
	}

	// The end of the work takes the last edit instead of a new message.
	progress.Edits = textEditLimit - 1
	if shown, moved := run.h.service.syncMessage(ctx, progress, phaseDone, "✅ 已完成", ""); !shown || moved != "" || progress.Edits != textEditLimit {
		t.Fatalf("shown=%v moved=%q edits=%d", shown, moved, progress.Edits)
	}
}

func TestStatusOfALargeRequestCountsAndListsOpenWork(t *testing.T) {
	run := progressHarness(t, "")
	s := run.h.service
	now := s.now().UTC()
	ticket := func(title, status string, created, finished time.Duration) core.SuperAgentTicket {
		out := core.SuperAgentTicket{ID: "tkt_" + title, Title: title, Status: status, CreatedAt: now.Add(created), StartedAt: now.Add(created)}
		if finished != 0 {
			out.FinishedAt = now.Add(finished)
		}
		return out
	}
	tickets := []core.SuperAgentTicket{
		ticket("a", core.SuperAgentTicketReady, -9*time.Hour, -8*time.Hour),
		ticket("b", core.SuperAgentTicketReady, -9*time.Hour, -8*time.Hour),
		ticket("c", core.SuperAgentTicketFailed, -8*time.Hour, -7*time.Hour),
		ticket("d", core.SuperAgentTicketReady, -6*time.Hour, -5*time.Hour),
		ticket("e", core.SuperAgentTicketStopped, -6*time.Hour, -5*time.Hour),
		ticket("f", core.SuperAgentTicketReady, -4*time.Hour, -3*time.Hour),
		ticket("g", core.SuperAgentTicketRunning, -2*time.Hour, 0),
		ticket("h", core.SuperAgentTicketQueued, -time.Hour, 0),
	}
	tickets[7].StartedAt = time.Time{}
	phase, status := s.describeProgress(context.Background(), tickets)
	lines := strings.Split(status, "\n")
	if phase != phaseWorking || len(lines) != 3 || lines[0] != "共 8 项 · ⏳ 进行中 1 · 🕒 排队 1 · ✅ 已完成 4 · ❌ 未完成 1 · ⏹ 已停止 1" ||
		!strings.HasPrefix(lines[1], "• g：⏳ 进行中") || !strings.HasPrefix(lines[2], "• h：🕒") {
		t.Fatalf("phase %s status:\n%s", phase, status)
	}

	// A failure the brain answered with more work does not fail the request.
	tickets[6].Status, tickets[6].FinishedAt = core.SuperAgentTicketReady, now
	tickets[7].Status, tickets[7].FinishedAt = core.SuperAgentTicketReady, now
	if phase, status := s.describeProgress(context.Background(), tickets); phase != phaseDone || strings.Contains(status, "•") {
		t.Fatalf("phase %s status:\n%s", phase, status)
	}
	// One nothing followed does.
	tickets[7].Status = core.SuperAgentTicketFailed
	if phase, status := s.describeProgress(context.Background(), tickets); phase != phaseFailed || !strings.Contains(status, "• h：❌") {
		t.Fatalf("phase %s status:\n%s", phase, status)
	}
}

func TestAFinishedTurnTheBrainHasNotTakenKeepsTheRequestOpen(t *testing.T) {
	run := progressHarness(t, "")
	s := run.h.service
	now := s.now().UTC()
	ticket := core.SuperAgentTicket{
		ID: "tkt_a", Title: "a", Status: core.SuperAgentTicketReady, Unreported: true,
		CreatedAt: now.Add(-time.Hour), StartedAt: now.Add(-time.Hour), FinishedAt: now.Add(-time.Minute),
	}
	if phase, status := s.describeProgress(context.Background(), []core.SuperAgentTicket{ticket}); phase != phaseWorking || !strings.Contains(status, "正在核对") {
		t.Fatalf("phase %s status %q", phase, status)
	}
	// A brain that never takes it does not hold the request open for good.
	ticket.FinishedAt = now.Add(-reportGrace)
	if phase, status := s.describeProgress(context.Background(), []core.SuperAgentTicket{ticket}); phase != phaseDone || !strings.Contains(status, "✅ 已完成") {
		t.Fatalf("phase %s status %q", phase, status)
	}
}
