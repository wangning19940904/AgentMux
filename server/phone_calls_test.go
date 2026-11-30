package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/wangning19940904/AgentMux/core"
	"github.com/wangning19940904/AgentMux/phonecall"
)

type phoneCallTestStore struct {
	mu    sync.Mutex
	calls map[string]core.PhoneCall
}

func (m *phoneCallTestStore) SavePhoneCall(_ context.Context, call core.PhoneCall) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.calls[call.ID] = call
	return nil
}

func (m *phoneCallTestStore) GetPhoneCall(_ context.Context, id string) (*core.PhoneCall, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if call, ok := m.calls[id]; ok {
		return &call, nil
	}
	return nil, nil
}

func (m *phoneCallTestStore) ListPhoneCalls(context.Context, int) ([]core.PhoneCall, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []core.PhoneCall{}
	for _, c := range m.calls {
		out = append(out, c)
	}
	return out, nil
}

func (m *phoneCallTestStore) ListOpenPhoneCalls(context.Context) ([]core.PhoneCall, error) {
	return nil, nil
}

type phoneCallTestProvider struct{ dialed int }

func (p *phoneCallTestProvider) Name() string { return "test" }
func (p *phoneCallTestProvider) Status(context.Context) core.PhoneCallProviderStatus {
	return core.PhoneCallProviderStatus{Provider: "test", Available: true, SignedIn: true}
}
func (p *phoneCallTestProvider) Submit(context.Context, core.PhoneCallRequest) (phonecall.Submission, error) {
	p.dialed++
	return phonecall.Submission{}, &phonecall.Error{Code: phonecall.CodeAuthRequired, Message: "sign in"}
}
func (p *phoneCallTestProvider) Poll(context.Context, string) (phonecall.Progress, error) {
	return phonecall.Progress{}, nil
}
func (p *phoneCallTestProvider) Hangup(context.Context, string) error { return nil }

func TestPhoneCallRoutes(t *testing.T) {
	provider := &phoneCallTestProvider{}
	s := &Server{mux: http.NewServeMux()}
	s.phoneCalls = phonecall.New(phonecall.Options{
		Store: &phoneCallTestStore{calls: map[string]core.PhoneCall{}}, Providers: []phonecall.Provider{provider},
	})
	defer s.phoneCalls.Close()
	s.registerPhoneCallRoutes()

	do := func(method, path, body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		s.mux.ServeHTTP(rec, httptest.NewRequest(method, path, strings.NewReader(body)))
		return rec
	}
	if rec := do(http.MethodPost, "/api/v1/phone-calls", `{"request":{"name":"王","target_phone":"abc"}}`); rec.Code != http.StatusBadRequest || provider.dialed != 0 {
		t.Fatalf("invalid request: %d %s dialed=%d", rec.Code, rec.Body, provider.dialed)
	}
	full := `{"request":{"name":"王","target_phone":"10086","objective":"o","background":"b","strategy":"s","user_profile":"u","constraints":"c"}}`
	rec := do(http.MethodPost, "/api/v1/phone-calls", full)
	var body struct {
		Code string         `json:"code"`
		Call core.PhoneCall `json:"call"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	if rec.Code != http.StatusUnauthorized || body.Code != phonecall.CodeAuthRequired || body.Call.Status != core.PhoneCallFailed {
		t.Fatalf("auth failure: %d %s", rec.Code, rec.Body)
	}
	if rec := do(http.MethodGet, "/api/v1/phone-calls/"+body.Call.ID, ""); rec.Code != http.StatusOK {
		t.Fatalf("get: %d", rec.Code)
	}
	if rec := do(http.MethodGet, "/api/v1/phone-calls/nope", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("missing: %d", rec.Code)
	}
	rec = do(http.MethodGet, "/api/v1/phone-calls", "")
	var overview phonecall.Overview
	if err := json.Unmarshal(rec.Body.Bytes(), &overview); err != nil || len(overview.Calls) != 1 || len(overview.Providers) != 1 {
		t.Fatalf("overview: %s %v", rec.Body, err)
	}
	if rec := do(http.MethodPost, "/api/v1/phone-calls/login", ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("login without QR sign-in: %d %s", rec.Code, rec.Body)
	}
}

func TestPhoneCallRoutesAreAdminOnly(t *testing.T) {
	for path := range memberRoutePolicy {
		if strings.HasPrefix(path, "/api/v1/phone-calls") {
			t.Fatalf("%s is open to members", path)
		}
	}
}
