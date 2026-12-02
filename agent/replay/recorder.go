package replay

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/user"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/wangning19940904/AgentMux/core"
)

// Placeholders a recording writes in place of machine-specific values.
const (
	PlaceholderWorkDir = "/home/user/acme/app"
	PlaceholderHome    = "/home/user"
	PlaceholderUser    = "user"
	PlaceholderHost    = "host"
	PlaceholderModel   = "replay-model"
)

// RecordOptions configures a Recorder.
type RecordOptions struct {
	Scenario    string
	Description string
	// WorkDir is replaced with PlaceholderWorkDir in everything recorded.
	WorkDir string
	// Replace adds further literal replacements (real value -> placeholder).
	Replace map[string]string
	// KeepModelNames keeps the model names in token usage. By default they
	// become PlaceholderModel, since they can name a private gateway.
	KeepModelNames bool
	// Now is the clock; nil means time.Now.
	Now func() time.Time
}

// Recorder writes the events of real turns as a fixture. It scrubs the work
// directory, home directory, user name and host name. Read every recording
// before committing it: a tool's output can carry anything.
type Recorder struct {
	mu         sync.Mutex
	w          io.Writer
	scrub      *strings.Replacer
	now        func() time.Time
	keepModels bool
	last       time.Time
	err        error
	decision   string
	// accumulated holds the turn's text per type and item, to write deltas.
	accumulated map[string]string
}

// NewRecorder writes the fixture header to w.
func NewRecorder(w io.Writer, opts RecordOptions) (*Recorder, error) {
	if strings.TrimSpace(opts.Scenario) == "" {
		return nil, fmt.Errorf("replay: a recording needs a scenario name")
	}
	r := &Recorder{w: w, scrub: newScrubber(opts), now: opts.Now, keepModels: opts.KeepModelNames}
	if r.now == nil {
		r.now = time.Now
	}
	r.write(Record{Replay: recordHeader, Version: FormatVersion, Scenario: opts.Scenario, Description: r.scrub.Replace(opts.Description)})
	return r, r.err
}

func newScrubber(opts RecordOptions) *strings.Replacer {
	pairs := map[string]string{}
	add := func(from, to string) {
		from = strings.TrimSpace(from)
		if len(from) >= 3 && from != to {
			pairs[from] = to
		}
	}
	if opts.WorkDir != "" {
		add(opts.WorkDir, PlaceholderWorkDir)
		if resolved, err := filepath.EvalSymlinks(opts.WorkDir); err == nil {
			add(resolved, PlaceholderWorkDir)
		}
	}
	if home, err := os.UserHomeDir(); err == nil {
		add(home, PlaceholderHome)
	}
	if u, err := user.Current(); err == nil {
		add(u.Username, PlaceholderUser)
	}
	if host, err := os.Hostname(); err == nil {
		add(host, PlaceholderHost)
		add(strings.TrimSuffix(host, ".local"), PlaceholderHost)
	}
	for from, to := range opts.Replace {
		add(from, to)
	}
	// Longest first, so the work directory wins over the home it lives in.
	keys := make([]string, 0, len(pairs))
	for k := range pairs {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return len(keys[i]) > len(keys[j]) })
	args := make([]string, 0, 2*len(keys))
	for _, k := range keys {
		args = append(args, k, pairs[k])
	}
	return strings.NewReplacer(args...)
}

// Err returns the first write error.
func (r *Recorder) Err() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.err
}

func (r *Recorder) write(rec Record) {
	if r.err != nil {
		return
	}
	line, err := json.Marshal(rec)
	if err != nil {
		r.err = err
		return
	}
	if _, err := r.w.Write(append(line, '\n')); err != nil {
		r.err = err
	}
}

// BeginTurn starts a new turn in the recording.
func (r *Recorder) BeginTurn(prompt string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.last = r.now()
	r.decision = ""
	r.accumulated = map[string]string{}
	r.write(Record{Replay: recordTurn, Prompt: r.scrub.Replace(prompt)})
}

// Event records one event of the current turn.
func (r *Recorder) Event(ev *core.Event) {
	if ev == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.now()
	rec := recordFromEvent(ev)
	rec.AfterMs = now.Sub(r.last).Milliseconds()
	r.last = now
	rec.When = r.decision
	r.scrubRecord(&rec)
	if rec.Type == core.EventOutput || rec.Type == core.EventThinking {
		key := string(rec.Type) + "\x00" + rec.ItemID
		previous := r.accumulated[key]
		if previous != "" && strings.HasPrefix(rec.Text, previous) && len(rec.Text) > len(previous) {
			rec.Delta, rec.Text = rec.Text[len(previous):], ""
			r.accumulated[key] = previous + rec.Delta
		} else {
			r.accumulated[key] = rec.Text
		}
	}
	r.write(rec)
}

