package phonecall

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/wangning19940904/AgentMux/core"
)

// Store keeps calls. store.Store implements it.
type Store interface {
	SavePhoneCall(ctx context.Context, call core.PhoneCall) error
	GetPhoneCall(ctx context.Context, id string) (*core.PhoneCall, error)
	ListPhoneCalls(ctx context.Context, limit int) ([]core.PhoneCall, error)
	ListOpenPhoneCalls(ctx context.Context) ([]core.PhoneCall, error)
}

// Options configure a Service.
type Options struct {
	Store     Store
	Providers []Provider
	Log       *slog.Logger
	// PollInterval is the wait between polls of a live call (default 2s).
	PollInterval time.Duration
	// MaxFollow is how long a call is followed before it is given up as
	// unknown (default 2h).
	MaxFollow time.Duration
	now       func() time.Time
}

// Overview is what the Meetings workspace shows about calls.
type Overview struct {
	Providers []core.PhoneCallProviderStatus `json:"providers"`
	Calls     []core.PhoneCall               `json:"calls"`
}

// PlaceRequest is one call to place.
type PlaceRequest struct {
	Provider  string                    `json:"provider,omitempty"`
	Request   core.PhoneCallRequest     `json:"request"`
	Meeting   *core.PhoneCallMeetingRef `json:"meeting,omitempty"`
	CreatedBy string                    `json:"-"`
}

// Service places calls and follows them until they end.
type Service struct {
	store     Store
	providers map[string]Provider
	order     []string
	log       *slog.Logger
	interval  time.Duration
	maxFollow time.Duration
	now       func() time.Time

	mu        sync.Mutex
	following map[string]context.CancelFunc
	subs      map[int]chan core.PhoneCall
	nextSub   int
	closed    bool
	wg        sync.WaitGroup
}

// New builds the service. Call Start to resume calls left open by a restart.
func New(opts Options) *Service {
	s := &Service{
		store: opts.Store, providers: map[string]Provider{}, log: opts.Log,
		interval: opts.PollInterval, maxFollow: opts.MaxFollow, now: opts.now,
		following: map[string]context.CancelFunc{}, subs: map[int]chan core.PhoneCall{},
	}
	if s.log == nil {
		s.log = slog.Default()
	}
	if s.interval <= 0 {
		s.interval = 2 * time.Second
	}
	if s.maxFollow <= 0 {
		s.maxFollow = 2 * time.Hour
	}
	if s.now == nil {
		s.now = func() time.Time { return time.Now().UTC() }
	}
	for _, p := range opts.Providers {
		if p == nil {
			continue
		}
		s.providers[p.Name()] = p
		s.order = append(s.order, p.Name())
	}
	return s
}

// Start follows every call a previous run left open.
func (s *Service) Start(ctx context.Context) error {
	calls, err := s.store.ListOpenPhoneCalls(ctx)
	if err != nil {
		return err
	}
	for _, call := range calls {
		if call.TaskID == "" {
			// It never reached the provider, or the answer was lost: whether
			// the phone rang is unknown, and it is not placed again.
			call.Status = core.PhoneCallUnknown
			call.Error = "AgentMux stopped while the call was being placed; check the provider before calling again"
			call.UpdatedAt = s.now()
			_ = s.save(ctx, call)
			continue
		}
		s.follow(call.ID)
	}
	return nil
}

// Close stops following calls. The calls themselves go on at the provider.
func (s *Service) Close() {
	s.mu.Lock()
	s.closed = true
	for _, cancel := range s.following {
		cancel()
	}
	for id, ch := range s.subs {
		close(ch)
		delete(s.subs, id)
	}
	s.mu.Unlock()
	s.wg.Wait()
}

// Overview returns provider status and the newest calls.
func (s *Service) Overview(ctx context.Context, limit int) (Overview, error) {
	calls, err := s.store.ListPhoneCalls(ctx, limit)
	if err != nil {
		return Overview{}, err
	}
	out := Overview{Calls: calls, Providers: make([]core.PhoneCallProviderStatus, 0, len(s.order))}
	var mu sync.Mutex
	var wg sync.WaitGroup
	statuses := make([]core.PhoneCallProviderStatus, len(s.order))
	for i, name := range s.order {
		wg.Add(1)
		go func() {
			defer wg.Done()
			st := s.providers[name].Status(ctx)
			mu.Lock()
			statuses[i] = st
			mu.Unlock()
		}()
	}
	wg.Wait()
	out.Providers = append(out.Providers, statuses...)
	return out, nil
}

// Get returns one call.
func (s *Service) Get(ctx context.Context, id string) (core.PhoneCall, error) {
	call, err := s.store.GetPhoneCall(ctx, strings.TrimSpace(id))
	if err != nil {
		return core.PhoneCall{}, err
	}
	if call == nil {
		return core.PhoneCall{}, ErrNotFound
	}
	return *call, nil
}

