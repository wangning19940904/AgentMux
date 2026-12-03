package claudecode

import (
	"context"
	"fmt"
	"log/slog"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/wangning19940904/AgentMux/agent/internal/runner"
	"github.com/wangning19940904/AgentMux/internal/procutil"
)

// AgentConfigPermissionRelay is the agent config key (bool) that turns on the
// permission relay: Claude Code asks AgentMux, and so a person, before a tool
// call its permission mode does not already allow. permissionRelayEnv is the
// same switch read from the agent's environment, which the Console can
// already edit per agent. Both default to off, which keeps today's behaviour:
// in headless runs such a call is denied.
const (
	AgentConfigPermissionRelay = "permission_relay"
	permissionRelayEnv         = "AGENTMUX_CLAUDE_PERMISSION_RELAY"
)

// minRelayVersion is the oldest Claude Code verified to speak the stdio
// permission protocol the relay uses (docs/architecture/claude-permission-relay.md).
// Older or unrecognised versions keep the one-shot --print transport.
var minRelayVersion = claudeVersion{2, 1, 330}

const versionProbeTimeout = 5 * time.Second

type claudeVersion [3]int

func (v claudeVersion) String() string { return fmt.Sprintf("%d.%d.%d", v[0], v[1], v[2]) }

func (v claudeVersion) less(o claudeVersion) bool {
	for i := range v {
		if v[i] != o[i] {
			return v[i] < o[i]
		}
	}
	return false
}

var claudeVersionPattern = regexp.MustCompile(`(\d+)\.(\d+)\.(\d+)`)

// parseClaudeVersion reads `claude --version` output such as
// "2.1.330 (Claude Code)".
func parseClaudeVersion(out string) (claudeVersion, bool) {
	m := claudeVersionPattern.FindStringSubmatch(out)
	if m == nil {
		return claudeVersion{}, false
	}
	var v claudeVersion
	for i := range v {
		n, err := strconv.Atoi(m[i+1])
		if err != nil {
			return claudeVersion{}, false
		}
		v[i] = n
	}
	return v, true
}

type relaySupport struct {
	steering bool
	ok       bool
	reason   string
}

var (
	relaySupportMu    sync.Mutex
	relaySupportCache = map[string]relaySupport{}
)

// relaySupported reports whether the claude on PATH is new enough for the
// permission relay. The answer is cached per binary path; a failed probe is
// cached too, so an unusable CLI costs one probe per process.
func (a *Agent) relaySupported(ctx context.Context) relaySupport {
	binary := claudeBinary()
	relaySupportMu.Lock()
	defer relaySupportMu.Unlock()
	if cached, ok := relaySupportCache[binary]; ok {
		return cached
	}
	support := probeRelaySupport(ctx, binary, a.env)
	relaySupportCache[binary] = support
	if !support.ok {
		slog.Default().Warn("claude permission relay unavailable; tool calls that need approval stay denied",
			"binary", binary, "reason", support.reason)
	}
	return support
}

func probeRelaySupport(ctx context.Context, binary string, env map[string]string) relaySupport {
	ctx, cancel := context.WithTimeout(ctx, versionProbeTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, binary, "--version")
	procutil.Prepare(cmd)
	cmd.Env = runner.BuildEnv(env, "CLAUDECODE")
	out, err := cmd.Output()
	if err != nil {
		return relaySupport{reason: "claude --version failed: " + err.Error()}
	}
	version, ok := parseClaudeVersion(string(out))
	if !ok {
		return relaySupport{reason: "unrecognised claude --version output: " + strings.TrimSpace(string(out))}
	}
	if version.less(minRelayVersion) {
		return relaySupport{reason: "claude " + version.String() + " is older than " + minRelayVersion.String()}
	}
	return relaySupport{ok: true, steering: !version.less(claudeVersion{2, 1, 334})}
}

// permissionRelayRequested reads the per-agent switch from config or env.
func permissionRelayRequested(cfg map[string]any, env map[string]string) bool {
	if v, ok := cfg[AgentConfigPermissionRelay].(bool); ok {
		return v
	}
	switch strings.ToLower(strings.TrimSpace(env[permissionRelayEnv])) {
	case "1", "true", "on", "yes":
		return true
	}
	return false
}
