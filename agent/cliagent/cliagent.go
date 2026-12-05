// Package cliagent provides a reusable subprocess-based agent adapter for
// coding CLIs that support a non-interactive "print one turn as JSON/stream"
// mode (Cursor, Gemini, Qoder, OpenCode, TRAE, iFlow, Kimi). Each concrete
// agent registers itself by supplying a Spec describing its binary, args and
// output parsing.
package cliagent

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/wangning19940904/AgentMux/agent/internal/runner"
	"github.com/wangning19940904/AgentMux/core"
)

// LineMapper maps one line of a CLI's streamed output to a core.Event (or nil
// to skip).
type LineMapper func(line []byte) *core.Event

// EventMapper converts one structured CLI output line into zero or more
// events. Native streaming formats sometimes carry both tool lifecycle state
// and user-visible output in the same frame, which cannot be represented by a
// LineMapper's single return value.
type EventMapper func(line []byte) []*core.Event

// ModelCatalog is the account-scoped model directory returned by a CLI.
// DefaultModel is optional; Models should contain the exact values accepted by
// the CLI's per-turn model flag. ModelCapabilities may narrow effort and speed
// controls for one model when the live catalog exposes parameterized variants.
type ModelCatalog struct {
	Models                 []string
	DefaultModel           string
	DefaultReasoningEffort string
	DefaultServiceTier     string
	ModelCapabilities      map[string]ModelRuntimeCapabilities
}

// ModelRuntimeCapabilities contains only the controls a concrete model can
// narrow. Model selection and approval remain properties of the adapter.
type ModelRuntimeCapabilities struct {
	ReasoningEfforts []core.RuntimeOption
	ServiceTiers     []core.RuntimeOption
	Variants         []ModelVariant
}

// ModelVariant keeps the exact CLI model ID behind one collapsed picker
// option. Some CLIs advertise effort/speed as expanded slugs and reject the
// equivalent bracket-parameter syntax, so delivery must resolve back to this
// authoritative ID.
type ModelVariant struct {
	ID              string
	ReasoningEffort string
	ServiceTier     string
}

// ModelCatalogParser converts a CLI model-list response into a catalog.
type ModelCatalogParser func(output []byte) (ModelCatalog, error)

// Spec describes how to drive a coding CLI for a single turn.
type Spec struct {
	Name   string
	Binary string
	// EnsureAuth runs before model discovery and every turn, including resumes.
	// It must not start a model turn or an interactive login flow.
	EnsureAuth func(context.Context, map[string]string) error
	// Args returns the argv (excluding the binary) for a turn carrying prompt.
	Args func(prompt, systemPrompt, model, approvalMode string) []string
	// ResumeArgs builds a follow-up turn against a native session discovered
	// from an earlier output frame. When nil, every Send uses Args.
	ResumeArgs func(sessionID, prompt, systemPrompt, model, approvalMode string) []string
	// SessionIDFromLine extracts a durable native session id from one output
	// frame. It is called before EventMapper while the frame is still valid.
	SessionIDFromLine func(line []byte) string
	// Mapper turns a streamed output line into an event.
	Mapper LineMapper
	// EventMapper is the multi-event counterpart to Mapper. When both are set,
	// EventMapper takes precedence.
	EventMapper EventMapper
	// NewEventMapper creates a per-turn EventMapper, for streams whose frames
	// only make sense together (text deltas that build one reply). It takes
	// precedence over EventMapper and Mapper.
	NewEventMapper func() EventMapper
	// SettingsArgs returns flags for runtime settings that Args has no slot
	// for, such as a separate reasoning-effort flag. They are appended after
	// Args or ResumeArgs, so only CLIs that parse flags in any order may use it.
	SettingsArgs func(core.RuntimeSettings) []string
	// NewStderrMapper creates a per-turn mapper for the CLI process's stderr.
	// It is intentionally a factory so adapters can accumulate multiline
	// diagnostics (for example a device-auth URL followed by a verification
	// code) without sharing state across concurrent sessions.
	NewStderrMapper func() LineMapper
	// FinalFromLast, when set, treats the last non-empty output as the final
	// answer if the CLI does not emit an explicit result event.
	FinalFromLast bool
	// SupportsModel reports whether this CLI accepts a per-turn model flag.
	SupportsModel bool
	// ApprovalModes enumerates only policies this exact transport can enforce.
	ApprovalModes []string
	// DefaultApprovalMode is the safe adapter default when Agent configuration
	// does not provide one.
	DefaultApprovalMode string
	// ApprovalEnv optionally maps a policy to per-process environment overrides.
	ApprovalEnv func(mode string) map[string]string
	// ModelCatalogArgs and ParseModelCatalog enable live account model discovery.
	// Discovery runs with the same binary, work directory and environment as a
	// normal turn. The last successful result is cached on the Agent instance.
	ModelCatalogArgs  []string
	ParseModelCatalog ModelCatalogParser
	// ModelForSettings converts the transport-neutral runtime settings into the
	// exact value passed to the CLI's model flag.
	ModelForSettings func(core.RuntimeSettings) string
	// EmbeddedModelSettings reports settings already fixed by a concrete model
	// slug. For example Cursor exposes variants such as
	// `gpt-5.6-sol-high-fast`; showing separate effort/speed controls for those
	// variants is misleading because the selected slug already owns them.
	EmbeddedModelSettings func(model string) core.RuntimeSettings
	// ReasoningEfforts and ServiceTiers enumerate settings that this CLI can
	// encode into its native model/request syntax when Provider metadata does
	// not supply a more specific catalog.
	ReasoningEfforts []string
	ServiceTiers     []string
}

