package network

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/wangning19940904/AgentMux/core"
	"github.com/wangning19940904/AgentMux/store"
)

type fakeSubjects map[string]CardSubject

func (f fakeSubjects) Subject(_ context.Context, address string) (*CardSubject, error) {
	subject, ok := f[address]
	if !ok {
		return nil, nil
	}
	return &subject, nil
}

func newTestCards(t *testing.T, subjects fakeSubjects) (*Cards, *Identity) {
	t.Helper()
	st, err := store.OpenLegacySQLite(filepath.Join(t.TempDir(), "cards.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	identity, err := GenerateIdentity()
	if err != nil {
		t.Fatal(err)
	}
	self := func(context.Context) (*Identity, core.HubDescriptor, error) {
		return identity, identity.Descriptor("Test hub", []string{"http://127.0.0.1:1"}, time.Now()), nil
	}
	return NewCards(CardsOptions{Store: st, Self: self, Subjects: subjects}), identity
}

func text(value string) *string { return &value }

func TestACardStartsPrivateForContactsAndCarriesItsAgentMuxAddress(t *testing.T) {
	cards, identity := newTestCards(t, fakeSubjects{
		"agent:a1": {Address: "agent:a1", Kind: core.MailPartyAgent, Name: "Reviewer", OwnerAccountID: "acct_ning",
			Capabilities: core.CardCapabilities{Runtime: "codex"}},
	})
	card, err := cards.Create(context.Background(), CardDraft{Handle: text("reviewer"), Subject: text("agent:a1")}, "")
	if err != nil {
		t.Fatal(err)
	}
	if card.Visibility != core.CardVisibilityPrivate || card.InboundMode != core.InboundContactsOnly ||
		strings.Join(card.Accepts, ",") != core.GrantAsk || card.Version != 1 || card.Capabilities.Runtime != "codex" {
		t.Fatalf("card = %+v", card)
	}
	if len(card.Contacts) != 1 || card.Contacts[0].Kind != core.ContactAgentMux || card.Contacts[0].Value != "agent:reviewer@"+identity.HubID {
		t.Fatalf("contacts = %+v", card.Contacts)
	}
	if card.OwnerAccountID != "acct_ning" || strings.Contains(card.OwnerRef, "ning") {
		t.Fatalf("owner = %q, ref %q", card.OwnerAccountID, card.OwnerRef)
	}
}

func TestOwnerRefIsTheSameForOneOwnerAndDiffersBetweenOwnersAndHubs(t *testing.T) {
	first, _ := GenerateIdentity()
	second, _ := GenerateIdentity()
	again, err := LoadIdentity(first.Stored())
	if err != nil {
		t.Fatal(err)
	}
	if first.OwnerRef("acct_1") != again.OwnerRef("acct_1") {
		t.Fatal("one owner has two references")
	}
	if first.OwnerRef("acct_1") == first.OwnerRef("acct_2") || first.OwnerRef("acct_1") == first.OwnerRef("") {
		t.Fatal("two owners share a reference")
	}
	if first.OwnerRef("acct_1") == second.OwnerRef("acct_1") {
		t.Fatal("two hubs give one account the same reference")
	}
}

func TestAnUpdateRaisesTheVersionAndKeepsTheHandleAndSubject(t *testing.T) {
	cards, _ := newTestCards(t, fakeSubjects{"agent:a1": {Address: "agent:a1", Kind: core.MailPartyAgent, Name: "Reviewer"}})
	ctx := context.Background()
	card, err := cards.Create(ctx, CardDraft{Handle: text("reviewer"), Subject: text("agent:a1")}, "")
	if err != nil {
		t.Fatal(err)
	}
	updated, err := cards.Update(ctx, card.ID, CardDraft{Description: text("Reviews Go."), Visibility: text(core.CardVisibilityLink),
		Contacts: &[]core.CardContact{{Kind: core.ContactAgentMux, Value: "forged"}, {Kind: core.ContactEmail, Value: "r@example.com"}}})
	if err != nil {
		t.Fatal(err)
	}
	if updated.Version != 2 || updated.Description != "Reviews Go." || len(updated.Contacts) != 2 ||
		updated.Contacts[0].Value == "forged" || updated.Contacts[1].VerifiedAt != nil {
		t.Fatalf("updated = %+v", updated)
	}
	if _, err := cards.Update(ctx, card.ID, CardDraft{Handle: text("other")}); !IsProblem(err) {
		t.Fatalf("changing the handle = %v", err)
	}
	if _, err := cards.Create(ctx, CardDraft{Handle: text("second"), Subject: text("agent:a1")}, ""); !IsProblem(err) {
		t.Fatalf("a second card for one subject = %v", err)
	}
	if _, err := cards.Create(ctx, CardDraft{Handle: text("ghost"), Subject: text("agent:nobody")}, ""); !IsProblem(err) {
		t.Fatalf("a card for nobody = %v", err)
	}
}

func TestARemoteCardThatDoesNotVerifyIsNotKept(t *testing.T) {
	cards, _ := newTestCards(t, fakeSubjects{})
	other, _ := GenerateIdentity()
	hub := other.Descriptor("Other", []string{"http://127.0.0.1:2"}, time.Now())
	document, err := other.SignCard(hub, core.PublicCard{Handle: "helper", Kind: core.CardKindAgent, Name: "Helper", Version: 2})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	tampered := document
	tampered.Card.Name = "Helpes"
	if _, err := cards.SaveRemoteCard(ctx, tampered, core.RemoteCardFromLink, ""); !IsProblem(err) {
		t.Fatalf("a tampered card = %v", err)
	}
	saved, err := cards.SaveRemoteCard(ctx, document, core.RemoteCardFromLink, "acct_1")
	if err != nil || saved.HubID != other.HubID || saved.Address() != "agent:helper@"+other.HubID {
		t.Fatalf("saved = %+v, %v", saved, err)
	}
	older, _ := other.SignCard(hub, core.PublicCard{Handle: "helper", Kind: core.CardKindAgent, Name: "Old helper", Version: 1})
	kept, err := cards.SaveRemoteCard(ctx, older, core.RemoteCardFromLink, "")
	if err != nil || kept.Document.Card.Name != "Helper" {
		t.Fatalf("an older version replaced a newer one: %+v, %v", kept, err)
	}
}
