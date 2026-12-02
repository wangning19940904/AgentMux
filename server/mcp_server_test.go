package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/wangning19940904/AgentMux/mcpserver"
	"github.com/wangning19940904/AgentMux/superagent"
)

// The MCP server is on the loopback listener's mux, takes the Ticket token
// instead of the bridge token, and is not on the hub listener.
func TestMCPServerIsOnTheLoopbackListenerOnly(t *testing.T) {
	s, _ := newTestServer(t)
	s.cfg.Bridge.Enabled, s.cfg.Bridge.Token = true, "bridge-secret"
	s.cfg.Hub.ClientAPI = true
	s.SetSuperAgents(superagent.New(superagent.Options{Store: noTickets{}}), nil)
	post := func(handler http.Handler, remote, token string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodPost, mcpserver.Path, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
		request.RemoteAddr = remote
		request.Header.Set("Authorization", "Bearer "+token)
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, request)
		return recorder
	}
	loopback := s.withAuth(s.mux)
	got := post(loopback, "127.0.0.1:40000", "amd1..tkt_none.secret")
	if got.Code != http.StatusUnauthorized || !strings.Contains(got.Body.String(), "names no Ticket") {
		t.Fatalf("unknown Ticket token = %d %s", got.Code, got.Body)
	}
	// The bridge token is not a Ticket's token.
	got = post(loopback, "127.0.0.1:40000", "bridge-secret")
	if got.Code != http.StatusUnauthorized || !strings.Contains(got.Body.String(), "not a dispatch token") {
		t.Fatalf("bridge token = %d %s", got.Code, got.Body)
	}
	// A caller on the network is refused before its token is read.
	if got = post(loopback, "10.0.0.8:40000", "amd1..tkt_none.secret"); got.Code != http.StatusForbidden {
		t.Fatalf("from the network = %d", got.Code)
	}
	if got = post(s.hubListenerHandler(), "127.0.0.1:40000", "amd1..tkt_none.secret"); got.Code != http.StatusNotFound {
		t.Fatalf("on the hub listener = %d %s", got.Code, got.Body)
	}
}
