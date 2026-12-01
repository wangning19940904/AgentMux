package network

import (
	"context"
	"testing"

	"github.com/wangning19940904/AgentMux/core"
)

func TestTheOwnersDescriptionWinsOverThePersona(t *testing.T) {
	cards, _ := newTestCards(t, fakeSubjects{
		"agent:a1": {Address: "agent:a1", Kind: core.MailPartyAgent, Name: "Reviewer", Persona: "Reviews Go changes for correctness."},
		"agent:a2": {Address: "agent:a2", Kind: core.MailPartyAgent, Name: "Planner", Description: "Plans releases.", Persona: "Something else."},
	})
	ctx := context.Background()
	card, err := cards.Create(ctx, CardDraft{Handle: text("reviewer"), Subject: text("agent:a1")}, "")
	if err != nil {
		t.Fatal(err)
	}
	if card.Description != "Reviews Go changes for correctness." || card.Visibility != core.CardVisibilityPrivate {
		t.Fatalf("a card without a description takes the persona's, and stays private: %+v", card)
	}
	written, err := cards.Create(ctx, CardDraft{Handle: text("planner"), Subject: text("agent:a2")}, "")
	if err != nil || written.Description != "Plans releases." {
		t.Fatalf("the agent's own description wins: %+v, %v", written, err)
	}
	updated, err := cards.Update(ctx, card.ID, CardDraft{Description: text("Owner's words.")})
	if err != nil || updated.Description != "Owner's words." {
		t.Fatalf("the owner's text wins: %+v, %v", updated, err)
	}
	cleared, err := cards.Update(ctx, card.ID, CardDraft{Description: text("")})
	if err != nil || cleared.Description != "Reviews Go changes for correctness." || cleared.Visibility != core.CardVisibilityPrivate {
		t.Fatalf("a cleared description takes the persona's again: %+v, %v", cleared, err)
	}
}
