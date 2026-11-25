package superagent

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/wangning19940904/AgentMux/core"
)

func TestWorkShowsRequestsTicketsAndFollowUpsAcrossAgents(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	now := *h.clock
	agentID := h.agent.ID
	reply := json.RawMessage(`{"chat_id":"oc_secret"}`)

	for _, trigger := range []core.SuperAgentTrigger{
		{ID: "tr_req", DedupeKey: "1", SuperAgentID: agentID, ThreadKey: "chat:1", Actor: "ou_alice", ActorName: "Alice", Text: "please fix the build", Disposition: core.SuperAgentDispositionAccepted, ReceivedAt: now.Add(-time.Hour)},
		{ID: "tr_first", DedupeKey: "2", SuperAgentID: agentID, ThreadKey: "chat:2", ActorName: "Bob", Text: "deploy it", Disposition: core.SuperAgentDispositionPending, ReceivedAt: now.Add(-2 * time.Minute)},
		{ID: "tr_next", DedupeKey: "3", SuperAgentID: agentID, ThreadKey: "chat:2", ActorName: "Bob", Text: "and tell Li", Disposition: core.SuperAgentDispositionPending, ReceivedAt: now.Add(-time.Minute)},
	} {
		if _, err := h.store.InsertSuperAgentTrigger(ctx, trigger); err != nil {
			t.Fatal(err)
		}
	}
	for _, ticket := range []core.SuperAgentTicket{
		{ID: "tk_running", SuperAgentID: agentID, TriggerID: "tr_req", Title: "Fix the build", Status: core.SuperAgentTicketRunning, Reply: reply, Worker: core.SuperAgentWorker{ID: "local", AgentID: "coder"}, CreatedAt: now.Add(-48 * time.Hour), UpdatedAt: now.Add(-48 * time.Hour)},
		{ID: "tk_done", SuperAgentID: agentID, Title: "Answer Bob", Status: core.SuperAgentTicketReady, CreatedAt: now.Add(-2 * time.Hour), FinishedAt: now.Add(-time.Hour), UpdatedAt: now.Add(-time.Hour)},
		{ID: "tk_old", SuperAgentID: agentID, Title: "Long done", Status: core.SuperAgentTicketReady, CreatedAt: now.Add(-72 * time.Hour), FinishedAt: now.Add(-48 * time.Hour), UpdatedAt: now.Add(-48 * time.Hour)},
		{ID: "tk_orphan", SuperAgentID: "sa_gone", Title: "From a deleted agent", Status: core.SuperAgentTicketQueued, CreatedAt: now},
	} {
		if err := h.store.UpsertSuperAgentTicket(ctx, ticket); err != nil {
			t.Fatal(err)
		}
	}
	for _, timer := range []core.SuperAgentTimer{
		{ID: "tm_later", SuperAgentID: agentID, Status: core.SuperAgentTimerActive, ThreadKey: "chat:1", Note: "check again", DueAt: now.Add(3 * time.Hour), Reply: reply, UpdatedAt: now},
		{ID: "tm_soon", SuperAgentID: agentID, Status: core.SuperAgentTimerActive, ThreadKey: "chat:1", TicketID: "tk_running", Note: "is it merged?", DueAt: now.Add(time.Hour), UpdatedAt: now},
		{ID: "tm_fired", SuperAgentID: agentID, Status: core.SuperAgentTimerDone, ThreadKey: "chat:1", Note: "fired", DueAt: now.Add(-time.Hour), FiredAt: now.Add(-time.Hour), UpdatedAt: now.Add(-time.Hour)},
	} {
		if err := h.store.UpsertSuperAgentTimer(ctx, timer); err != nil {
			t.Fatal(err)
		}
	}
	// The router is reading the oldest event on chat:2.
	h.service.mu.Lock()
	h.service.evaluating[agentID+"|chat:2"] = true
	h.service.mu.Unlock()
	defer func() {
		h.service.mu.Lock()
		delete(h.service.evaluating, agentID+"|chat:2")
		h.service.mu.Unlock()
	}()

	work, err := h.service.Work(ctx)
	if err != nil {
		t.Fatal(err)
	}

	if len(work.Routing) != 2 || work.Routing[0].ID != "tr_first" || !work.Routing[0].Routing || work.Routing[1].Routing || work.Routing[0].SuperAgentName != "sa" || work.Routing[0].ActorName != "Bob" {
		t.Fatalf("routing = %+v", work.Routing)
	}

	var ids []string
	for _, ticket := range work.Tickets {
		ids = append(ids, ticket.ID)
	}
	if len(ids) != 2 || ids[0] != "tk_running" || ids[1] != "tk_done" {
		t.Fatalf("tickets = %v: a running ticket comes first however old, a finished one stays a day, a deleted agent's is left out", ids)
	}
	running := work.Tickets[0]
	if running.Request != "please fix the build" || running.RequesterName != "Alice" || running.SuperAgentName != "sa" || running.Reply != nil {
		t.Fatalf("running = %+v", running)
	}

	var timers []string
	for _, timer := range work.Timers {
		timers = append(timers, timer.ID)
		if timer.Reply != nil || timer.SuperAgentName != "sa" {
			t.Fatalf("timer = %+v", timer)
		}
	}
	if len(timers) != 3 || timers[0] != "tm_soon" || timers[1] != "tm_later" || timers[2] != "tm_fired" {
		t.Fatalf("timers = %v: set ones first, soonest due first", timers)
	}
	if work.Timers[0].TicketTitle != "Fix the build" {
		t.Fatalf("timer ticket = %q", work.Timers[0].TicketTitle)
	}
}

