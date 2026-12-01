package superagent

import (
	"context"
	"testing"
	"time"

	"github.com/wangning19940904/AgentMux/core"
)

func TestNeedsYouGathersWhatWaitsOnPeople(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	now := h.service.now().UTC()
	at := func(minutes int) time.Time { return now.Add(time.Duration(minutes) * time.Minute) }
	if err := h.service.savePlans(ctx, h.agent.ID, []core.SuperAgentPlan{
		{ID: "pln_1", SuperAgentID: h.agent.ID, Title: "Fix and document", Summary: "Two steps.", Status: core.SuperAgentPlanPending, Requester: "alice", ThreadKey: "github:o/r#1", CreatedAt: at(-30)},
		{ID: "pln_2", SuperAgentID: h.agent.ID, Title: "Old", Status: core.SuperAgentPlanApproved, CreatedAt: at(-90)},
	}); err != nil {
		t.Fatal(err)
	}
	h.service.asksMu.Lock()
	h.service.saveAsks(h.agent.ID, []pendingAsk{
		{At: at(-20), Place: "chat:ch1:oc_team", Text: "Who owns pricing?", FromThread: "github:o/r#2"},
		{ID: "qa_1", At: at(-10), Place: "chat:ch1:oc_team", Text: "Pick:", FromThread: "github:o/r#3",
			Questions: []core.SuperAgentQuestion{{Question: "Which format?", Options: []string{"CSV", "JSON"}}, {Question: "Who?", Answer: "Dana"}}},
	})
	h.service.asksMu.Unlock()
	for _, ticket := range []core.SuperAgentTicket{
		{ID: "tkt_decide", SuperAgentID: h.agent.ID, Title: "Discounts", Status: core.SuperAgentTicketReady, ThreadKey: "github:o/r#4", Actor: "alice",
			Reviews: []core.SuperAgentTicketReview{{Verdict: core.SuperAgentReviewNeedsUser, Note: "Bob must choose the rate", At: at(-40)}}},
		{ID: "tkt_rounds", SuperAgentID: h.agent.ID, Title: "Flaky test", Status: core.SuperAgentTicketReady, ThreadKey: "github:o/r#5",
			Reviews: []core.SuperAgentTicketReview{{Verdict: core.SuperAgentReviewRework, Refused: "AgentMux sends a ticket back at most 2 times", At: at(-5)}}},
		{ID: "tkt_done", SuperAgentID: h.agent.ID, Title: "Done", Status: core.SuperAgentTicketReady,
			Reviews: []core.SuperAgentTicketReview{{Verdict: core.SuperAgentReviewNeedsUser, Note: "x"}, {Verdict: core.SuperAgentReviewAccepted}}},
		{ID: "tkt_stopped", SuperAgentID: h.agent.ID, Title: "Stopped", Status: core.SuperAgentTicketStopped,
			Reviews: []core.SuperAgentTicketReview{{Verdict: core.SuperAgentReviewNeedsUser, Note: "x"}}},
	} {
		if err := h.store.UpsertSuperAgentTicket(ctx, ticket); err != nil {
			t.Fatal(err)
		}
	}

	items, err := h.service.NeedsYou(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, item := range items {
		got = append(got, item.Kind+":"+item.Title+":"+item.Action)
		if item.AgentID != h.agent.ID || item.AgentName != "sa" || item.Since.IsZero() || item.Waiting == "" {
			t.Errorf("item = %+v", item)
		}
	}
	want := []string{
		"decision:Discounts:reply", "plan:Fix and document:approve", "ask:Who owns pricing?:reply",
		"questions:Which format?:answer", "decision:Flaky test:reply",
	}
	if len(got) != len(want) {
		t.Fatalf("items = %q", got)
	}
	for index := range want {
		if got[index] != want[index] {
			t.Fatalf("items = %q, want %q (oldest first)", got, want)
		}
	}
	if items[0].Detail != "Bob must choose the rate" || items[0].TicketID != "tkt_decide" || items[0].Waiting != "alice" {
		t.Fatalf("decision = %+v", items[0])
	}
	if items[3].Detail != "Which format?" || items[3].ID != "qa_1" {
		t.Fatalf("questions = %+v", items[3])
	}
}
