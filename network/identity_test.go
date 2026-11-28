package network

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/wangning19940904/AgentMux/core"
)

func TestHubIDBelongsToKey(t *testing.T) {
	identity, err := GenerateIdentity()
	if err != nil {
		t.Fatal(err)
	}
	if !core.IsHubID(identity.HubID) {
		t.Fatalf("hub id %q is not a hub id", identity.HubID)
	}
	if core.IsHubID("dev_1234567890abcdef") || core.IsHubID("hub") || core.IsHubID("") {
		t.Fatal("a device id or the word hub passed as a hub id")
	}
	descriptor := identity.Descriptor("test hub", []string{"http://[::1]:8768"}, time.Now())
	if _, _, err := CheckDescriptor(descriptor); err != nil {
		t.Fatalf("own descriptor refused: %v", err)
	}
	other, err := GenerateIdentity()
	if err != nil {
		t.Fatal(err)
	}
	descriptor.HubID = other.HubID
	if _, _, err := CheckDescriptor(descriptor); err == nil {
		t.Fatal("a descriptor carrying another hub's id was accepted")
	}
}

func TestIdentitySurvivesTheStore(t *testing.T) {
	identity, err := GenerateIdentity()
	if err != nil {
		t.Fatal(err)
	}
	loaded, err := LoadIdentity(identity.Stored())
	if err != nil {
		t.Fatal(err)
	}
	signature, err := loaded.Sign(map[string]string{"hello": "world"})
	if err != nil {
		t.Fatal(err)
	}
	if err := Verify(identity.SignPublic, map[string]string{"hello": "world"}, signature); err != nil {
		t.Fatalf("a reloaded identity signs differently: %v", err)
	}
	stored := identity.Stored()
	stored.HubID = "hx" + strings.Repeat("a", 16)
	if _, err := LoadIdentity(stored); err == nil {
		t.Fatal("an identity with a foreign hub id was loaded")
	}
}

func TestCanonicalIgnoresFieldOrder(t *testing.T) {
	a, err := Canonical(json.RawMessage(`{"b":1,"a":{"y":"<x>","x":[2,1]}}`))
	if err != nil {
		t.Fatal(err)
	}
	b, err := Canonical(json.RawMessage(`{ "a": {"x":[2,1], "y":"<x>"}, "b": 1 }`))
	if err != nil {
		t.Fatal(err)
	}
	if string(a) != string(b) {
		t.Fatalf("canonical forms differ:\n%s\n%s", a, b)
	}
	if want := `{"a":{"x":[2,1],"y":"<x>"},"b":1}`; string(a) != want {
		t.Fatalf("canonical form is %s, want %s", a, want)
	}
}

func TestCardDocument(t *testing.T) {
	identity, err := GenerateIdentity()
	if err != nil {
		t.Fatal(err)
	}
	hub := identity.Descriptor("Alice's hub", []string{"http://10.0.0.5:8768"}, time.Date(2026, 11, 28, 10, 0, 0, 0, time.UTC))
	card := core.PublicCard{
		Handle: "reviewer", Kind: core.CardKindAgent, Name: "Reviewer", OwnerName: "Alice",
		Skills:      []core.CardSkill{{ID: "review", Name: "Code review", Tags: []string{"go"}}},
		Accepts:     []string{core.GrantAsk},
		InboundMode: core.InboundContactsOnly, Version: 3, UpdatedAt: time.Date(2026, 11, 28, 9, 0, 0, 0, time.UTC),
	}
	document, err := identity.SignCard(hub, card)
	if err != nil {
		t.Fatal(err)
	}
	link, err := CardLink(document)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := ParseCard(link)
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifyCard(parsed); err != nil {
		t.Fatalf("a card that went through a link is refused: %v", err)
	}
	raw, _ := json.Marshal(document)
	if parsed, err = ParseCard(string(raw)); err != nil || VerifyCard(parsed) != nil {
		t.Fatalf("a card shared as JSON is refused: %v", err)
	}

	changed := document
	changed.Card.Name = "Reviewer (trusted)"
	if err := VerifyCard(changed); err == nil {
		t.Fatal("a card whose name was changed after signing was accepted")
	}

	// Another hub cannot pass its own card off under this hub's id.
	other, err := GenerateIdentity()
	if err != nil {
		t.Fatal(err)
	}
	forged, err := other.SignCard(hub, card)
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifyCard(forged); err == nil {
		t.Fatal("a card signed by another hub's key was accepted")
	}
}

func TestEnvelopeSignatureAndSeal(t *testing.T) {
	alice, err := GenerateIdentity()
	if err != nil {
		t.Fatal(err)
	}
	bob, err := GenerateIdentity()
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := Seal(&bob.BoxPublic, []byte(`{"text":"hello"}`))
	if err != nil {
		t.Fatal(err)
	}
	envelope := core.Envelope{
		V: core.EnvelopeVersion, ID: "env_1", Type: core.EnvelopeMessage, FromHub: alice.HubID, ToHub: bob.HubID,
		SentAt: time.Date(2026, 11, 28, 10, 0, 0, 0, time.UTC), Sealed: sealed,
	}
	header, err := alice.SignEnvelope(envelope)
	if err != nil {
		t.Fatal(err)
	}

	// The envelope crosses the wire as JSON and is checked on the other side.
	raw, _ := json.Marshal(envelope)
	var received core.Envelope
	if err := json.Unmarshal(raw, &received); err != nil {
		t.Fatal(err)
	}
	if err := VerifyEnvelope(alice.SignPublic, received, header); err != nil {
		t.Fatalf("an untouched envelope is refused: %v", err)
	}
	body, err := bob.Open(received.Sealed)
	if err != nil || string(body) != `{"text":"hello"}` {
		t.Fatalf("bob cannot open his own mail: %q, %v", body, err)
	}
	if _, err := alice.Open(received.Sealed); err == nil {
		t.Fatal("the sender's hub opened a body sealed to another hub")
	}

	received.ToHub = alice.HubID
	if err := VerifyEnvelope(alice.SignPublic, received, header); err == nil {
		t.Fatal("an envelope readdressed after signing was accepted")
	}
	if err := VerifyEnvelope(bob.SignPublic, envelope, header); err == nil {
		t.Fatal("an envelope was accepted against another hub's key")
	}
	if err := VerifyEnvelope(alice.SignPublic, envelope, strings.TrimPrefix(header, "ed25519=")); err == nil {
		t.Fatal("a signature header without its scheme was accepted")
	}
}

func TestLimitsOnlyTighten(t *testing.T) {
	limits := core.DefaultNetworkLimits().Tighten(core.NetworkLimits{ThreadTurns: 4, PairPerHour: 400, ContactTokensPerDay: 5000})
	if limits.ThreadTurns != 4 {
		t.Fatalf("a stricter thread limit was not applied: %d", limits.ThreadTurns)
	}
	if limits.PairPerHour != 40 {
		t.Fatalf("a looser hourly limit was applied: %d", limits.PairPerHour)
	}
	if limits.ContactTokensPerDay != 5000 {
		t.Fatalf("a token budget was not applied: %d", limits.ContactTokensPerDay)
	}
	if again := limits.Tighten(core.NetworkLimits{ContactTokensPerDay: 9000}); again.ContactTokensPerDay != 5000 {
		t.Fatalf("a looser token budget was applied: %d", again.ContactTokensPerDay)
	}
}