func TestWorkLinksTicketsEventsAndFollowUpsIntoChains(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	now := *h.clock
	agentID := h.agent.ID

	for _, trigger := range []core.SuperAgentTrigger{
		{ID: "tr_req", DedupeKey: "1", SuperAgentID: agentID, ThreadKey: "chat:1", ActorName: "Alice", Text: "ship the fix", Disposition: core.SuperAgentDispositionAccepted, TicketID: "tk_root", ReceivedAt: now.Add(-50 * time.Hour)},
		// The root's update started a second Ticket: its ticket id moved to
		// the new Ticket, and only the dedupe key still names the root.
		{ID: "tr_update", DedupeKey: "ticket:tk_root:abc", SuperAgentID: agentID, ThreadKey: "chat:1", Kind: core.SuperAgentTriggerTicketUpdate, Text: "Ticket tk_root finished", Disposition: core.SuperAgentDispositionAccepted, TicketID: "tk_next", ReceivedAt: now.Add(-3 * time.Hour)},
		// A due follow-up about the second Ticket started a third.
		{ID: "tr_timer", DedupeKey: "timer:tm_fired:1", SuperAgentID: agentID, ThreadKey: "chat:1", Kind: core.SuperAgentTriggerTimer, SubjectTicketID: "tk_next", TimerID: "tm_fired", Disposition: core.SuperAgentDispositionAccepted, TicketID: "tk_third", ReceivedAt: now.Add(-2 * time.Hour)},
		// A later message, and the second Ticket's result, went to Tickets
		// that were already there.
		{ID: "tr_more", DedupeKey: "2", SuperAgentID: agentID, ThreadKey: "chat:9", ActorName: "Bob", Text: "also update the docs", Disposition: core.SuperAgentDispositionFollowUp, TicketID: "tk_next", ReceivedAt: now.Add(-90 * time.Minute)},
		{ID: "tr_handoff", DedupeKey: "ticket:tk_next:def", SuperAgentID: agentID, ThreadKey: "chat:1", Kind: core.SuperAgentTriggerTicketUpdate, SubjectTicketID: "tk_next", Disposition: core.SuperAgentDispositionFollowUp, TicketID: "tk_third", ReceivedAt: now.Add(-time.Hour)},
		// A Ticket's own update sent back to it is a rework, not a delivery.
		{ID: "tr_rework", DedupeKey: "ticket:tk_next:ghi", SuperAgentID: agentID, ThreadKey: "chat:1", Kind: core.SuperAgentTriggerTicketUpdate, Disposition: core.SuperAgentDispositionFollowUp, TicketID: "tk_next", ReceivedAt: now.Add(-30 * time.Minute)},
		{ID: "tr_set", DedupeKey: "3", SuperAgentID: agentID, ThreadKey: "chat:1", ActorName: "Alice", Text: "remind me", Disposition: core.SuperAgentDispositionAnswered, TicketID: "tk_third", ReceivedAt: now.Add(-20 * time.Minute)},
	} {
		if _, err := h.store.InsertSuperAgentTrigger(ctx, trigger); err != nil {
			t.Fatal(err)
		}
	}
	for _, ticket := range []core.SuperAgentTicket{
		// Finished two days ago: on the page only because the chain starts here.
		{ID: "tk_root", SuperAgentID: agentID, TriggerID: "tr_req", Title: "Fix it", Status: core.SuperAgentTicketReady, CreatedAt: now.Add(-50 * time.Hour), FinishedAt: now.Add(-49 * time.Hour), UpdatedAt: now.Add(-49 * time.Hour)},
		{ID: "tk_next", SuperAgentID: agentID, TriggerID: "tr_update", Title: "Verify it", Status: core.SuperAgentTicketRunning, CreatedAt: now.Add(-3 * time.Hour), UpdatedAt: now},
		{ID: "tk_third", SuperAgentID: agentID, TriggerID: "tr_timer", Title: "Release it", Status: core.SuperAgentTicketQueued, DependsOn: []string{"tk_next"}, CreatedAt: now.Add(-2 * time.Hour), UpdatedAt: now},
		{ID: "tk_unrelated", SuperAgentID: agentID, Title: "Long done", Status: core.SuperAgentTicketReady, CreatedAt: now.Add(-72 * time.Hour), FinishedAt: now.Add(-48 * time.Hour), UpdatedAt: now.Add(-48 * time.Hour)},
	} {
		if err := h.store.UpsertSuperAgentTicket(ctx, ticket); err != nil {
			t.Fatal(err)
		}
	}
	for _, timer := range []core.SuperAgentTimer{
		{ID: "tm_fired", SuperAgentID: agentID, Status: core.SuperAgentTimerDone, ThreadKey: "chat:1", TicketID: "tk_next", Note: "is it verified?", DueAt: now.Add(-2 * time.Hour), FiredAt: now.Add(-2 * time.Hour), UpdatedAt: now.Add(-2 * time.Hour)},
		{ID: "tm_loose", SuperAgentID: agentID, Status: core.SuperAgentTimerActive, ThreadKey: "chat:1", SetBy: "tr_set", Note: "remind Alice", DueAt: now.Add(time.Hour), UpdatedAt: now},
	} {
		if err := h.store.UpsertSuperAgentTimer(ctx, timer); err != nil {
			t.Fatal(err)
		}
	}

	work, err := h.service.Work(ctx)
	if err != nil {
		t.Fatal(err)
	}
	byID := map[string]TicketSummary{}
	for _, ticket := range work.Tickets {
		byID[ticket.ID] = ticket
	}
	if _, shown := byID["tk_unrelated"]; shown || len(byID) != 3 {
		t.Fatalf("tickets = %v: an old Ticket shows only when shown work came from it", byID)
	}
	if root := byID["tk_root"]; root.OriginKind != "" || root.OriginTicketID != "" || root.Request != "ship the fix" {
		t.Fatalf("root = %+v", root)
	}
	if next := byID["tk_next"]; next.OriginKind != core.SuperAgentTriggerTicketUpdate || next.OriginTicketID != "tk_root" || next.OriginTimerID != "" {
		t.Fatalf("next = %+v: an update stored before events named their subject is read from its dedupe key", next)
	}
	if third := byID["tk_third"]; third.OriginKind != core.SuperAgentTriggerTimer || third.OriginTicketID != "tk_next" || third.OriginTimerID != "tm_fired" {
		t.Fatalf("third = %+v", third)
	}

	if len(work.Events) != 2 || work.Events[0].ID != "tr_more" || work.Events[1].ID != "tr_handoff" {
		t.Fatalf("events = %+v: a rework and an event that started a Ticket are left out", work.Events)
	}
	if more := work.Events[0]; more.TicketID != "tk_next" || more.FromTicketID != "" || more.ActorName != "Bob" || more.Text != "also update the docs" {
		t.Fatalf("message = %+v", more)
	}
	if handoff := work.Events[1]; handoff.TicketID != "tk_third" || handoff.FromTicketID != "tk_next" {
		t.Fatalf("handoff = %+v", handoff)
	}

	for _, timer := range work.Timers {
		switch timer.ID {
		case "tm_fired":
			if timer.TicketTitle != "Verify it" || timer.FromTicketID != "" {
				t.Fatalf("fired = %+v", timer)
			}
		case "tm_loose":
			if timer.FromTicketID != "tk_third" {
				t.Fatalf("loose = %+v: a follow-up that names no Ticket comes from the one its event concerned", timer)
			}
		}
	}
}