// Decision records the answer to the turn's pending permission: the events
// after it are written with "when" set to it, so replaying with another
// answer skips them.
func (r *Recorder) Decision(decision string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.last = r.now()
	switch decision {
	case "accept", "acceptForSession", "answered", "":
		r.decision = "accept"
	case "decline", "cancel":
		r.decision = "decline"
	default:
		r.decision = decision
	}
}

func (r *Recorder) scrubRecord(rec *Record) {
	s := r.scrub.Replace
	for _, field := range []*string{
		&rec.Text, &rec.Error, &rec.ToolUse, &rec.ToolName, &rec.ToolInput, &rec.ToolInputRaw,
		&rec.ToolResult, &rec.ToolResultRaw, &rec.Status,
	} {
		*field = s(*field)
	}
	for k, v := range rec.Metadata {
		rec.Metadata[k] = s(v)
	}
	if u := rec.Usage; u != nil && !r.keepModels {
		for _, field := range []*string{&u.Model, &u.RequestedModel, &u.ResolvedModel} {
			if *field != "" {
				*field = PlaceholderModel
			}
		}
	}
	if in := rec.Interaction; in != nil {
		for _, field := range []*string{&in.Title, &in.Description, &in.Command, &in.Cwd, &in.Reason} {
			*field = s(*field)
		}
		for i := range in.Questions {
			in.Questions[i].Header = s(in.Questions[i].Header)
			in.Questions[i].Question = s(in.Questions[i].Question)
			for j := range in.Questions[i].Options {
				in.Questions[i].Options[j].Label = s(in.Questions[i].Options[j].Label)
				in.Questions[i].Options[j].Description = s(in.Questions[i].Options[j].Description)
			}
		}
	}
}

// Wrap returns a session that records every turn sent through it. It keeps
// the inner session's interactive and native-session capabilities.
func (r *Recorder) Wrap(inner core.AgentSession) core.AgentSession {
	base := &recordingSession{inner: inner, rec: r}
	if interactive, ok := inner.(core.InteractiveAgentSession); ok {
		return &recordingInteractiveSession{recordingSession: base, interactive: interactive}
	}
	return base
}

type recordingSession struct {
	inner core.AgentSession
	rec   *Recorder
}

func (s *recordingSession) ID() string { return s.inner.ID() }

func (s *recordingSession) NativeSessionID() string {
	if native, ok := s.inner.(core.NativeSessioned); ok {
		return native.NativeSessionID()
	}
	return ""
}

func (s *recordingSession) Send(ctx context.Context, text string) (<-chan *core.Event, error) {
	s.rec.BeginTurn(text)
	events, err := s.inner.Send(ctx, text)
	if err != nil {
		return nil, err
	}
	out := make(chan *core.Event, 16)
	go func() {
		defer close(out)
		for ev := range events {
			s.rec.Event(ev)
			out <- ev
		}
	}()
	return out, nil
}

func (s *recordingSession) RespondPermission(ctx context.Context, allow bool) error {
	decision := "decline"
	if allow {
		decision = "accept"
	}
	s.rec.Decision(decision)
	return s.inner.RespondPermission(ctx, allow)
}

func (s *recordingSession) Close(ctx context.Context) error { return s.inner.Close(ctx) }

type recordingInteractiveSession struct {
	*recordingSession
	interactive core.InteractiveAgentSession
}

func (s *recordingInteractiveSession) Steer(ctx context.Context, text string) error {
	return s.interactive.Steer(ctx, text)
}

func (s *recordingInteractiveSession) Interrupt(ctx context.Context) error {
	return s.interactive.Interrupt(ctx)
}

func (s *recordingInteractiveSession) ResolveInteraction(ctx context.Context, id string, response core.AgentInteractionResponse) error {
	decision := response.Decision
	if decision == "" && len(response.Answers) > 0 {
		decision = "answered"
	}
	s.rec.Decision(decision)
	return s.interactive.ResolveInteraction(ctx, id, response)
}

func (s *recordingInteractiveSession) ActiveTurnID() string { return s.interactive.ActiveTurnID() }
