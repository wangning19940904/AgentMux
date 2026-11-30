package superagent

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/wangning19940904/AgentMux/core"
)

func TestTaskPageGroupsFilterAndPagesFinishedTasks(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	now := *h.clock
	agentID := h.agent.ID
	day := 24 * time.Hour

	for _, trigger := range []core.SuperAgentTrigger{
		{ID: "tr_req", DedupeKey: "1", SuperAgentID: agentID, ThreadKey: "chat:1", ActorName: "Alice", Text: "the login page is broken", Disposition: core.SuperAgentDispositionAccepted, ReceivedAt: now.Add(-10 * day)},
		// The root's update started the next Ticket of the same task.
		{ID: "tr_update", DedupeKey: "ticket:tk_root:a", SuperAgentID: agentID, ThreadKey: "chat:1", Kind: core.SuperAgentTriggerTicketUpdate, Disposition: core.SuperAgentDispositionAccepted, ReceivedAt: now.Add(-9 * day)},
		// One Ticket's result was delivered to another that was already there.
		{ID: "tr_hand", DedupeKey: "ticket:tk_hand_a:b", SuperAgentID: agentID, ThreadKey: "chat:3", Kind: core.SuperAgentTriggerTicketUpdate, SubjectTicketID: "tk_hand_a", TicketID: "tk_hand_b", Disposition: core.SuperAgentDispositionFollowUp, ReceivedAt: now.Add(-3 * day), UpdatedAt: now.Add(-3 * day)},
	} {
		if _, err := h.store.InsertSuperAgentTrigger(ctx, trigger); err != nil {
			t.Fatal(err)
		}
	}
	finished := func(id, status string, created time.Time) core.SuperAgentTicket {
		return core.SuperAgentTicket{ID: id, SuperAgentID: agentID, Title: id, Status: status, CreatedAt: created, FinishedAt: created.Add(time.Hour), UpdatedAt: created.Add(time.Hour)}
	}
	root := finished("tk_root", core.SuperAgentTicketReady, now.Add(-10*day))
	root.TriggerID = "tr_req"
	next := finished("tk_next", core.SuperAgentTicketReady, now.Add(-9*day))
	next.TriggerID = "tr_update"
	waiting := finished("tk_dep", core.SuperAgentTicketFailed, now.Add(-8*day))
	waiting.DependsOn = []string{"tk_next"}
	solo := finished("tk_solo", core.SuperAgentTicketReady, now.Add(-2*day))
	solo.Helpers = []core.SuperAgentHelper{{ID: "h1", Status: "done", Title: "check Safari"}}
	followed := finished("tk_followed", core.SuperAgentTicketReady, now.Add(-day))
	running := core.SuperAgentTicket{ID: "tk_running", SuperAgentID: agentID, Title: "in hand", Status: core.SuperAgentTicketRunning, CreatedAt: now.Add(-time.Hour), UpdatedAt: now.Add(-time.Hour)}
	gone := finished("tk_gone", core.SuperAgentTicketReady, now.Add(-day))
	gone.SuperAgentID = "sa_gone"
	for _, ticket := range []core.SuperAgentTicket{root, next, waiting, solo, followed, running, gone,
		finished("tk_hand_a", core.SuperAgentTicketReady, now.Add(-4*day)), finished("tk_hand_b", core.SuperAgentTicketStopped, now.Add(-3*day))} {
		if err := h.store.UpsertSuperAgentTicket(ctx, ticket); err != nil {
			t.Fatal(err)
		}
	}
	// A follow-up still set keeps its task in hand.
	if err := h.store.UpsertSuperAgentTimer(ctx, core.SuperAgentTimer{ID: "tm_set", SuperAgentID: agentID, Status: core.SuperAgentTimerActive, TicketID: "tk_followed", Note: "look again", DueAt: now.Add(time.Hour), CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}

	keys := func(page *TaskPage) (out []string) {
		for _, row := range page.Tasks {
			out = append(out, row.Key)
		}
		return out
	}
	page, err := h.service.TaskPage(ctx, TaskQuery{})
	if err != nil {
		t.Fatal(err)
	}
	if got := keys(page); page.Total != 3 || len(got) != 3 || got[0] != "tk_solo" || got[1] != "tk_hand_a" || got[2] != "tk_root" {
		t.Fatalf("tasks = %v total %d: newest first, none in hand, none of a deleted agent", got, page.Total)
	}
	chain := page.Tasks[2]
	if chain.Title != "tk_root" || chain.Requester != "Alice" || chain.SuperAgentName != "sa" || chain.Tally != (TaskTally{Total: 3, Done: 2, Failed: 1}) || !chain.EndedAt.Equal(now.Add(-8*day+time.Hour)) {
		t.Fatalf("chain = %+v", chain)
	}
	if tally := page.Tasks[0].Tally; tally != (TaskTally{Total: 2, Done: 2}) {
		t.Fatalf("solo tally = %+v: a helper counts as a worker", tally)
	}
	if hand := page.Tasks[1].Tally; hand != (TaskTally{Total: 2, Done: 1, Stopped: 1}) {
		t.Fatalf("handoff tally = %+v", hand)
	}

	if page, _ := h.service.TaskPage(ctx, TaskQuery{Offset: 1, Limit: 1}); page.Total != 3 || len(page.Tasks) != 1 || page.Tasks[0].Key != "tk_hand_a" {
		t.Fatalf("second page = %v total %d", keys(page), page.Total)
	}
	if page, _ := h.service.TaskPage(ctx, TaskQuery{Query: "LOGIN broken"}); page.Total != 1 || page.Tasks[0].Key != "tk_root" {
		t.Fatalf("search = %v: every word, in any Ticket's request", keys(page))
	}
	if page, _ := h.service.TaskPage(ctx, TaskQuery{Query: "safari"}); page.Total != 1 || page.Tasks[0].Key != "tk_solo" {
		t.Fatalf("search helpers = %v", keys(page))
	}
	if page, _ := h.service.TaskPage(ctx, TaskQuery{AgentID: "sa_other"}); page.Total != 0 {
		t.Fatalf("another agent = %v", keys(page))
	}

	// What changes later is read on the next page: a Ticket finishing and
	// a new one.
	*h.clock = now.Add(time.Minute)
	running.Status, running.FinishedAt, running.UpdatedAt = core.SuperAgentTicketReady, now.Add(time.Minute), now.Add(time.Minute)
	late := finished("tk_late", core.SuperAgentTicketReady, now.Add(30*time.Second))
	for _, ticket := range []core.SuperAgentTicket{running, late} {
		if err := h.store.UpsertSuperAgentTicket(ctx, ticket); err != nil {
			t.Fatal(err)
		}
	}
	if page, _ := h.service.TaskPage(ctx, TaskQuery{Limit: 2}); page.Total != 5 || keys(page)[0] != "tk_late" || keys(page)[1] != "tk_running" {
		t.Fatalf("after changes = %v total %d", keys(page), page.Total)
	}

	work, err := h.service.TaskWork(ctx, "tk_next")
	if err != nil {
		t.Fatal(err)
	}
	ids := map[string]bool{}
	for _, ticket := range work.Tickets {
		ids[ticket.ID] = true
	}
	if len(ids) != 3 || !ids["tk_root"] || !ids["tk_next"] || !ids["tk_dep"] {
		t.Fatalf("task work tickets = %v", ids)
	}
	if _, err := h.service.TaskWork(ctx, "tk_nowhere"); !errors.Is(err, ErrTaskNotFound) {
		t.Fatalf("missing err = %v", err)
	}
}
