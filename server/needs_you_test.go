package server

import (
	"net/http"
	"testing"

	"github.com/wangning19940904/AgentMux/core"
)

func TestNeedsYouIsEachPersonsOwn(t *testing.T) {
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
	var contact core.MailContact
	bob.mustOK(http.MethodPost, "/api/v1/mailbox/contacts", map[string]string{"a": "person:bob", "b": "agent:ops"}, &contact)

	var mine needsYouResponse
	admin.mustOK(http.MethodGet, "/api/v1/needs-you", nil, &mine)
	if len(mine.Items) != 1 || mine.Items[0].Kind != core.NeedsYouContactRequest || mine.Items[0].ID != contact.ID {
		t.Fatalf("the administrator's list = %+v", mine.Items)
	}
	var bobs needsYouResponse
	bob.mustOK(http.MethodGet, "/api/v1/needs-you", nil, &bobs)
	if len(bobs.Items) != 0 {
		t.Fatalf("bob waits on nothing of his own: %+v", bobs.Items)
	}
	admin.mustOK(http.MethodPost, "/api/v1/mailbox/contacts/accept", map[string]string{"id": contact.ID}, nil)
	admin.mustOK(http.MethodGet, "/api/v1/needs-you", nil, &mine)
	if len(mine.Items) != 0 {
		t.Fatalf("an accepted contact still waits: %+v", mine.Items)
	}
}