// ErrNotFound is returned for an unknown call id.
var ErrNotFound = errors.New("phone call not found")

// ValidationError is a request the operator has to fix.
type ValidationError struct{ Message string }

func (e *ValidationError) Error() string { return e.Message }

// Place validates the request and dials. The returned call has a task id
// when the provider accepted it; its later progress arrives by Subscribe.
func (s *Service) Place(ctx context.Context, req PlaceRequest) (core.PhoneCall, error) {
	provider, err := s.provider(req.Provider)
	if err != nil {
		return core.PhoneCall{}, err
	}
	request, err := NormalizeRequest(req.Request)
	if err != nil {
		return core.PhoneCall{}, err
	}
	if voices := s.voices(provider); request.Voice != "" && len(voices) > 0 && !slices.Contains(voices, request.Voice) {
		return core.PhoneCall{}, &ValidationError{Message: fmt.Sprintf("voice must be one of %s", strings.Join(voices, ", "))}
	}
	now := s.now()
	call := core.PhoneCall{
		ID: newID(), Provider: provider.Name(), Request: request, Status: core.PhoneCallSubmitting,
		Meeting: normalizeMeeting(req.Meeting), CreatedBy: req.CreatedBy, CreatedAt: now, UpdatedAt: now,
		Transcript: []core.PhoneCallTranscriptEntry{},
	}
	if err := s.save(ctx, call); err != nil {
		return core.PhoneCall{}, err
	}
	// The call must not be lost if the browser goes away mid-request.
	submitCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Minute)
	sub, err := provider.Submit(submitCtx, request)
	cancel()
	call.UpdatedAt = s.now()
	if err != nil {
		if ErrorCode(err) == CodeAcceptanceUnknown {
			call.Status = core.PhoneCallUnknown
			call.Error = "The provider did not confirm the call. It may have been placed: check before calling again."
		} else {
			call.Status = core.PhoneCallFailed
			call.Error = err.Error()
			call.EndedAt = call.UpdatedAt
		}
		_ = s.save(context.WithoutCancel(ctx), call)
		return call, err
	}
	call.TaskID, call.WatchURL, call.Status = sub.TaskID, sub.WatchURL, core.PhoneCallQueued
	if err := s.save(context.WithoutCancel(ctx), call); err != nil {
		s.log.Warn("phone call accepted but not saved", "call", call.ID, "err", err)
	}
	s.follow(call.ID)
	return call, nil
}

// Hangup asks the provider to end a live call.
func (s *Service) Hangup(ctx context.Context, id string) (core.PhoneCall, error) {
	call, err := s.Get(ctx, id)
	if err != nil {
		return core.PhoneCall{}, err
	}
	if core.PhoneCallTerminal(call.Status) {
		return call, nil
	}
	if call.TaskID == "" {
		return call, &ValidationError{Message: "this call has no provider task to end"}
	}
	provider, err := s.provider(call.Provider)
	if err != nil {
		return call, err
	}
	hangErr := provider.Hangup(ctx, call.TaskID)
	call.HangupAt = s.now()
	call.UpdatedAt = call.HangupAt
	if hangErr != nil {
		call.Error = "Hang-up was not confirmed: " + hangErr.Error()
	}
	_ = s.save(ctx, call)
	s.follow(call.ID)
	return call, hangErr
}

// BeginLogin starts a QR sign-in with a provider that has one.
func (s *Service) BeginLogin(ctx context.Context, providerName string) (core.PhoneCallLogin, error) {
	lp, err := s.loginProvider(providerName)
	if err != nil {
		return core.PhoneCallLogin{}, err
	}
	return lp.BeginLogin(ctx)
}

// CompleteLogin checks a QR sign-in once.
func (s *Service) CompleteLogin(ctx context.Context, providerName, loginID string) (core.PhoneCallLogin, error) {
	lp, err := s.loginProvider(providerName)
	if err != nil {
		return core.PhoneCallLogin{}, err
	}
	if strings.TrimSpace(loginID) == "" {
		return core.PhoneCallLogin{}, &ValidationError{Message: "login_id is required"}
	}
	return lp.CompleteLogin(ctx, strings.TrimSpace(loginID))
}

// Subscribe delivers every saved change of a call. Slow readers miss
// updates rather than slowing the calls.
func (s *Service) Subscribe() (<-chan core.PhoneCall, func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ch := make(chan core.PhoneCall, 64)
	if s.closed {
		close(ch)
		return ch, func() {}
	}
	s.nextSub++
	id := s.nextSub
	s.subs[id] = ch
	var once sync.Once
	return ch, func() {
		once.Do(func() {
			s.mu.Lock()
			if sub, ok := s.subs[id]; ok {
				delete(s.subs, id)
				close(sub)
			}
			s.mu.Unlock()
		})
	}
}