func TestWorkHistoryPagesThroughFinishedTicketsNewestFirst(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	now := *h.clock
	agentID := h.agent.ID
	day := 24 * time.Hour

	for _, trigger := range []core.SuperAgentTrigger{
		{ID: "tr_a", DedupeKey: "a", SuperAgentID: agentID, ThreadKey: "chat:a", ActorName: "Alice", Text: "first request", Disposition: core.SuperAgentDispositionAccepted, TicketID: "tk_a", ReceivedAt: now.Add(-10*day - 30*time.Minute)},
		// Read a month before its Ticket started: outside the events a page
		// reads, so it is read on its own.
		{ID: "tr_b", DedupeKey: "b", SuperAgentID: agentID, ThreadKey: "chat:b", ActorName: "Bob", Text: "old request", Disposition: core.SuperAgentDispositionAccepted, TicketID: "tk_b", ReceivedAt: now.Add(-30 * day)},
		{ID: "tr_c", DedupeKey: "c", SuperAgentID: agentID, ThreadKey: "chat:c", Text: "third request", Disposition: core.SuperAgentDispositionAccepted, TicketID: "tk_c", ReceivedAt: now.Add(-2 * day)},
		{ID: "tr_c_more", DedupeKey: "c2", SuperAgentID: agentID, ThreadKey: "chat:c", ActorName: "Carol", Text: "and the docs", Disposition: core.SuperAgentDispositionFollowUp, TicketID: "tk_c", ReceivedAt: now.Add(-2*day + time.Hour)},
	} {
		if _, err := h.store.InsertSuperAgentTrigger(ctx, trigger); err != nil {
			t.Fatal(err)
		}
	}
	finished := func(id, trigger string, created time.Time) core.SuperAgentTicket {
		return core.SuperAgentTicket{ID: id, SuperAgentID: agentID, TriggerID: trigger, Title: id, Status: core.SuperAgentTicketReady, CreatedAt: created, FinishedAt: created.Add(2 * time.Hour), UpdatedAt: created.Add(2 * time.Hour)}
	}
	for _, ticket := range []core.SuperAgentTicket{
		finished("tk_a", "tr_a", now.Add(-10*day)),
		finished("tk_b", "tr_b", now.Add(-5*day)),
		finished("tk_c", "tr_c", now.Add(-2*day)),
		finished("tk_d", "", now.Add(-time.Hour)),
		{ID: "tk_running", SuperAgentID: agentID, Title: "in hand", Status: core.SuperAgentTicketRunning, CreatedAt: now.Add(-20 * day), UpdatedAt: now},
	} {
		if err := h.store.UpsertSuperAgentTicket(ctx, ticket); err != nil {
			t.Fatal(err)
		}
	}
	for _, timer := range []core.SuperAgentTimer{
		{ID: "tm_c", SuperAgentID: agentID, Status: core.SuperAgentTimerDone, ThreadKey: "chat:c", TicketID: "tk_c", Note: "check the docs", DueAt: now.Add(-day), FiredAt: now.Add(-day), CreatedAt: now.Add(-2*day + 30*time.Minute), UpdatedAt: now.Add(-day)},
		// Set in the same hours on another thread, for no Ticket here.
		{ID: "tm_elsewhere", SuperAgentID: agentID, Status: core.SuperAgentTimerDone, ThreadKey: "chat:z", Note: "unrelated", DueAt: now.Add(-day), CreatedAt: now.Add(-2*day + 40*time.Minute), UpdatedAt: now.Add(-day)},
	} {
		if err := h.store.UpsertSuperAgentTimer(ctx, timer); err != nil {
			t.Fatal(err)
		}
	}

	ids := func(history *WorkHistory) []string {
		var out []string
		for _, ticket := range history.Tickets {
			out = append(out, ticket.ID)
		}
		return out
	}
	first, err := h.service.WorkHistory(ctx, "", 2)
	if err != nil {
		t.Fatal(err)
	}
	if got := ids(first); len(got) != 2 || got[0] != "tk_d" || got[1] != "tk_c" || first.Next == "" {
		t.Fatalf("first page = %v next %q: the newest finished Tickets, none in hand", got, first.Next)
	}
	if request := first.Tickets[1].Request; request != "third request" {
		t.Fatalf("request = %q", request)
	}
	if len(first.Events) != 1 || first.Events[0].ID != "tr_c_more" {
		t.Fatalf("events = %+v", first.Events)
	}
	if len(first.Timers) != 1 || first.Timers[0].ID != "tm_c" || first.Timers[0].TicketTitle != "tk_c" {
		t.Fatalf("timers = %+v: only the follow-ups of shown Tickets", first.Timers)
	}

	second, err := h.service.WorkHistory(ctx, first.Next, 2)
	if err != nil {
		t.Fatal(err)
	}
	if got := ids(second); len(got) != 2 || got[0] != "tk_b" || got[1] != "tk_a" || second.Next != "" {
		t.Fatalf("second page = %v next %q", got, second.Next)
	}
	if old := second.Tickets[0]; old.Request != "old request" || old.RequesterName != "Bob" {
		t.Fatalf("old = %+v: a request older than the page's events is still found", old)
	}
	if len(second.Timers) != 0 || len(second.Events) != 0 {
		t.Fatalf("second page timers %+v events %+v", second.Timers, second.Events)
	}

	if _, err := h.service.WorkHistory(ctx, "not-a-cursor", 2); !errors.Is(err, ErrBadHistoryCursor) {
		t.Fatalf("bad cursor err = %v", err)
	}
}
