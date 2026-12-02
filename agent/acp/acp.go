// Package acp drives any agent that speaks the Agent Client Protocol (ACP,
// https://agentclientprotocol.com), protocol version 1, launched as a local
// command over stdio. AgentMux is the ACP client: it starts the agent
// process, negotiates capabilities with initialize, opens (or loads or
// resumes) a session, sends each turn as session/prompt and maps the
// agent's session/update notifications to core.Event values.
//
// The adapter follows the specification strictly and has no per-agent
// branches. When an agent lacks part of the spec, behaviour degrades through
// what it advertises: no resume handle without session/resume or
// session/load, no system prompt without sessionCapabilities.systemPrompt.
// See docs/architecture/acp-agents.md.
package acp

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/wangning19940904/AgentMux/agent/internal/runner"
	"github.com/wangning19940904/AgentMux/core"
)

// Name is the runtime id an Agent instance uses to select this adapter.
const Name = "acp"

// Agent instances configure the command through their environment map, so
// no new instance field or migration is needed. These keys are read by the
// adapter and removed from the agent process's environment.
const (
	// EnvCommand names the agent executable: a name looked up in PATH or a
	// path. It is run directly, never through a shell.
	EnvCommand = "AGENTMUX_ACP_COMMAND"
	// EnvArgs holds the literal arguments as a JSON array of strings, for
	// example ["--acp"]. No shell expansion or word splitting is applied.
	EnvArgs = "AGENTMUX_ACP_ARGS"
)

// Config keys for programmatic callers (tests, framework smoke runs). They
// take precedence over the environment keys above.
const (
	cfgCommand           = "acp_command"
	cfgArgs              = "acp_args"
	cfgInitializeTimeout = "acp_initialize_timeout"
	cfgSetupTimeout      = "acp_setup_timeout"
	cfgPermissionTimeout = "acp_permission_timeout"
	cfgCancelGrace       = "acp_cancel_grace"
)

const (
	defaultInitializeTimeout = 30 * time.Second
	// session/new may connect MCP servers before it answers.
	defaultSetupTimeout = 2 * time.Minute
	// A permission request nobody answers is declined after this long, the
	// same expiry the channel interaction cards use.
	defaultPermissionTimeout = 10 * time.Minute
	// After session/cancel the agent must answer the prompt with the
	// cancelled stop reason; one that does not is stopped.
	defaultCancelGrace = 10 * time.Second
)

func init() {
	core.RegisterAgent(Name, func(cfg map[string]any) (core.Agent, error) {
		return New(cfg)
	})
}

type options struct {
	command           string
	args              []string
	env               map[string]string
	systemPrompt      string
	initializeTimeout time.Duration
	setupTimeout      time.Duration
	permissionTimeout time.Duration
	cancelGrace       time.Duration
}

// Agent launches one ACP agent process per AgentMux session.
type Agent struct {
	opts     options
	settings func() runner.Settings

	mu       sync.Mutex
	sessions map[*session]struct{}
}

// New builds an ACP Agent from its config map. A missing command is not an
// error here, because the Console creates agents with an empty config to
// read their capabilities; StartSession reports it.
func New(cfg map[string]any) (*Agent, error) {
	env := map[string]string{}
	if value, ok := cfg["env"].(map[string]string); ok {
		for key, v := range value {
			env[key] = v
		}
	}
	opts := options{
		command:           strings.TrimSpace(env[EnvCommand]),
		env:               env,
		initializeTimeout: durationOption(cfg[cfgInitializeTimeout], defaultInitializeTimeout),
		setupTimeout:      durationOption(cfg[cfgSetupTimeout], defaultSetupTimeout),
		permissionTimeout: durationOption(cfg[cfgPermissionTimeout], defaultPermissionTimeout),
		cancelGrace:       durationOption(cfg[cfgCancelGrace], defaultCancelGrace),
	}
	if raw := strings.TrimSpace(env[EnvArgs]); raw != "" {
		if err := json.Unmarshal([]byte(raw), &opts.args); err != nil {
			return nil, fmt.Errorf("acp: %s must be a JSON array of strings: %w", EnvArgs, err)
		}
	}
	delete(env, EnvCommand)
	delete(env, EnvArgs)
	if value, ok := cfg[cfgCommand].(string); ok && strings.TrimSpace(value) != "" {
		opts.command = strings.TrimSpace(value)
	}
	if args, ok := stringList(cfg[cfgArgs]); ok {
		opts.args = args
	}
	if value, ok := cfg["system_prompt"].(string); ok {
		opts.systemPrompt = strings.TrimSpace(value)
	}

	selection := core.RuntimeSettingsSelectionFromConfig(cfg)
	defaults := core.RuntimeSettings{ApprovalMode: selection.DefaultRuntimeSettings().ApprovalMode}
	if !supportedMode(defaults.ApprovalMode) {
		defaults.ApprovalMode = core.ApprovalModeManual
	}
	capabilities := core.RuntimeSettingsCapabilities{ApprovalModes: core.RuntimeOptions(ApprovalModes)}
	return &Agent{
		opts:     opts,
		settings: func() runner.Settings { return runner.NewSettings(defaults, capabilities) },
		sessions: map[*session]struct{}{},
	}, nil
}