func (s *Service) save(ctx context.Context, call core.PhoneCall) error {
	if err := s.store.SavePhoneCall(ctx, call); err != nil {
		return err
	}
	s.mu.Lock()
	for _, ch := range s.subs {
		select {
		case ch <- call:
		default:
		}
	}
	s.mu.Unlock()
	return nil
}

// follow polls a call until it ends; a call already followed is left alone.
func (s *Service) follow(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	if _, ok := s.following[id]; ok {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.following[id] = cancel
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		defer func() {
			s.mu.Lock()
			delete(s.following, id)
			s.mu.Unlock()
			cancel()
		}()
		s.poll(ctx, id)
	}()
}

func (s *Service) poll(ctx context.Context, id string) {
	wait := time.Duration(0)
	for {
		if wait > 0 {
			timer := time.NewTimer(wait)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
		}
		if ctx.Err() != nil {
			return
		}
		next, done := s.pollOnce(ctx, id)
		if done {
			return
		}
		wait = next
	}
}

// pollOnce polls a call once and returns the wait before the next poll, or
// done when the call needs no more polling.
func (s *Service) pollOnce(ctx context.Context, id string) (time.Duration, bool) {
	call, err := s.Get(ctx, id)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return 0, true
		}
		return s.interval * 5, false
	}
	if core.PhoneCallTerminal(call.Status) || call.TaskID == "" {
		return 0, true
	}
	provider, err := s.provider(call.Provider)
	if err != nil {
		return 0, true
	}
	if s.now().Sub(call.CreatedAt) > s.maxFollow {
		call.Status, call.Error, call.UpdatedAt = core.PhoneCallUnknown, "Stopped following the call after "+s.maxFollow.String(), s.now()
		_ = s.save(ctx, call)
		return 0, true
	}
	pollCtx, cancel := context.WithTimeout(ctx, time.Minute)
	progress, err := provider.Poll(pollCtx, call.TaskID)
	cancel()
	if ctx.Err() != nil {
		return 0, true
	}
	now := s.now()
	if err != nil {
		call.PollFailures++
		call.LastPolledAt = now
		wait := s.interval * time.Duration(min(call.PollFailures, 8))
		if !retryable(err) {
			wait = max(wait, 15*time.Second)
		}
		wait = max(wait, retryAfter(err))
		message := err.Error()
		if ErrorCode(err) == CodeAuthRequired {
			message = "Sign in to the calling service again to keep following this call."
		}
		if call.Error != message || call.PollFailures == 1 {
			call.Error = message
			call.UpdatedAt = now
			_ = s.save(ctx, call)
		}
		return wait, false
	}
	updated := applyProgress(call, progress, now)
	if changed(call, updated) {
		updated.UpdatedAt = now
		if err := s.save(ctx, updated); err != nil {
			s.log.Warn("phone call update not saved", "call", call.ID, "err", err)
		}
	}
	if core.PhoneCallTerminal(updated.Status) {
		return 0, true
	}
	return max(s.interval, progress.RetryAfter), false
}

func applyProgress(call core.PhoneCall, p Progress, now time.Time) core.PhoneCall {
	out := call
	out.LastPolledAt = now
	out.PollFailures = 0
	if strings.HasPrefix(out.Error, "Sign in to the calling service") || (out.Error != "" && out.HangupAt.IsZero()) {
		out.Error = ""
	}
	if p.Stage != "" {
		out.Stage = p.Stage
	}
	if p.Status != "" {
		out.Status = p.Status
	}
	if p.Terminal && !core.PhoneCallTerminal(out.Status) {
		out.Status = core.PhoneCallEnded
	}
	if p.Transcript != nil {
		out.Transcript = p.Transcript
	}
	if out.ConnectedAt.IsZero() && (out.Status == core.PhoneCallInProgress || hasRemoteSpeech(out.Transcript)) {
		out.ConnectedAt = now
	}
	if core.PhoneCallTerminal(out.Status) && out.EndedAt.IsZero() {
		out.EndedAt = now
	}
	return out
}

func hasRemoteSpeech(entries []core.PhoneCallTranscriptEntry) bool {
	for _, e := range entries {
		if e.Type == "text" && e.Role == "remote" && strings.TrimSpace(e.Content) != "" {
			return true
		}
	}
	return false
}

// changed ignores the poll bookkeeping, so an idle call is not rewritten
// every two seconds.
func changed(before, after core.PhoneCall) bool {
	before.LastPolledAt, after.LastPolledAt = time.Time{}, time.Time{}
	a, _ := json.Marshal(before)
	b, _ := json.Marshal(after)
	return string(a) != string(b)
}

