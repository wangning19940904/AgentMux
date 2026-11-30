package phonecall

import (
	"context"
	"errors"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/wangning19940904/AgentMux/core"
)

type memStore struct {
	mu    sync.Mutex
	calls map[string]core.PhoneCall
	saves int
}

func newMemStore() *memStore { return &memStore{calls: map[string]core.PhoneCall{}} }

func (m *memStore) SavePhoneCall(_ context.Context, call core.PhoneCall) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.calls[call.ID] = call
	m.saves++
	return nil
}

func (m *memStore) GetPhoneCall(_ context.Context, id string) (*core.PhoneCall, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	call, ok := m.calls[id]
	if !ok {
		return nil, nil
	}
	return &call, nil
}

func (m *memStore) ListPhoneCalls(_ context.Context, _ int) ([]core.PhoneCall, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []core.PhoneCall{}
	for _, c := range m.calls {
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out, nil
}

func (m *memStore) ListOpenPhoneCalls(ctx context.Context) ([]core.PhoneCall, error) {
	all, _ := m.ListPhoneCalls(ctx, 0)
	out := []core.PhoneCall{}
	for _, c := range all {
		if !core.PhoneCallTerminal(c.Status) {
			out = append(out, c)
		}
	}
	return out, nil
}

type fakeProvider struct {
	mu        sync.Mutex
	submitted []core.PhoneCallRequest
	submitErr error
	polls     []Progress // returned in order; the last repeats
	pollErr   error
	hangups   []string
}

func (f *fakeProvider) Name() string { return "fake" }

func (f *fakeProvider) Voices() []string { return CallpilotVoices }

func (f *fakeProvider) Status(context.Context) core.PhoneCallProviderStatus {
	return core.PhoneCallProviderStatus{Provider: "fake", Available: true, SignedIn: true}
}

func (f *fakeProvider) Submit(_ context.Context, req core.PhoneCallRequest) (Submission, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.submitted = append(f.submitted, req)
	if f.submitErr != nil {
		return Submission{}, f.submitErr
	}
	return Submission{TaskID: "call-7", WatchURL: "https://example.test/watch"}, nil
}

func (f *fakeProvider) Poll(context.Context, string) (Progress, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.pollErr != nil {
		return Progress{}, f.pollErr
	}
	p := f.polls[0]
	if len(f.polls) > 1 {
		f.polls = f.polls[1:]
	}
	return p, nil
}

func (f *fakeProvider) Hangup(_ context.Context, taskID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.hangups = append(f.hangups, taskID)
	return nil
}

func validRequest() core.PhoneCallRequest {
	return core.PhoneCallRequest{
		Name: "王", TargetPhone: "+86 138-0000-0000", Objective: "确认明天晚上七点两位的座位",
		Background: "用户想订位", Strategy: "简短问候后确认时间人数", UserProfile: "委托人姓王", Constraints: "只询问，不付款",
	}
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("condition not reached")
}

func TestPlaceFollowsCallToTheEnd(t *testing.T) {
	st := newMemStore()
	fp := &fakeProvider{polls: []Progress{
		{Stage: "ringing", Status: core.PhoneCallDialing},
		{Stage: "speaking", Status: core.PhoneCallInProgress, Transcript: []core.PhoneCallTranscriptEntry{{Type: "text", Role: "ai", Content: "您好"}}},
		{Stage: "finished", Status: core.PhoneCallEnded, Terminal: true, Transcript: []core.PhoneCallTranscriptEntry{
			{Type: "text", Role: "ai", Content: "您好"}, {Type: "text", Role: "remote", Content: "有位"},
		}},
	}}
	svc := New(Options{Store: st, Providers: []Provider{fp}, PollInterval: time.Millisecond})
	defer svc.Close()
	updates, stop := svc.Subscribe()
	defer stop()

	call, err := svc.Place(context.Background(), PlaceRequest{Request: validRequest(), Meeting: &core.PhoneCallMeetingRef{ChannelID: "c", MeetingID: "m"}})
	if err != nil {
		t.Fatal(err)
	}
	if call.TaskID != "call-7" || call.Status != core.PhoneCallQueued || call.WatchURL == "" || call.Meeting == nil {
		t.Fatalf("placed call = %+v", call)
	}
	if got := fp.submitted[0]; got.TargetPhone != "+8613800000000" || got.Language != "zh" {
		t.Fatalf("submitted = %+v", got)
	}
	waitFor(t, func() bool {
		c, _ := st.GetPhoneCall(context.Background(), call.ID)
		return c != nil && c.Status == core.PhoneCallEnded
	})
	final, _ := svc.Get(context.Background(), call.ID)
	if len(final.Transcript) != 2 || final.ConnectedAt.IsZero() || final.EndedAt.IsZero() || final.Stage != "finished" {
		t.Fatalf("final = %+v", final)
	}
	seen := map[string]bool{}
	for len(updates) > 0 {
		seen[(<-updates).Status] = true
	}
	for _, s := range []string{core.PhoneCallSubmitting, core.PhoneCallQueued, core.PhoneCallDialing, core.PhoneCallInProgress, core.PhoneCallEnded} {
		if !seen[s] {
			t.Errorf("no update with status %s (saw %v)", s, seen)
		}
	}
}

func TestPlaceRejectsBadRequestsWithoutDialing(t *testing.T) {
	fp := &fakeProvider{}
	svc := New(Options{Store: newMemStore(), Providers: []Provider{fp}})
	defer svc.Close()
	cases := map[string]func(*core.PhoneCallRequest){
		"missing objective": func(r *core.PhoneCallRequest) { r.Objective = " " },
		"letters in phone":  func(r *core.PhoneCallRequest) { r.TargetPhone = "call me" },
		"same caller":       func(r *core.PhoneCallRequest) { r.CallerPhone = r.TargetPhone },
		"bad language":      func(r *core.PhoneCallRequest) { r.Language = "fr" },
		"unknown voice":     func(r *core.PhoneCallRequest) { r.Voice = "robot" },
	}
	for name, mutate := range cases {
		req := validRequest()
		mutate(&req)
		_, err := svc.Place(context.Background(), PlaceRequest{Request: req})
		var verr *ValidationError
		if !errors.As(err, &verr) {
			t.Errorf("%s: err = %v, want a validation error", name, err)
		}
	}
	if len(fp.submitted) != 0 {
		t.Fatalf("dialed %d times", len(fp.submitted))
	}
}

func TestAcceptanceUnknownIsNeverRetried(t *testing.T) {
	st := newMemStore()
	fp := &fakeProvider{submitErr: &Error{Code: CodeAcceptanceUnknown, Message: "lost"}}
	svc := New(Options{Store: st, Providers: []Provider{fp}})
	defer svc.Close()
	call, err := svc.Place(context.Background(), PlaceRequest{Request: validRequest()})
	if err == nil || call.Status != core.PhoneCallUnknown {
		t.Fatalf("call=%+v err=%v", call, err)
	}
	if len(fp.submitted) != 1 {
		t.Fatalf("submitted %d times", len(fp.submitted))
	}
}

func TestHangupAndResumeAfterRestart(t *testing.T) {
	st := newMemStore()
	now := time.Now().UTC()
	_ = st.SavePhoneCall(context.Background(), core.PhoneCall{ID: "open", Provider: "fake", TaskID: "call-9", Status: core.PhoneCallInProgress, CreatedAt: now, UpdatedAt: now})
	_ = st.SavePhoneCall(context.Background(), core.PhoneCall{ID: "lost", Provider: "fake", Status: core.PhoneCallSubmitting, CreatedAt: now, UpdatedAt: now})
	fp := &fakeProvider{polls: []Progress{{Stage: "speaking", Status: core.PhoneCallInProgress}}}
	svc := New(Options{Store: st, Providers: []Provider{fp}, PollInterval: time.Millisecond})
	defer svc.Close()
	if err := svc.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	if lost, _ := svc.Get(context.Background(), "lost"); lost.Status != core.PhoneCallUnknown {
		t.Fatalf("lost = %+v", lost)
	}
	call, err := svc.Hangup(context.Background(), "open")
	if err != nil || call.HangupAt.IsZero() || len(fp.hangups) != 1 || fp.hangups[0] != "call-9" {
		t.Fatalf("call=%+v err=%v hangups=%v", call, err, fp.hangups)
	}
	fp.mu.Lock()
	fp.polls = []Progress{{Stage: "finished", Status: core.PhoneCallEnded, Terminal: true}}
	fp.mu.Unlock()
	waitFor(t, func() bool {
		c, _ := st.GetPhoneCall(context.Background(), "open")
		return c.Status == core.PhoneCallEnded
	})
}

func TestIdlePollsDoNotRewriteTheCall(t *testing.T) {
	st := newMemStore()
	fp := &fakeProvider{polls: []Progress{{Stage: "ringing", Status: core.PhoneCallDialing}}}
	svc := New(Options{Store: st, Providers: []Provider{fp}, PollInterval: time.Millisecond})
	if _, err := svc.Place(context.Background(), PlaceRequest{Request: validRequest()}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond)
	svc.Close()
	st.mu.Lock()
	defer st.mu.Unlock()
	// submitting, queued, then one change to dialing.
	if st.saves != 3 {
		t.Fatalf("saves = %d, want 3", st.saves)
	}
}

func TestNormalizePhoneAndLanguage(t *testing.T) {
	for raw, want := range map[string]string{"+1 (202) 555-0123": "+12025550123", "10086": "10086", "138 0000 0000": "13800000000"} {
		if got, ok := NormalizePhone(raw); !ok || got != want {
			t.Errorf("NormalizePhone(%q) = %q, %v", raw, got, ok)
		}
	}
	for _, bad := range []string{"12", "1+2", "abc", "+"} {
		if _, ok := NormalizePhone(bad); ok {
			t.Errorf("NormalizePhone(%q) accepted", bad)
		}
	}
	if DefaultLanguage("+12025550123") != "en" || DefaultLanguage("+8613800000000") != "zh" || DefaultLanguage("10086") != "zh" {
		t.Fatal("DefaultLanguage")
	}
}
