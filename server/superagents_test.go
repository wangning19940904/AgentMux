package server

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/wangning19940904/AgentMux/core"
	"github.com/wangning19940904/AgentMux/remote"
	"github.com/wangning19940904/AgentMux/superagent"
)

func TestSuperAgentRoutesRequireRuntime(t *testing.T) {
	srv := &Server{mux: http.NewServeMux()}
	srv.registerSuperAgentRoutes()
	for _, tc := range []struct{ method, path string }{
		{http.MethodGet, "/api/v1/super-agents"},
		{http.MethodPost, "/api/v1/super-agents"},
		{http.MethodDelete, "/api/v1/super-agents?id=x"},
		{http.MethodGet, "/api/v1/super-agents/routers"},
		{http.MethodPost, "/api/v1/super-agents/routers"},
		{http.MethodDelete, "/api/v1/super-agents/routers?id=x"},
		{http.MethodGet, "/api/v1/super-agents/activity?id=x"},
		{http.MethodGet, "/api/v1/super-agents/work"},
		{http.MethodGet, "/api/v1/super-agents/work/tasks"},
		{http.MethodGet, "/api/v1/super-agents/work/task?id=x"},
		{http.MethodPost, "/api/v1/super-agents/setup"},
		{http.MethodPost, "/api/v1/super-agents/trigger"},
		{http.MethodPost, "/api/v1/super-agents/tickets/stop"},
		{http.MethodPost, "/api/v1/super-agents/tickets/retry"},
		{http.MethodPost, "/api/v1/super-agents/timers/cancel"},
		{http.MethodPost, "/api/v1/super-agents/daily-report/run"},
		{http.MethodGet, "/api/v1/super-agents/reports?agent_id=x"},
		{http.MethodPost, "/api/v1/super-agents/reports/lesson"},
		{http.MethodGet, "/api/v1/super-agents/feishu/chats?channel_id=c"},
		{http.MethodGet, "/api/v1/super-agents/feishu/members?channel_id=c"},
		{http.MethodPost, "/api/v1/super-agents/feishu/users?channel_id=c"},
		{http.MethodGet, "/api/v1/super-agents/slack/chats?channel_id=c"},
		{http.MethodGet, "/api/v1/super-agents/slack/members?channel_id=c"},
		{http.MethodPost, "/api/v1/super-agents/slack/users?channel_id=c"},
		{http.MethodGet, "/api/v1/super-agents/slack/scopes?channel_id=c"},
		{http.MethodGet, "/api/v1/super-agents/github/setup"},
		{http.MethodPost, "/api/v1/super-agents/github/account"},
		{http.MethodGet, "/api/v1/super-agents/github/operator"},
		{http.MethodPost, "/api/v1/super-agents/github/login"},
		{http.MethodPost, "/api/v1/super-agents/github/login/poll"},
		{http.MethodPost, "/api/v1/super-agents/github/login/cancel"},
		{http.MethodPost, "/api/v1/super-agents/github/invite"},
		{http.MethodPost, "/hook/super-agent/github/src"},
		{http.MethodPost, "/hook/super-agent/callback/src"},
	} {
		recorder := httptest.NewRecorder()
		srv.mux.ServeHTTP(recorder, httptest.NewRequest(tc.method, tc.path, strings.NewReader("{}")))
		if recorder.Code != http.StatusServiceUnavailable {
			t.Errorf("%s %s: %d", tc.method, tc.path, recorder.Code)
		}
	}
}

