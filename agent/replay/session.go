package replay

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/wangning19940904/AgentMux/core"
)

// directivePattern lets a prompt pick a fixture: "replay:approval" anywhere in
// the text plays that fixture from its first turn and makes it the session's
// fixture for the turns after.
var directivePattern = regexp.MustCompile(`(?i)(?:^|\s)replay:([a-z0-9][a-z0-9_.-]*)`)

func randomID() string {
	b := make([]byte, 6)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("%x", time.Now().UnixNano())
	}
	return hex.EncodeToString(b)
}

type session struct {
	agent    *Agent
	id       string
	workDir  string
	progress *progress // guarded by agent.mu
	log      *transcript

	mu     sync.Mutex
	seq    int
	active *activeTurn
	closed bool
}

type activeTurn struct {
	id        string
	cancel    context.CancelFunc
	interrupt chan struct{}
	once      sync.Once
	// pending is the live id of the permission the turn waits on.
	pending   string
	decisions chan string
}

func (t *activeTurn) stop() { t.once.Do(func() { close(t.interrupt) }) }

func (s *session) ID() string { return s.id }

// NativeSessionID is the id StartSessionResume takes back.
func (s *session) NativeSessionID() string { return s.id }

// ActiveTurnID returns the running turn's id, or "".
func (s *session) ActiveTurnID() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.active == nil {
		return ""
	}
	return s.active.id
}

// nextTurn picks the fixture turn this prompt plays and advances the cursor.
func (s *session) nextTurn(text string) (*Fixture, Turn, error) {
	a := s.agent
	a.mu.Lock()
	defer a.mu.Unlock()
	if m := directivePattern.FindStringSubmatch(text); m != nil {
		name := strings.ToLower(m[1])
		if _, ok := a.lib.Get(name); !ok {
			return nil, Turn{}, fmt.Errorf("replay: unknown fixture %q (have %s)", name, strings.Join(a.lib.Names(), ", "))
		}
		s.progress.fixture, s.progress.cursor = name, 0
	}
	fixture, ok := a.lib.Get(s.progress.fixture)
	if !ok {
		return nil, Turn{}, fmt.Errorf("replay: unknown fixture %q", s.progress.fixture)
	}
	turn := fixture.Turns[s.progress.cursor%len(fixture.Turns)]
	s.progress.cursor = (s.progress.cursor + 1) % len(fixture.Turns)
	return fixture, turn, nil
}

// Send plays the next recorded turn. A prompt containing "replay:<scenario>"
// switches to that fixture first. When a fixture runs out of turns it starts
// over.
func (s *session) Send(ctx context.Context, text string) (<-chan *core.Event, error) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil, errors.New("replay: session is closed")
	}
	if s.active != nil {
		s.mu.Unlock()
		return nil, errors.New("replay: a turn is already running")
	}
	s.mu.Unlock()
	_, turn, err := s.nextTurn(text)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	s.seq++
	turnCtx, cancel := context.WithCancel(ctx)
	t := &activeTurn{
		id:        fmt.Sprintf("%s-turn-%d", s.id, s.seq),
		cancel:    cancel,
		interrupt: make(chan struct{}),
		decisions: make(chan string, 1),
	}
	s.active = t
	s.mu.Unlock()
	s.log.beginTurn(t.id, text)
	out := make(chan *core.Event, 16)
	go s.play(turnCtx, t, turn, out)
	return out, nil
}

func (s *session) play(ctx context.Context, t *activeTurn, turn Turn, out chan<- *core.Event) {
	defer close(out)
	defer s.log.endTurn()
	defer t.cancel()
	defer func() {
		s.mu.Lock()
		if s.active == t {
			s.active = nil
		}
		s.mu.Unlock()
	}()
	accumulated := map[string]string{}
	decision := ""
	for _, rec := range turn.Events {
		if rec.When != "" && !decisionMatches(rec.When, decision) {
			continue
		}
		if !s.wait(ctx, t, rec.AfterMs) {
			s.stopped(ctx, t, out)
			return
		}
		ev := rec.event(s.resolveText(rec, accumulated))
		s.localize(t, ev)
		if ev.Type == core.EventPermission {
			s.mu.Lock()
			t.pending = ev.Interaction.ID
			s.mu.Unlock()
		}
		if !s.emit(ctx, t, out, ev) {
			s.stopped(ctx, t, out)
			return
		}
		s.log.event(ev)
		if ev.Type == core.EventPermission {
			select {
			case decision = <-t.decisions:
				s.log.decision(decision)
			case <-t.interrupt:
				s.stopped(ctx, t, out)
				return
			case <-ctx.Done():
				s.stopped(ctx, t, out)
				return
			}
		}
	}
}

