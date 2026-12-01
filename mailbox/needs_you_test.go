package mailbox

import (
	"context"
	"testing"

	"github.com/wangning19940904/AgentMux/core"
)

func kinds(items []core.NeedsYouItem) map[string]int {
	out := map[string]int{}
	for _, item := range items {
		out[item.Kind]++
	}
	return out
}

func TestNeedsYouListsPausedThreadsAndContactRequestsOfWhatTheViewerOwns(t *testing.T) {
	f, _ := newPolicyFixture(t)
	ctx := context.Background()
	f.befriend("agent:planner", "agent:reviewer")
	f.setHub(core.NetworkLimits{ThreadTurns: 1})
	thread := f.mustSend("agent:planner", "agent:reviewer", "turn").Thread
	if _, err := f.send("agent:reviewer", "agent:planner", "turn 2"); err == nil {
		t.Fatal("the thread did not pause")
	}
	// Alice asks for a contact between her agent and Bob; it waits for Bob.
	contact, err := f.service.AddContact(ctx, alice, "agent:planner", "person:bob")
	if err != nil || contact.Status != core.MailContactPending {
		t.Fatalf("contact = %+v, %v", contact, err)
	}

	items, err := f.service.NeedsYou(ctx, bob)
	if err != nil {
		t.Fatal(err)
	}
	if got := kinds(items); got[core.NeedsYouPausedThread] != 1 || got[core.NeedsYouContactRequest] != 1 || len(items) != 2 {
		t.Fatalf("bob's items = %+v", items)
	}
	for _, item := range items {
		switch item.Kind {
		case core.NeedsYouPausedThread:
			if item.ID != thread || item.Action != "extend" || item.Since.IsZero() || item.Waiting == "" {
				t.Fatalf("paused thread item = %+v", item)
			}
		case core.NeedsYouContactRequest:
			if item.ID != contact.ID || item.Action != "accept" || item.Waiting != "alice" || item.Title != "Planner asks to write to bob" {
				t.Fatalf("contact item = %+v", item)
			}
		}
	}
	// Alice waits on Bob's answer to the contact, not the other way round.
	items, _ = f.service.NeedsYou(ctx, alice)
	if got := kinds(items); got[core.NeedsYouContactRequest] != 0 || got[core.NeedsYouPausedThread] != 1 {
		t.Fatalf("alice's items = %+v", items)
	}
	if items, _ := f.service.NeedsYou(ctx, Viewer{Address: "person:carol", Owner: "ten_carol"}); len(items) != 0 {
		t.Fatalf("carol's items = %+v", items)
	}
	if _, err := f.service.ExtendThread(ctx, bob, thread); err != nil {
		t.Fatal(err)
	}
	if items, _ := f.service.NeedsYou(ctx, alice); len(items) != 0 {
		t.Fatalf("an extended thread still waits: %+v", items)
	}
}