func TestSuperAgentRoutesAreNotOpenToMembers(t *testing.T) {
	for _, route := range []struct{ method, path string }{
		{http.MethodGet, "/api/v1/super-agents"},
		{http.MethodPost, "/api/v1/super-agents"},
		{http.MethodPost, "/api/v1/super-agents/trigger"},
		{http.MethodPost, "/api/v1/super-agents/routers"},
		{http.MethodGet, "/api/v1/super-agents/work"},
		{http.MethodGet, "/api/v1/super-agents/work/tasks"},
		{http.MethodGet, "/api/v1/super-agents/work/task?id=x"},
		{http.MethodPost, "/api/v1/super-agents/tickets/stop"},
		{http.MethodPost, "/api/v1/super-agents/timers/cancel"},
		{http.MethodPost, "/api/v1/super-agents/daily-report/run"},
		{http.MethodGet, "/api/v1/super-agents/feishu/members"},
		{http.MethodGet, "/api/v1/super-agents/slack/chats"},
		{http.MethodGet, "/api/v1/super-agents/slack/members"},
		{http.MethodPost, "/api/v1/super-agents/slack/users"},
		{http.MethodGet, "/api/v1/super-agents/slack/scopes"},
		{http.MethodPost, "/api/v1/super-agents/github/account"},
		{http.MethodPost, "/api/v1/super-agents/github/login"},
		{http.MethodPost, "/api/v1/super-agents/github/invite"},
	} {
		if memberRouteAllowed(route.method, route.path) {
			t.Errorf("%s %s must stay Console-only: Super Agents hold credentials and control every worker", route.method, route.path)
		}
	}
}

func TestSuperAgentPromptPartsAreListed(t *testing.T) {
	srv := &Server{mux: http.NewServeMux()}
	srv.registerSuperAgentRoutes()
	recorder := httptest.NewRecorder()
	srv.mux.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/api/v1/super-agents/prompts", nil))
	var parts []superagent.PromptPart
	if err := json.Unmarshal(recorder.Body.Bytes(), &parts); err != nil || recorder.Code != http.StatusOK {
		t.Fatalf("status %d, %v", recorder.Code, err)
	}
	index := slices.IndexFunc(parts, func(part superagent.PromptPart) bool { return part.ID == "router.role" })
	if index < 0 || !parts[index].Editable || parts[index].Version == "" || !strings.Contains(parts[index].Text, "{name}") {
		t.Fatalf("parts = %+v", parts)
	}
	if memberRouteAllowed(http.MethodGet, "/api/v1/super-agents/prompts") {
		t.Fatal("prompt parts are for the Console")
	}
}

func TestSuperAgentGitHubHookStatusCodes(t *testing.T) {
	srv := &Server{mux: http.NewServeMux(), superAgents: superagent.New(superagent.Options{Store: emptySuperAgentStore{}})}
	srv.registerSuperAgentRoutes()
	recorder := httptest.NewRecorder()
	body := `{"zen":"keep it simple"}`
	mac := hmac.New(sha256.New, []byte("secret"))
	mac.Write([]byte(body))
	request := httptest.NewRequest(http.MethodPost, "/hook/super-agent/github/unknown", strings.NewReader(body))
	request.Header.Set("X-Hub-Signature-256", "sha256="+hex.EncodeToString(mac.Sum(nil)))
	srv.mux.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusNotFound {
		t.Fatalf("unknown source: %d", recorder.Code)
	}
}

func TestSuperAgentCallbackHookStatusCodes(t *testing.T) {
	srv := &Server{mux: http.NewServeMux(), superAgents: superagent.New(superagent.Options{Store: emptySuperAgentStore{}})}
	srv.registerSuperAgentRoutes()
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/hook/super-agent/callback/unknown", strings.NewReader(`{"text":"hello"}`))
	request.Header.Set("Authorization", "Bearer secret")
	srv.mux.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusNotFound {
		t.Fatalf("unknown source: %d", recorder.Code)
	}
}

type emptySuperAgentStore struct{ superagent.Store }

type fakeFeishuDirectory struct {
	chatIDs []string
	openIDs []string
	emails  []string
	err     error
}

func (f *fakeFeishuDirectory) Chats(context.Context, string) (superagent.FeishuChatList, error) {
	return superagent.FeishuChatList{Items: []superagent.FeishuChat{{ChatID: "oc_1", Name: "Team"}}}, f.err
}

func (f *fakeFeishuDirectory) Members(_ context.Context, _ string, chatIDs []string) (superagent.FeishuUserList, error) {
	f.chatIDs = chatIDs
	return superagent.FeishuUserList{Items: []superagent.FeishuUser{{OpenID: "ou_a", Name: "Alice"}}}, f.err
}