func supportedMode(mode string) bool {
	for _, candidate := range ApprovalModes {
		if candidate == mode {
			return true
		}
	}
	return false
}

// Name returns the registered runtime id.
func (a *Agent) Name() string { return Name }

// StartSession launches the agent and opens a new ACP session in workDir.
func (a *Agent) StartSession(ctx context.Context, workDir string) (core.AgentSession, error) {
	return a.StartSessionResume(ctx, workDir, "")
}

// StartSessionResume launches the agent and continues the ACP session
// resumeID: with session/resume when the agent advertises
// sessionCapabilities.resume, otherwise with session/load when it advertises
// loadSession. An agent that advertises neither gets a new session, which is
// what the Engine does for runtimes without resume; such sessions also
// report no NativeSessionID, so the Engine never asks to resume them.
func (a *Agent) StartSessionResume(ctx context.Context, workDir, resumeID string) (core.AgentSession, error) {
	if a.opts.command == "" {
		return nil, fmt.Errorf("acp: no agent command configured; set %s (and optionally %s) in the agent's environment", EnvCommand, EnvArgs)
	}
	s, err := newSession(a.opts, a.settings(), workDir)
	if err != nil {
		return nil, err
	}
	if err := s.start(ctx, strings.TrimSpace(resumeID)); err != nil {
		return nil, err
	}
	a.mu.Lock()
	a.sessions[s] = struct{}{}
	a.mu.Unlock()
	s.onClose = func() {
		a.mu.Lock()
		delete(a.sessions, s)
		a.mu.Unlock()
	}
	return s, nil
}

// ListSessions is not backed by session/list; the Engine tracks sessions.
func (a *Agent) ListSessions(context.Context) ([]string, error) { return nil, nil }

// Stop closes every session this Agent started that is still open.
func (a *Agent) Stop(ctx context.Context) error {
	a.mu.Lock()
	sessions := make([]*session, 0, len(a.sessions))
	for s := range a.sessions {
		sessions = append(sessions, s)
	}
	a.mu.Unlock()
	for _, s := range sessions {
		_ = s.Close(ctx)
	}
	return nil
}

func durationOption(raw any, fallback time.Duration) time.Duration {
	switch value := raw.(type) {
	case time.Duration:
		if value > 0 {
			return value
		}
	case string:
		if parsed, err := time.ParseDuration(strings.TrimSpace(value)); err == nil && parsed > 0 {
			return parsed
		}
	case int:
		if value > 0 {
			return time.Duration(value) * time.Second
		}
	case float64:
		if value > 0 {
			return time.Duration(value * float64(time.Second))
		}
	}
	return fallback
}

func stringList(raw any) ([]string, bool) {
	switch values := raw.(type) {
	case []string:
		return append([]string(nil), values...), true
	case []any:
		out := make([]string, 0, len(values))
		for _, value := range values {
			text, ok := value.(string)
			if !ok {
				return nil, false
			}
			out = append(out, text)
		}
		return out, true
	}
	return nil, false
}