// Agent is a generic CLI agent built from a Spec.
type Agent struct {
	spec                      Spec
	systemPrompt              string
	defaultModel              string
	supportedModels           []string
	defaultReasoningEffort    string
	supportedReasoningEfforts []string
	defaultServiceTier        string
	supportedServiceTiers     []string
	defaultApprovalMode       string
	supportedApprovalModes    []string
	env                       map[string]string

	catalogMu        sync.Mutex
	catalog          ModelCatalog
	catalogErr       error
	catalogRefreshAt time.Time
}

const (
	modelCatalogSuccessTTL = 10 * time.Minute
	modelCatalogFailureTTL = time.Minute
	modelCatalogTimeout    = 15 * time.Second
)

// New builds an Agent from a Spec and config map.
func New(spec Spec, cfg map[string]any) *Agent {
	a := &Agent{spec: spec}
	if v, ok := cfg["system_prompt"].(string); ok {
		a.systemPrompt = v
	}
	configured := core.RuntimeSettingsSelectionFromConfig(cfg)
	defaults := configured.DefaultRuntimeSettings()
	capabilities := configured.RuntimeSettingsCapabilities()
	if spec.SupportsModel {
		a.defaultModel = defaults.Model
		a.supportedModels = runtimeOptionValues(capabilities.Models)
	}
	a.defaultReasoningEffort = defaults.ReasoningEffort
	a.supportedReasoningEfforts = runtimeOptionValues(capabilities.ReasoningEfforts)
	if len(a.supportedReasoningEfforts) == 0 {
		a.supportedReasoningEfforts = append([]string(nil), spec.ReasoningEfforts...)
	}
	a.defaultServiceTier = defaults.ServiceTier
	a.supportedServiceTiers = runtimeOptionValues(capabilities.ServiceTiers)
	if len(a.supportedServiceTiers) == 0 {
		a.supportedServiceTiers = append([]string(nil), spec.ServiceTiers...)
	}
	a.defaultApprovalMode = spec.DefaultApprovalMode
	if defaults.ApprovalMode != "" {
		a.defaultApprovalMode = defaults.ApprovalMode
	}
	a.supportedApprovalModes = mergeValues(runtimeOptionValues(capabilities.ApprovalModes), spec.ApprovalModes)
	if env, ok := cfg["env"].(map[string]string); ok {
		a.env = env
	}
	return a
}

// Name returns the agent name.
func (a *Agent) Name() string { return a.spec.Name }