func (f *fakeFeishuDirectory) Users(_ context.Context, _ string, openIDs, emails []string) ([]superagent.FeishuUser, error) {
	f.openIDs, f.emails = openIDs, emails
	return []superagent.FeishuUser{{OpenID: "ou_d", Email: "dan@acme.com"}}, f.err
}

func TestFeishuDirectoryRoutes(t *testing.T) {
	srv, st := newTestServer(t)
	directory := &fakeFeishuDirectory{}
	srv.SetSuperAgents(nil, directory)
	for _, channel := range []core.Channel{{ID: "fs", Name: "Team bot", Type: "feishu"}, {ID: "sl", Name: "Slack bot", Type: "slack"}} {
		if err := st.UpsertChannel(context.Background(), &channel); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		method, path string
		body         any
		status       int
		contains     string
	}{
		{http.MethodGet, "/api/v1/super-agents/feishu/chats", nil, http.StatusBadRequest, "channel_id is required"},
		{http.MethodGet, "/api/v1/super-agents/feishu/chats?channel_id=missing", nil, http.StatusNotFound, "channel not found"},
		{http.MethodGet, "/api/v1/super-agents/feishu/chats?channel_id=sl", nil, http.StatusBadRequest, "not a Feishu channel"},
		{http.MethodGet, "/api/v1/super-agents/feishu/chats?channel_id=fs", nil, http.StatusOK, `"name":"Team"`},
		{http.MethodGet, "/api/v1/super-agents/feishu/members?channel_id=fs&chat_ids=oc_1,oc_2,oc_1", nil, http.StatusOK, `"name":"Alice"`},
		{http.MethodPost, "/api/v1/super-agents/feishu/users?channel_id=fs", map[string]any{"open_ids": []string{"ou_a"}, "emails": []string{"dan@acme.com"}}, http.StatusOK, `"open_id":"ou_d"`},
	} {
		recorder := doJSON(t, srv, tc.method, tc.path, tc.body)
		if recorder.Code != tc.status || !strings.Contains(recorder.Body.String(), tc.contains) {
			t.Errorf("%s %s: %d %s", tc.method, tc.path, recorder.Code, recorder.Body.String())
		}
	}
	if strings.Join(directory.chatIDs, ",") != "oc_1,oc_2" || strings.Join(directory.openIDs, ",") != "ou_a" || strings.Join(directory.emails, ",") != "dan@acme.com" {
		t.Fatalf("directory got chats=%v open_ids=%v emails=%v", directory.chatIDs, directory.openIDs, directory.emails)
	}

	directory.err = errors.New("99991672 Access denied. One of the following scopes is required: [im:chat:readonly]")
	recorder := doJSON(t, srv, http.MethodGet, "/api/v1/super-agents/feishu/chats?channel_id=fs", nil)
	if recorder.Code != http.StatusBadGateway || !strings.Contains(recorder.Body.String(), "im:chat:readonly") {
		t.Fatalf("a Feishu refusal must reach the Console with its reason: %d %s", recorder.Code, recorder.Body.String())
	}
	if strings.Contains(recorder.Body.String(), "apply_url") {
		t.Fatalf("a refusal that is not a typed scope error has no link: %s", recorder.Body.String())
	}

	applyURL := "https://open.feishu.cn/app/cli_a/auth?q=im:chat:readonly,im:chat&op_from=openapi&token_type=tenant"
	directory.err = &superagent.FeishuScopeError{Code: 99991672, Msg: "Access denied.", Scopes: []string{"im:chat:readonly", "im:chat"}, ApplyURL: applyURL}
	recorder = doJSON(t, srv, http.MethodGet, "/api/v1/super-agents/feishu/members?channel_id=fs", nil)
	var body struct {
		Error    string   `json:"error"`
		Scopes   []string `json:"scopes"`
		ApplyURL string   `json:"apply_url"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if recorder.Code != http.StatusBadGateway || body.Error != "99991672 Access denied." || strings.Join(body.Scopes, ",") != "im:chat:readonly,im:chat" || body.ApplyURL != applyURL {
		t.Fatalf("a missing scope reaches the Console with the link to request it: %d %s", recorder.Code, recorder.Body.String())
	}
}

// streamingInvokerStub is the remote daemon's Invoker. The rest of this test is
// the real SSE handler, so a change to that contract breaks the remote fleet here.
type streamingInvokerStub struct {
	core.Invoker
	run func(context.Context, core.InvocationRequest, core.InvocationEventSink) (core.InvocationResult, error)
}

func (s streamingInvokerStub) InvokeStream(ctx context.Context, req core.InvocationRequest, sink core.InvocationEventSink) (core.InvocationResult, error) {
	return s.run(ctx, req, sink)
}

type dialerToServer struct {
	address string
}

func (d dialerToServer) Get(string) (remote.Host, bool) {
	return remote.Host{ID: "h", Name: "devbox", RemoteAddr: "127.0.0.1:8765"}, true
}

func (d dialerToServer) DialContext(ctx context.Context, _, network string) (net.Conn, error) {
	return (&net.Dialer{}).DialContext(ctx, network, d.address)
}

func TestRemoteFleetAgainstRealInvocationStreamHandler(t *testing.T) {
	cases := []struct {
		name    string
		run     func(context.Context, core.InvocationRequest, core.InvocationEventSink) (core.InvocationResult, error)
		answer  string
		failure string
		retry   bool
	}{
		{name: "completes", answer: "from remote", run: func(_ context.Context, req core.InvocationRequest, sink core.InvocationEventSink) (core.InvocationResult, error) {
			_ = sink(core.InvocationStreamEvent{Type: "started"})
			result := core.InvocationResult{Answer: "from remote", ConversationID: req.ConversationID}
			_ = sink(core.InvocationStreamEvent{Type: "completed", Final: true, Result: &result})
			return result, nil
		}},
		{name: "turn fails after starting", failure: "tests failed", run: func(_ context.Context, _ core.InvocationRequest, sink core.InvocationEventSink) (core.InvocationResult, error) {
			_ = sink(core.InvocationStreamEvent{Type: "started"})
			return core.InvocationResult{}, errors.New("tests failed")
		}},
		{name: "busy before starting is retried", failure: "active invocation", retry: true, run: func(context.Context, core.InvocationRequest, core.InvocationEventSink) (core.InvocationResult, error) {
			return core.InvocationResult{}, fmt.Errorf("%w: conv", core.ErrInvocationBusy)
		}},
		{name: "missing agent is final", failure: "not found", run: func(context.Context, core.InvocationRequest, core.InvocationEventSink) (core.InvocationResult, error) {
			return core.InvocationResult{}, fmt.Errorf("%w: agent", core.ErrInvocationNotFound)
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			remoteDaemon := &Server{mux: http.NewServeMux(), invoker: streamingInvokerStub{run: tc.run}}
			remoteDaemon.mux.HandleFunc("POST /api/v1/invocations/stream", remoteDaemon.handleInvocationStream)
			server := httptest.NewServer(remoteDaemon.mux)
			defer server.Close()
			fleet := &superagent.Fleet{Hosts: dialerToServer{address: server.Listener.Addr().String()}}
			answer, err := fleet.Run(context.Background(), core.SuperAgentWorker{HostID: "h", AgentID: "a"}, "conv", "input", superagent.RunOptions{})
			if tc.failure == "" {
				if err != nil || answer != tc.answer {
					t.Fatalf("answer=%q err=%v", answer, err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.failure) || superagent.IsRetryable(err) != tc.retry {
				t.Fatalf("err=%v retryable=%v", err, superagent.IsRetryable(err))
			}
		})
	}
}

func TestLoopbackURL(t *testing.T) {
	for addr, want := range map[string]string{
		"127.0.0.1:8765": "http://127.0.0.1:8765",
		":9000":          "http://127.0.0.1:9000",
		"0.0.0.0:8765":   "http://127.0.0.1:8765",
		"[::]:8765":      "http://127.0.0.1:8765",
		"[::1]:8765":     "http://[::1]:8765",
		"":               "http://127.0.0.1:8765",
	} {
		if got := loopbackURL(addr); got != want {
			t.Errorf("loopbackURL(%q) = %q, want %q", addr, got, want)
		}
	}
}

type steeringInvokerStub struct {
	streamingInvokerStub
	err    error
	steers []string
}

func (s *steeringInvokerStub) SteerInvocation(_ context.Context, agentID, conversationID, text string) error {
	s.steers = append(s.steers, agentID+"/"+conversationID+": "+text)
	return s.err
}

// A hub's Fleet launches, steers and releases a worker on another machine
// through that machine's own API, which applies its own checks.
func TestFleetHostsAWorkerOnAnotherMachine(t *testing.T) {
	addTestRuntimeToPath(t, "codex")
	node, st := newTestServer(t)
	records := &agentRecords{Store: st, agents: map[string]core.SuperAgent{}}
	node.SetSuperAgents(superagent.New(superagent.Options{
		Store: records, StateDir: filepath.Join(t.TempDir(), "state"), RuntimeAvailable: AgentRuntimeAvailable,
	}), nil)
	steerer := &steeringInvokerStub{}
	node.invoker = steerer
	listener := httptest.NewServer(node.mux)
	defer listener.Close()
	fleet := &superagent.Fleet{Hosts: dialerToServer{address: listener.Listener.Addr().String()}}
	ctx := context.Background()

	if name, ok := fleet.MachineName("h"); !ok || name != "devbox" {
		t.Fatalf("machine name = %q %v", name, ok)
	}
	runtimes, err := fleet.Runtimes(ctx, "h")
	if err != nil || !slices.Contains(runtimes, "codex") {
		t.Fatalf("runtimes = %v err = %v", runtimes, err)
	}

	dir := t.TempDir()
	hosted, err := fleet.Launch(ctx, "h", core.HostedWorkerRequest{OwnerID: "sa_hub", OwnerName: "Builder", RuntimeID: "codex", Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	instance, _ := st.GetAgentInstance(ctx, hosted.AgentID)
	if instance == nil || instance.WorkDir != dir || !superagent.IsManagedAgent(*instance) || instance.RuntimeID != "codex" {
		t.Fatalf("hosted = %+v instance = %+v", hosted, instance)
	}
	// The worker is not an agent of the node's own: it gets no agent record
	// and stays out of the node's agent list.
	if len(records.agents) != 0 {
		t.Fatalf("agent records = %+v", records.agents)
	}

	// The node refuses what it would refuse for itself, and says why.
	_, err = fleet.Launch(ctx, "h", core.HostedWorkerRequest{OwnerID: "sa_hub", RuntimeID: "codex", Dir: filepath.Join(dir, "missing")})
	if err == nil || !strings.Contains(err.Error(), "does not exist on this machine") || superagent.IsRetryable(err) {
		t.Fatalf("err = %v", err)
	}
	_, err = fleet.Launch(ctx, "h", core.HostedWorkerRequest{OwnerID: "sa_hub", RuntimeID: "no-such-framework"})
	if err == nil || !strings.Contains(err.Error(), "not installed") {
		t.Fatalf("err = %v", err)
	}

	worker := core.SuperAgentWorker{HostID: "h", AgentID: hosted.AgentID}
	if err := fleet.Steer(ctx, worker, "conv-1", "use the other branch"); err != nil {
		t.Fatal(err)
	}
	if len(steerer.steers) != 1 || steerer.steers[0] != hosted.AgentID+"/conv-1: use the other branch" {
		t.Fatalf("steers = %v", steerer.steers)
	}
	steerer.err = core.ErrInvocationIdle
	if err := fleet.Steer(ctx, worker, "conv-1", "again"); !errors.Is(err, core.ErrInvocationIdle) {
		t.Fatalf("err = %v", err)
	}
	steerer.err = core.ErrSteerUnsupported
	if err := fleet.Steer(ctx, worker, "conv-1", "again"); !errors.Is(err, core.ErrSteerUnsupported) {
		t.Fatalf("err = %v", err)
	}

	if err := fleet.Release(ctx, "h", "sa_hub"); err != nil {
		t.Fatal(err)
	}
	if gone, _ := st.GetAgentInstance(ctx, hosted.AgentID); gone != nil {
		t.Fatal("the worker must be removed")
	}
}

// A machine whose AgentMux predates hosted workers answers the unknown path
// with something else; the hub says the machine needs an update and a remote
// steer falls back to waiting for the next turn.
func TestFleetReportsAnOutdatedMachine(t *testing.T) {
	old := http.NewServeMux()
	old.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("<!doctype html><title>AgentMux Console</title>"))
	})
	listener := httptest.NewServer(old)
	defer listener.Close()
	fleet := &superagent.Fleet{Hosts: dialerToServer{address: listener.Listener.Addr().String()}}
	ctx := context.Background()
	if _, err := fleet.Launch(ctx, "h", core.HostedWorkerRequest{OwnerID: "sa_hub", RuntimeID: "codex"}); !errors.Is(err, superagent.ErrMachineOutdated) {
		t.Fatalf("err = %v", err)
	}
	if err := fleet.Steer(ctx, core.SuperAgentWorker{HostID: "h", AgentID: "a"}, "c", "text"); !errors.Is(err, core.ErrSteerUnsupported) {
		t.Fatalf("err = %v", err)
	}
	if err := fleet.Release(ctx, "h", "sa_hub"); err != nil {
		t.Fatalf("release against an old machine must be a no-op: %v", err)
	}
}

func TestSuperAgentTicketsRouteListsNothingOnAFreshMachine(t *testing.T) {
	s, st := newTestServer(t)
	s.SetSuperAgents(superagent.New(superagent.Options{Store: &agentRecords{Store: st, agents: map[string]core.SuperAgent{}}}), nil)
	rec := doJSON(t, s, http.MethodGet, "/api/v1/super-agents/tickets", nil)
	if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != "[]" {
		t.Fatalf("code = %d body = %s", rec.Code, rec.Body.String())
	}
}

func TestSuperAgentTaskRoutes(t *testing.T) {
	s, st := newTestServer(t)
	s.SetSuperAgents(superagent.New(superagent.Options{Store: &agentRecords{Store: st, agents: map[string]core.SuperAgent{}}}), nil)
	rec := doJSON(t, s, http.MethodGet, "/api/v1/super-agents/work/tasks?offset=0&limit=20&q=x", nil)
	if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != `{"tasks":[],"total":0}` {
		t.Fatalf("code = %d body = %s", rec.Code, rec.Body.String())
	}
	if rec := doJSON(t, s, http.MethodGet, "/api/v1/super-agents/work/task?id=tk_missing", nil); rec.Code != http.StatusNotFound {
		t.Fatalf("missing task: code = %d body = %s", rec.Code, rec.Body.String())
	}
}

func TestSuperAgentWorkRouteListsNothingOnAFreshMachine(t *testing.T) {
	s, st := newTestServer(t)
	s.SetSuperAgents(superagent.New(superagent.Options{Store: &agentRecords{Store: st, agents: map[string]core.SuperAgent{}}}), nil)
	rec := doJSON(t, s, http.MethodGet, "/api/v1/super-agents/work", nil)
	if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != `{"routing":[],"tickets":[],"timers":[],"events":[]}` {
		t.Fatalf("code = %d body = %s", rec.Code, rec.Body.String())
	}
}

type fakeSlackDirectory struct {
	chatIDs []string
	userIDs []string
	emails  []string
	err     error
}

func (f *fakeSlackDirectory) Chats(_ context.Context, _ string) (superagent.SlackChatList, error) {
	if f.err != nil {
		return superagent.SlackChatList{}, f.err
	}
	botIn := true
	return superagent.SlackChatList{Items: []superagent.SlackChat{{ChatID: "C_ENG", Name: "engineering", BotIn: &botIn}}}, nil
}

func (f *fakeSlackDirectory) Members(_ context.Context, _ string, chatIDs []string) (superagent.SlackUserList, error) {
	f.chatIDs = chatIDs
	if f.err != nil {
		return superagent.SlackUserList{}, f.err
	}
	return superagent.SlackUserList{Items: []superagent.SlackUser{{UserID: "U01ALICE", DisplayName: "Alice", ChatIDs: []string{"C_ENG"}}}}, nil
}

func (f *fakeSlackDirectory) Users(_ context.Context, _ string, userIDs, emails []string) ([]superagent.SlackUser, error) {
	f.userIDs, f.emails = userIDs, emails
	if f.err != nil {
		return nil, f.err
	}
	return []superagent.SlackUser{{UserID: "U02DAN", DisplayName: "Dan", Email: "dan@acme.com"}}, nil
}

func (f *fakeSlackDirectory) ScopeStatus(_ context.Context, _ string) (superagent.SlackScopeStatus, error) {
	if f.err != nil {
		return superagent.SlackScopeStatus{}, f.err
	}
	return superagent.SlackScopeStatus{Granted: []string{"chat:write"}, Missing: []string{"channels:history"}, BotName: "agentmux", Team: "Acme"}, nil
}

func TestSlackDirectoryRoutes(t *testing.T) {
	srv, st := newTestServer(t)
	directory := &fakeSlackDirectory{}
	srv.SetSlackDirectory(directory)
	for _, channel := range []core.Channel{{ID: "fs", Name: "Team bot", Type: "feishu"}, {ID: "sl", Name: "Slack bot", Type: "slack"}} {
		if err := st.UpsertChannel(context.Background(), &channel); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		method, path string
		body         any
		status       int
		contains     string
	}{
		{http.MethodGet, "/api/v1/super-agents/slack/chats", nil, http.StatusBadRequest, "channel_id is required"},
		{http.MethodGet, "/api/v1/super-agents/slack/chats?channel_id=missing", nil, http.StatusNotFound, "channel not found"},
		{http.MethodGet, "/api/v1/super-agents/slack/chats?channel_id=fs", nil, http.StatusBadRequest, "not a Slack channel"},
		{http.MethodGet, "/api/v1/super-agents/slack/chats?channel_id=sl", nil, http.StatusOK, `"name":"engineering"`},
		{http.MethodGet, "/api/v1/super-agents/slack/members?channel_id=sl&chat_ids=C_1,C_2,C_1", nil, http.StatusOK, `"user_id":"U01ALICE"`},
		{http.MethodPost, "/api/v1/super-agents/slack/users?channel_id=sl", map[string]any{"user_ids": []string{"U01ALICE"}, "emails": []string{"dan@acme.com"}}, http.StatusOK, `"user_id":"U02DAN"`},
		{http.MethodGet, "/api/v1/super-agents/slack/scopes?channel_id=sl", nil, http.StatusOK, `"missing":["channels:history"]`},
	} {
		recorder := doJSON(t, srv, tc.method, tc.path, tc.body)
		if recorder.Code != tc.status || !strings.Contains(recorder.Body.String(), tc.contains) {
			t.Errorf("%s %s: %d %s", tc.method, tc.path, recorder.Code, recorder.Body.String())
		}
	}
	if strings.Join(directory.chatIDs, ",") != "C_1,C_2" || strings.Join(directory.userIDs, ",") != "U01ALICE" || strings.Join(directory.emails, ",") != "dan@acme.com" {
		t.Fatalf("captured = %+v", directory)
	}
	directory.err = &superagent.SlackScopeError{Method: "conversations.list", Needed: "channels:read"}
	recorder := doJSON(t, srv, http.MethodGet, "/api/v1/super-agents/slack/chats?channel_id=sl", nil)
	if recorder.Code != http.StatusBadGateway || !strings.Contains(recorder.Body.String(), `"scopes":["channels:read"]`) {
		t.Fatalf("scope error = %d %s", recorder.Code, recorder.Body.String())
	}
}
