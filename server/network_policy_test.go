package server

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/wangning19940904/AgentMux/core"
	"github.com/wangning19940904/AgentMux/mailbox"
)

func TestPeopleManageTheNetworksControlsThroughTheAPI(t *testing.T) {
	host := newAccountHost(t, true)
	records := withAgents(t, host.srv, host.st)
	bridge := host.bearer(t, "bridge-secret")
	bridge.mustOK(http.MethodPost, "/api/v1/auth/setup", map[string]string{"login": "root", "password": "root-password-1"}, nil)
	admin := host.browser(t)
	if code := admin.signIn("root", "root-password-1"); code != http.StatusOK {
		t.Fatalf("admin sign-in = %d", code)
	}
	admin.mustOK(http.MethodPost, "/api/v1/accounts", map[string]any{"login": "bob", "password": "bob-password-1"}, nil)
	bob := host.browser(t)
	if bob.signIn("bob", "bob-password-1") != http.StatusOK {
		t.Fatal("member sign-in failed")
	}
	records.addAgent(t, "ops", "Ops")

	// The hub's limits are the administrators'.
	if code := bob.do(http.MethodGet, "/api/v1/network/policy", nil, nil); code != http.StatusForbidden {
		t.Fatalf("member reading the policy = %d", code)
	}
	if code := admin.do(http.MethodPut, "/api/v1/network/policy", map[string]any{"limits": map[string]int{"thread_turns": 50}}, nil); code != http.StatusUnprocessableEntity {
		t.Fatalf("a looser hub limit = %d", code)
	}
	var policy mailbox.PolicyView
	admin.mustOK(http.MethodPut, "/api/v1/network/policy", map[string]any{"limits": map[string]int{"thread_turns": 6}}, &policy)
	if policy.Effective.ThreadTurns != 6 || policy.Effective.PairPerHour != 40 || !strings.Contains(strings.Join(policy.Notes, " "), "not enforced") {
		t.Fatalf("policy = %+v", policy)
	}
	if limits := host.srv.NetworkHubLimits(context.Background()); limits.ThreadTurns != 6 {
		t.Fatalf("hub limits = %+v", limits)
	}

	// The owner of the local side of a contact limits it.
	var contact core.MailContact
	bob.mustOK(http.MethodPost, "/api/v1/mailbox/contacts", map[string]string{"a": "person:bob", "b": "agent:ops"}, &contact)
	admin.mustOK(http.MethodPost, "/api/v1/mailbox/contacts/accept", map[string]string{"id": contact.ID}, &contact)
	limitsPath := "/api/v1/network/contacts/" + contact.ID + "/limits"
	if code := bob.do(http.MethodPut, limitsPath, map[string]any{"limits": map[string]int{"thread_turns": 7}}, nil); code != http.StatusUnprocessableEntity {
		t.Fatalf("a looser contact limit = %d", code)
	}
	var view mailbox.ContactPolicyView
	bob.mustOK(http.MethodPut, limitsPath, map[string]any{"limits": map[string]int{"thread_turns": 4}, "grant": "delegate"}, &view)
	if view.Local != "person:bob" || view.Remote != "agent:ops" || view.Effective.ThreadTurns != 4 || view.Grant != core.GrantDelegate {
		t.Fatalf("view = %+v", view)
	}
	bob.mustOK(http.MethodGet, limitsPath, nil, &view)
	if view.Limits.ThreadTurns != 4 {
		t.Fatalf("read back = %+v", view)
	}

	// Blocks are each owner's.
	var block core.NetworkBlock
	bob.mustOK(http.MethodPost, "/api/v1/network/blocks", map[string]string{"scope": "hub", "value": "hxabcdefghijklmnop"}, &block)
	var blocks []core.NetworkBlock
	admin.mustOK(http.MethodGet, "/api/v1/network/blocks", nil, &blocks)
	if len(blocks) != 1 || blocks[0].Owner == "" {
		t.Fatalf("blocks = %+v", blocks)
	}
	bob.mustOK(http.MethodDelete, "/api/v1/network/blocks/"+block.ID, nil, nil)
	bob.mustOK(http.MethodGet, "/api/v1/network/blocks", nil, &blocks)
	if len(blocks) != 0 {
		t.Fatalf("blocks after removal = %+v", blocks)
	}

	// Threads with parties of other owners are listed for their owners.
	bob.mustOK(http.MethodPost, "/api/v1/mailbox/messages", map[string]string{"to": "agent:ops", "text": "status?"}, nil)
	var threads []mailbox.ThreadView
	bob.mustOK(http.MethodGet, "/api/v1/network/threads", nil, &threads)
	if len(threads) != 1 || !threads[0].CanExtend {
		t.Fatalf("threads = %+v", threads)
	}
	bob.mustOK(http.MethodPost, "/api/v1/network/threads/"+threads[0].ID+"/extend", nil, nil)
	if code := bob.do(http.MethodPost, "/api/v1/network/threads/th_missing/extend", nil, nil); code != http.StatusUnprocessableEntity {
		t.Fatalf("extending a missing thread = %d", code)
	}
	// Bob's message reached the administrators' agent marked as another owner's.
	if events := records.events("ops"); len(events) != 1 || events[0].External == nil || events[0].External.Grant != core.GrantAsk {
		t.Fatalf("events = %+v", events)
	}
}

func TestMembersReachOnlyTheirOwnNetworkControls(t *testing.T) {
	for _, route := range []struct {
		method, path string
		allowed      bool
	}{
		{http.MethodGet, "/api/v1/network/blocks", true},
		{http.MethodDelete, "/api/v1/network/blocks/blk_1", true},
		{http.MethodGet, "/api/v1/network/threads", true},
		{http.MethodPost, "/api/v1/network/threads/th_1/extend", true},
		{http.MethodPut, "/api/v1/network/contacts/c_1/limits", true},
		{http.MethodGet, "/api/v1/network/policy", false},
		{http.MethodPut, "/api/v1/network/policy", false},
		{http.MethodPost, "/api/v1/network/threads/th_1", false},
		{http.MethodDelete, "/api/v1/network/contacts/c_1/limits", false},
	} {
		if got := memberRouteAllowed(route.method, route.path); got != route.allowed {
			t.Errorf("%s %s: allowed = %v", route.method, route.path, got)
		}
	}
}