// StartSession creates a new turn-based session.
func (a *Agent) StartSession(ctx context.Context, workDir string) (core.AgentSession, error) {
	if a.spec.EnsureAuth != nil {
		if err := a.spec.EnsureAuth(ctx, a.env); err != nil {
			return nil, err
		}
	}
	if workDir == "" {
		workDir, _ = os.Getwd()
	}
	catalog, err := a.discoverModelCatalog(ctx, workDir)
	if err != nil {
		return nil, err
	}
	defaultModel := a.defaultModel
	if defaultModel == "" {
		defaultModel = catalog.DefaultModel
	}
	defaultReasoningEffort := a.defaultReasoningEffort
	if defaultReasoningEffort == "" {
		defaultReasoningEffort = catalog.DefaultReasoningEffort
	}
	defaultServiceTier := a.defaultServiceTier
	if defaultServiceTier == "" {
		defaultServiceTier = catalog.DefaultServiceTier
	}
	models := mergeValues([]string{defaultModel}, a.supportedModels, catalog.Models)
	reasoningEfforts := append([]string(nil), a.supportedReasoningEfforts...)
	serviceTiers := append([]string(nil), a.supportedServiceTiers...)
	for _, model := range catalog.Models {
		capabilities, ok := catalog.ModelCapabilities[model]
		if !ok {
			continue
		}
		reasoningEfforts = mergeValues(reasoningEfforts, runtimeOptionValues(capabilities.ReasoningEfforts))
		serviceTiers = mergeValues(serviceTiers, runtimeOptionValues(capabilities.ServiceTiers))
	}
	settings := runner.NewSettings(core.RuntimeSettings{
		Model: defaultModel, ReasoningEffort: defaultReasoningEffort,
		ServiceTier: defaultServiceTier, ApprovalMode: a.defaultApprovalMode,
	}, core.RuntimeSettingsCapabilities{
		Models:           core.RuntimeOptions(models),
		ReasoningEfforts: core.RuntimeOptions(reasoningEfforts),
		ServiceTiers:     core.RuntimeOptions(serviceTiers),
		ApprovalModes:    core.RuntimeOptions(a.supportedApprovalModes),
	})
	return &session{
		Settings: settings, agent: a, workDir: workDir, id: a.spec.Name + "-" + runner.RandID(),
		modelCapabilities: copyModelCapabilities(catalog.ModelCapabilities),
	}, nil
}

// RuntimeSettingsCatalog exposes the signed-in CLI account's live model
// catalogue without starting a conversation process. Generic CLI sessions are
// in-memory until Send, so reusing StartSession keeps catalogue normalization
// identical to the actual execution path.
func (a *Agent) RuntimeSettingsCatalog(ctx context.Context, workDir string) (core.RuntimeSettings, core.RuntimeSettingsCapabilities, error) {
	agentSession, err := a.StartSession(ctx, workDir)
	if err != nil {
		return core.RuntimeSettings{}, core.RuntimeSettingsCapabilities{}, err
	}
	defer func() { _ = agentSession.Close(ctx) }()
	cliSession, ok := agentSession.(*session)
	if !ok || cliSession.Settings.RuntimeSettingsSelection == nil {
		return core.RuntimeSettings{}, core.RuntimeSettingsCapabilities{}, nil
	}
	capabilities := cliSession.Settings.RuntimeSettingsCapabilities()
	capabilities.ModelCapabilities = make(map[string]core.RuntimeModelCapabilities, len(cliSession.modelCapabilities))
	for model, available := range cliSession.modelCapabilities {
		modelCapabilities := core.RuntimeModelCapabilities{
			ReasoningEfforts: append([]core.RuntimeOption(nil), available.ReasoningEfforts...),
			ServiceTiers:     append([]core.RuntimeOption(nil), available.ServiceTiers...),
		}
		for _, variant := range available.Variants {
			modelCapabilities.Variants = append(modelCapabilities.Variants, core.RuntimeSettings{
				ReasoningEffort: variant.ReasoningEffort, ServiceTier: variant.ServiceTier,
			})
		}
		capabilities.ModelCapabilities[model] = modelCapabilities
	}
	return cliSession.Settings.DefaultRuntimeSettings(), capabilities, nil
}

