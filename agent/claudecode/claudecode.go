// Package claudecode implements the Claude Code agent adapter. It spawns the
// `claude` CLI as a subprocess and drives it in stream-json mode, mapping its
// output to core.Event.
package claudecode

import (
	"context"
	"os/exec"
	"time"

	"github.com/wangning19940904/AgentMux/core"
)

func init() {
	core.RegisterAgent("claudecode", func(cfg map[string]any) (core.Agent, error) {
		a := &Agent{}
		if v, ok := cfg["system_prompt"].(string); ok {
			a.systemPrompt = v
		}
		if settings := core.RuntimeSettingsSelectionFromConfig(cfg); settings != nil {
			defaults := settings.DefaultRuntimeSettings()
			capabilities := settings.RuntimeSettingsCapabilities()
			a.defaultModel = defaults.Model
			a.defaultReasoningEffort = defaults.ReasoningEffort
			a.defaultApprovalMode = defaults.ApprovalMode
			for _, option := range capabilities.Models {
				a.supportedModels = append(a.supportedModels, option.Value)
			}
			for _, option := range capabilities.ReasoningEfforts {
				a.supportedReasoningEfforts = append(a.supportedReasoningEfforts, option.Value)
			}
			for _, option := range capabilities.ApprovalModes {
				a.supportedApprovalModes = append(a.supportedApprovalModes, option.Value)
			}
		}
		if len(a.supportedReasoningEfforts) == 0 {
			a.supportedReasoningEfforts = []string{"low", "medium", "high", "max"}
		}
		if a.defaultApprovalMode == "" {
			a.defaultApprovalMode = core.ApprovalModeManual
		}
		if len(a.supportedApprovalModes) == 0 {
			a.supportedApprovalModes = core.ApprovalModeValuesForRuntime("claudecode")
		}
		if env, ok := cfg["env"].(map[string]string); ok {
			a.env = env
		}
		a.healthCheck, _ = cfg[core.AgentConfigHealthCheck].(bool)
		a.permissionRelay = permissionRelayRequested(cfg, a.env)
		return a, nil
	})
}

// Agent is the Claude Code adapter.
type Agent struct {
	systemPrompt              string
	defaultModel              string
	defaultReasoningEffort    string
	defaultApprovalMode       string
	supportedModels           []string
	supportedReasoningEfforts []string
	supportedApprovalModes    []string
	env                       map[string]string
	// healthCheck runs a throwaway turn: no tools, one turn, no transcript.
	healthCheck bool
	// permissionRelay asks AgentMux before tool calls Claude would prompt
	// for, when the installed claude supports it (relay_version.go).
	permissionRelay bool
}

// Name returns the registered name.
func (a *Agent) Name() string { return "claudecode" }

// StartSession spawns a new Claude Code session in workDir.
func (a *Agent) StartSession(ctx context.Context, workDir string) (core.AgentSession, error) {
	return a.StartSessionResume(ctx, workDir, "")
}

// StartSessionResume spawns a session that resumes the given claude-native
// session id, restoring prior context. Empty resumeID behaves like
// StartSession. Implements core.ResumableAgent.
func (a *Agent) StartSessionResume(ctx context.Context, workDir, resumeID string) (core.AgentSession, error) {
	s, err := newSessionResume(a.withModelCatalog(ctx, workDir), workDir, resumeID)
	if err != nil {
		return nil, err
	}
	if a.healthCheck {
		return s, nil
	}
	// A new enough claude always takes the prompt on stdin so the turn can
	// be steered; the permission relay rides on the same transport only when
	// the agent asks for it.
	support := a.cliSupport(ctx)
	relay := a.permissionRelay && support.relay()
	switch {
	case support.steer():
		return &steerSession{newRelaySession(s, relay)}, nil
	case relay:
		return newRelaySession(s, true), nil
	}
	return s, nil
}

// sessionCatalogTimeout bounds how long starting a session waits for the
// model list. A miss only means the in-chat model menu is empty this time.
const sessionCatalogTimeout = 8 * time.Second

// withModelCatalog fills the in-chat model menu from Claude Code's own model
// list when the agent configuration supplies none. The list is cached, so
// only the first session in a while pays for reading it.
func (a *Agent) withModelCatalog(ctx context.Context, workDir string) *Agent {
	if len(a.supportedModels) > 0 || a.healthCheck {
		return a
	}
	ctx, cancel := context.WithTimeout(ctx, sessionCatalogTimeout)
	defer cancel()
	catalog, err := a.discoverCatalog(ctx, workDir)
	if err != nil || len(catalog.models) == 0 {
		return a
	}
	copied := *a
	copied.supportedModels = make([]string, 0, len(catalog.models))
	for _, model := range catalog.models {
		copied.supportedModels = append(copied.supportedModels, model.Value)
	}
	return &copied
}

// ListSessions is not yet backed by persistent state; returns empty.
func (a *Agent) ListSessions(ctx context.Context) ([]string, error) {
	return nil, nil
}

// Stop is a no-op at the agent level (sessions own their processes).
func (a *Agent) Stop(ctx context.Context) error { return nil }

// claudeBinary resolves the claude CLI path.
func claudeBinary() string {
	if p, err := exec.LookPath("claude"); err == nil {
		return p
	}
	return "claude"
}
