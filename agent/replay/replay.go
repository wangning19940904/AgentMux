// Package replay is a development and test agent: it plays recorded turn
// transcripts (NDJSON fixtures) back through the real engine, so the Console
// and the channel engine can be exercised end to end without a model.
//
// The agent registers as "replay" only when the process environment sets
// AGENTMUX_DEV_REPLAY to a true value (1, true, yes, on). Without it nothing
// is registered and no Console list, framework picker or API can select it.
// Tests and tools that want it regardless call Register or New.
//
// docs/architecture/replay-agent.md describes the fixture format, how to pick
// a fixture and how to record a new one.
package replay

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"

	"github.com/wangning19940904/AgentMux/core"
	"github.com/wangning19940904/AgentMux/sessions"
)

// Name is the registered agent name.
const Name = "replay"

// Environment and agent configuration keys.
const (
	// EnvEnable turns registration on for this process.
	EnvEnable = "AGENTMUX_DEV_REPLAY"
	// EnvFixture names the scenario a new session plays first. It is read
	// from the Agent's env, then the process env. Default: plain_answer.
	EnvFixture = "AGENTMUX_REPLAY_FIXTURE"
	// EnvSpeed scales recorded delays: 1 plays in real time, 4 four times
	// faster, 0 without any delay. Default: 1.
	EnvSpeed = "AGENTMUX_REPLAY_SPEED"
	// EnvFixtureDir is a directory of extra *.ndjson fixtures, which replace
	// built-in ones with the same scenario.
	EnvFixtureDir = "AGENTMUX_REPLAY_FIXTURES"
)

// DefaultFixture is the scenario a session plays when none is configured.
const DefaultFixture = "plain_answer"

func init() {
	if Enabled() {
		Register()
	}
}

// Enabled reports whether the process environment enables the replay agent.
func Enabled() bool {
	return truthy(os.Getenv(EnvEnable))
}

func truthy(value string) bool {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

var registerOnce sync.Once

// Register adds the replay agent to core's registry. It is idempotent.
func Register() {
	registerOnce.Do(func() {
		core.RegisterAgent(Name, func(cfg map[string]any) (core.Agent, error) {
			opts, err := optionsFromConfig(cfg)
			if err != nil {
				return nil, err
			}
			return New(opts)
		})
	})
}

// Options configures a replay Agent.
type Options struct {
	// Library supplies fixtures. Nil means the built-in fixtures plus
	// FixtureDir.
	Library *Library
	// FixtureDir adds fixtures from a directory to the built-in ones. Ignored
	// when Library is set.
	FixtureDir string
	// Fixture is the scenario new sessions start with.
	Fixture string
	// Speed scales recorded delays; 0 plays without delays.
	Speed float64
	// TranscriptDir receives a transcript file per session, which the
	// Console's Sessions page reads. Empty writes none. Agents made through
	// the registry use sessions.ReplayRoot().
	TranscriptDir string
}

func optionsFromConfig(cfg map[string]any) (Options, error) {
	env, _ := cfg["env"].(map[string]string)
	lookup := func(key string) string {
		if value := strings.TrimSpace(env[key]); value != "" {
			return value
		}
		return strings.TrimSpace(os.Getenv(key))
	}
	opts := Options{Fixture: lookup(EnvFixture), FixtureDir: lookup(EnvFixtureDir), Speed: 1, TranscriptDir: sessions.ReplayRoot()}
	if value, ok := cfg["replay_fixture"].(string); ok && strings.TrimSpace(value) != "" {
		opts.Fixture = strings.TrimSpace(value)
	}
	if raw := lookup(EnvSpeed); raw != "" {
		speed, err := strconv.ParseFloat(raw, 64)
		if err != nil || speed < 0 {
			return Options{}, fmt.Errorf("replay: %s=%q is not a non-negative number", EnvSpeed, raw)
		}
		opts.Speed = speed
	}
	return opts, nil
}

var (
	builtinOnce sync.Once
	builtinLib  *Library
	builtinErr  error
)

func builtin() (*Library, error) {
	builtinOnce.Do(func() { builtinLib, builtinErr = BuiltinLibrary() })
	if builtinErr != nil {
		return nil, builtinErr
	}
	// Callers may add fixtures; hand out a copy.
	lib := &Library{fixtures: make(map[string]*Fixture, len(builtinLib.fixtures))}
	for name, f := range builtinLib.fixtures {
		lib.fixtures[name] = f
	}
	return lib, nil
}

// New builds a replay Agent.
func New(opts Options) (*Agent, error) {
	lib := opts.Library
	if lib == nil {
		var err error
		if lib, err = builtin(); err != nil {
			return nil, err
		}
		if opts.FixtureDir != "" {
			if err := lib.LoadDir(opts.FixtureDir); err != nil {
				return nil, err
			}
		}
	}
	if opts.Fixture == "" {
		opts.Fixture = DefaultFixture
	}
	if _, ok := lib.Get(opts.Fixture); !ok {
		return nil, fmt.Errorf("replay: unknown fixture %q (have %s)", opts.Fixture, strings.Join(lib.Names(), ", "))
	}
	if opts.Speed < 0 {
		return nil, fmt.Errorf("replay: speed must not be negative")
	}
	return &Agent{lib: lib, fixture: opts.Fixture, speed: opts.Speed, transcriptDir: opts.TranscriptDir, progress: map[string]*progress{}}, nil
}

// Agent plays fixtures. It implements core.Agent and core.ResumableAgent.
type Agent struct {
	lib           *Library
	fixture       string
	speed         float64
	transcriptDir string

	mu sync.Mutex
	// progress is each session's place in its fixture, kept after Close so a
	// resumed session continues where it stopped (in this process only).
	progress map[string]*progress
}

type progress struct {
	fixture string
	cursor  int
}

// Name returns "replay".
func (a *Agent) Name() string { return Name }

// StartSession starts a session at the first turn of the configured fixture.
func (a *Agent) StartSession(ctx context.Context, workDir string) (core.AgentSession, error) {
	return a.StartSessionResume(ctx, workDir, "")
}

// StartSessionResume continues a session this Agent started earlier, from
// the turn after the last one it played. An unknown id starts afresh under
// that id.
func (a *Agent) StartSessionResume(_ context.Context, workDir, resumeID string) (core.AgentSession, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	id := strings.TrimSpace(resumeID)
	if id == "" {
		id = "replay-" + randomID()
	}
	p := a.progress[id]
	if p == nil {
		p = &progress{fixture: a.fixture}
		a.progress[id] = p
	}
	return &session{agent: a, id: id, workDir: workDir, progress: p, log: newTranscript(a.transcriptDir, id, workDir)}, nil
}

// ListSessions returns the ids of sessions started by this Agent.
func (a *Agent) ListSessions(context.Context) ([]string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	ids := make([]string, 0, len(a.progress))
	for id := range a.progress {
		ids = append(ids, id)
	}
	return ids, nil
}

// Stop is a no-op: the replay agent holds no process.
func (a *Agent) Stop(context.Context) error { return nil }

var (
	_ core.Agent                   = (*Agent)(nil)
	_ core.ResumableAgent          = (*Agent)(nil)
	_ core.InteractiveAgentSession = (*session)(nil)
	_ core.NativeSessioned         = (*session)(nil)
)