func (a *Agent) discoverModelCatalog(ctx context.Context, workDir string) (ModelCatalog, error) {
	if a == nil || len(a.spec.ModelCatalogArgs) == 0 || a.spec.ParseModelCatalog == nil {
		return ModelCatalog{}, nil
	}

	a.catalogMu.Lock()
	defer a.catalogMu.Unlock()
	if time.Now().Before(a.catalogRefreshAt) {
		return copyModelCatalog(a.catalog), a.catalogErr
	}

	refreshAt := time.Now().Add(modelCatalogFailureTTL)
	discoveryCtx, cancel := context.WithTimeout(ctx, modelCatalogTimeout)
	defer cancel()
	bin := a.spec.Binary
	if path, err := exec.LookPath(bin); err == nil {
		bin = path
	}
	cmd := exec.CommandContext(discoveryCtx, bin, append([]string(nil), a.spec.ModelCatalogArgs...)...)
	cmd.Dir = workDir
	cmd.Env = runner.OverrideEnv(runner.BuildEnv(a.env), map[string]string{"NO_COLOR": "1", "TERM": "dumb"})
	output, err := cmd.CombinedOutput()
	if err == nil {
		var catalog ModelCatalog
		catalog, err = a.spec.ParseModelCatalog(output)
		if err == nil {
			a.catalog = normalizeModelCatalog(catalog)
			refreshAt = time.Now().Add(modelCatalogSuccessTTL)
		}
	}
	a.catalogRefreshAt = refreshAt
	a.catalogErr = nil
	if err != nil {
		a.catalogErr = fmt.Errorf("discover %s models: %w", a.Name(), err)
	}
	return copyModelCatalog(a.catalog), a.catalogErr
}

func normalizeModelCatalog(catalog ModelCatalog) ModelCatalog {
	catalog.DefaultModel = strings.TrimSpace(catalog.DefaultModel)
	catalog.DefaultReasoningEffort = strings.TrimSpace(catalog.DefaultReasoningEffort)
	catalog.DefaultServiceTier = strings.TrimSpace(catalog.DefaultServiceTier)
	catalog.Models = mergeValues([]string{catalog.DefaultModel}, catalog.Models)
	catalog.ModelCapabilities = copyModelCapabilities(catalog.ModelCapabilities)
	return catalog
}

func copyModelCatalog(catalog ModelCatalog) ModelCatalog {
	return ModelCatalog{
		Models:                 append([]string(nil), catalog.Models...),
		DefaultModel:           catalog.DefaultModel,
		DefaultReasoningEffort: catalog.DefaultReasoningEffort,
		DefaultServiceTier:     catalog.DefaultServiceTier,
		ModelCapabilities:      copyModelCapabilities(catalog.ModelCapabilities),
	}
}

func copyModelCapabilities(source map[string]ModelRuntimeCapabilities) map[string]ModelRuntimeCapabilities {
	if source == nil {
		return nil
	}
	out := make(map[string]ModelRuntimeCapabilities, len(source))
	for model, capabilities := range source {
		model = strings.TrimSpace(model)
		if model == "" {
			continue
		}
		out[model] = ModelRuntimeCapabilities{
			ReasoningEfforts: append([]core.RuntimeOption(nil), capabilities.ReasoningEfforts...),
			ServiceTiers:     append([]core.RuntimeOption(nil), capabilities.ServiceTiers...),
			Variants:         append([]ModelVariant(nil), capabilities.Variants...),
		}
	}
	return out
}

func runtimeOptionValues(options []core.RuntimeOption) []string {
	values := make([]string, 0, len(options))
	for _, option := range options {
		values = append(values, option.Value)
	}
	return values
}

func mergeValues(groups ...[]string) []string {
	seen := map[string]bool{}
	var values []string
	for _, group := range groups {
		for _, value := range group {
			value = strings.TrimSpace(value)
			if value == "" || seen[value] {
				continue
			}
			seen[value] = true
			values = append(values, value)
		}
	}
	return values
}

// ListSessions returns no persistent sessions for CLI agents.
func (a *Agent) ListSessions(ctx context.Context) ([]string, error) { return nil, nil }

// Stop is a no-op.
func (a *Agent) Stop(ctx context.Context) error { return nil }

// StartSessionResume restores the native handle for adapters with resume args.
func (a *Agent) StartSessionResume(ctx context.Context, dir, id string) (core.AgentSession, error) {
	sess, err := a.StartSession(ctx, dir)
	if err != nil {
		return nil, err
	}
	if a.spec.ResumeArgs != nil {
		sess.(*session).rememberNativeSessionID(id)
	}
	return sess, nil
}