func (s *Service) provider(name string) (Provider, error) {
	name = strings.TrimSpace(name)
	if name == "" && len(s.order) > 0 {
		name = s.order[0]
	}
	p, ok := s.providers[name]
	if !ok {
		return nil, &ValidationError{Message: fmt.Sprintf("unknown phone call provider %q", name)}
	}
	return p, nil
}

func (s *Service) loginProvider(name string) (LoginProvider, error) {
	p, err := s.provider(name)
	if err != nil {
		return nil, err
	}
	lp, ok := p.(LoginProvider)
	if !ok {
		return nil, &ValidationError{Message: fmt.Sprintf("provider %q has no QR sign-in", p.Name())}
	}
	return lp, nil
}

func (s *Service) voices(p Provider) []string {
	if v, ok := p.(VoiceLister); ok {
		return v.Voices()
	}
	return nil
}

const maxFieldRunes = 4000

// NormalizeRequest trims the request, normalizes the phone numbers and
// checks what every provider needs.
func NormalizeRequest(req core.PhoneCallRequest) (core.PhoneCallRequest, error) {
	fields := []*string{&req.Name, &req.TargetPhone, &req.TargetName, &req.CallerPhone, &req.Language, &req.Voice,
		&req.Objective, &req.Background, &req.Strategy, &req.UserProfile, &req.Constraints}
	for _, f := range fields {
		*f = strings.TrimSpace(*f)
		if utf8.RuneCountInString(*f) > maxFieldRunes {
			return req, &ValidationError{Message: fmt.Sprintf("each field is limited to %d characters", maxFieldRunes)}
		}
	}
	var missing []string
	for name, value := range map[string]string{
		"name": req.Name, "target_phone": req.TargetPhone, "objective": req.Objective, "background": req.Background,
		"strategy": req.Strategy, "user_profile": req.UserProfile, "constraints": req.Constraints,
	} {
		if value == "" {
			missing = append(missing, name)
		}
	}
	if len(missing) > 0 {
		slices.Sort(missing)
		return req, &ValidationError{Message: "required: " + strings.Join(missing, ", ")}
	}
	phone, ok := NormalizePhone(req.TargetPhone)
	if !ok {
		return req, &ValidationError{Message: "target_phone must be a phone number: digits, optionally starting with +"}
	}
	req.TargetPhone = phone
	if req.CallerPhone != "" {
		caller, ok := NormalizePhone(req.CallerPhone)
		if !ok {
			return req, &ValidationError{Message: "caller_phone must be a phone number"}
		}
		if caller == req.TargetPhone {
			return req, &ValidationError{Message: "caller_phone is your own call-back number; it cannot be the number being called"}
		}
		req.CallerPhone = caller
	}
	if req.Language == "" {
		req.Language = DefaultLanguage(req.TargetPhone)
	}
	if req.Language != "zh" && req.Language != "en" {
		return req, &ValidationError{Message: "language must be zh or en"}
	}
	if req.Voice == "default" {
		req.Voice = ""
	}
	return req, nil
}

// NormalizePhone drops spaces, dashes, dots and brackets. It accepts 3 to 20
// digits with an optional leading +, which covers service numbers like 10086.
func NormalizePhone(raw string) (string, bool) {
	var b strings.Builder
	for i, r := range strings.TrimSpace(raw) {
		switch {
		case r >= '0' && r <= '9':
			b.WriteRune(r)
		case r == '+' && i == 0:
			b.WriteRune(r)
		case r == ' ' || r == '-' || r == '.' || r == '(' || r == ')':
		default:
			return "", false
		}
	}
	out := b.String()
	digits := strings.TrimPrefix(out, "+")
	if len(digits) < 3 || len(digits) > 20 || strings.Contains(digits, "+") {
		return "", false
	}
	return out, true
}

// DefaultLanguage follows the skill's rule: Chinese for mainland and local
// numbers, English for other country codes.
func DefaultLanguage(phone string) string {
	if !strings.HasPrefix(phone, "+") || strings.HasPrefix(phone, "+86") {
		return "zh"
	}
	return "en"
}

func normalizeMeeting(ref *core.PhoneCallMeetingRef) *core.PhoneCallMeetingRef {
	if ref == nil || strings.TrimSpace(ref.MeetingID) == "" || strings.TrimSpace(ref.ChannelID) == "" {
		return nil
	}
	out := core.PhoneCallMeetingRef{
		TargetID: strings.TrimSpace(ref.TargetID), ChannelID: strings.TrimSpace(ref.ChannelID),
		MeetingID: strings.TrimSpace(ref.MeetingID), Topic: strings.TrimSpace(ref.Topic),
	}
	return &out
}

func newID() string {
	var b [10]byte
	_, _ = rand.Read(b[:])
	return "pc_" + hex.EncodeToString(b[:])
}