// resolveText applies Delta: output and thinking accumulate per item, the way
// adapters send the whole text so far on each event.
func (s *session) resolveText(rec Record, accumulated map[string]string) string {
	if rec.Type != core.EventOutput && rec.Type != core.EventThinking {
		return rec.Text
	}
	key := string(rec.Type) + "\x00" + rec.ItemID
	if rec.Text != "" {
		accumulated[key] = rec.Text
		return rec.Text
	}
	if rec.Delta != "" {
		accumulated[key] += rec.Delta
		return accumulated[key]
	}
	return ""
}

// localize rewrites recorded ids so they are unique to this live turn: the
// same fixture can play many times, and interaction ids are stored.
func (s *session) localize(t *activeTurn, ev *core.Event) {
	ev.TurnID = t.id
	if ev.EventID != "" {
		ev.EventID = t.id + ":" + ev.EventID
	}
	if ev.Interaction != nil {
		ev.Interaction.ID = t.id + ":" + ev.Interaction.ID
		ev.Interaction.ThreadID = s.id
		ev.Interaction.TurnID = t.id
		if ev.Interaction.Cwd == "" {
			ev.Interaction.Cwd = s.workDir
		}
	}
}

func (s *session) wait(ctx context.Context, t *activeTurn, afterMs int64) bool {
	speed := s.agent.speed
	if afterMs <= 0 || speed == 0 {
		select {
		case <-ctx.Done():
			return false
		case <-t.interrupt:
			return false
		default:
			return true
		}
	}
	timer := time.NewTimer(time.Duration(float64(afterMs) * float64(time.Millisecond) / speed))
	defer timer.Stop()
	select {
	case <-timer.C:
		return true
	case <-ctx.Done():
		return false
	case <-t.interrupt:
		return false
	}
}

func (s *session) emit(ctx context.Context, t *activeTurn, out chan<- *core.Event, ev *core.Event) bool {
	select {
	case out <- ev:
		return true
	case <-ctx.Done():
		return false
	case <-t.interrupt:
		return false
	}
}

// stopped ends a turn cut short the way the Codex adapter reports it: an
// interrupted model response, or the context's error.
func (s *session) stopped(ctx context.Context, t *activeTurn, out chan<- *core.Event) {
	var ev *core.Event
	select {
	case <-t.interrupt:
		ev = &core.Event{Type: core.EventModelResponse, EventID: t.id + ":interrupted", TurnID: t.id, Status: "interrupted", Err: context.Canceled}
	default:
		err := ctx.Err()
		if err == nil {
			err = context.Canceled
		}
		ev = &core.Event{Type: core.EventError, TurnID: t.id, Err: err}
	}
	s.log.event(ev)
	// The consumer drains until close; never block on a gone reader.
	select {
	case out <- ev:
	default:
	}
}

// decisionMatches reports whether a "when" condition holds for the turn's
// latest permission answer.
func decisionMatches(when, decision string) bool {
	if strings.EqualFold(when, decision) {
		return true
	}
	switch strings.ToLower(when) {
	case "accept":
		return decision == "accept" || decision == "acceptForSession" || decision == "answered"
	case "decline":
		return decision == "decline" || decision == "cancel"
	}
	return false
}

// RespondPermission answers the pending permission of the running turn.
func (s *session) RespondPermission(ctx context.Context, allow bool) error {
	s.mu.Lock()
	id := ""
	if s.active != nil {
		id = s.active.pending
	}
	s.mu.Unlock()
	if id == "" {
		return errors.New("replay: no pending permission request")
	}
	decision := "decline"
	if allow {
		decision = "accept"
	}
	return s.ResolveInteraction(ctx, id, core.AgentInteractionResponse{Decision: decision})
}

// ResolveInteraction answers the permission the running turn waits on. The
// recorded events marked with a matching "when" play next.
func (s *session) ResolveInteraction(_ context.Context, interactionID string, response core.AgentInteractionResponse) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	t := s.active
	if t == nil || t.pending == "" || t.pending != interactionID {
		return fmt.Errorf("replay: interaction %q is not pending", interactionID)
	}
	t.pending = ""
	decision := strings.TrimSpace(response.Decision)
	if decision == "" {
		decision = "answered"
	}
	t.decisions <- decision
	return nil
}

// Steer is refused: a recording cannot take new input mid-turn. The engine
// keeps the message queued and runs it as the next turn.
func (s *session) Steer(context.Context, string) error {
	return &core.SteerRejectedError{Reason: "the replay agent plays recorded turns and cannot take input mid-turn"}
}

// Interrupt stops the running turn, which ends with an interrupted model
// response.
func (s *session) Interrupt(context.Context) error {
	s.mu.Lock()
	t := s.active
	s.mu.Unlock()
	if t == nil {
		return errors.New("replay: no turn is running")
	}
	t.stop()
	return nil
}

// Close interrupts any running turn. The session's place in its fixture is
// kept so StartSessionResume can continue it.
func (s *session) Close(context.Context) error {
	s.mu.Lock()
	s.closed = true
	t := s.active
	s.mu.Unlock()
	if t != nil {
		t.stop()
	}
	return nil
}
