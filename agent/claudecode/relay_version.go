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

// minSteerVersion is the oldest Claude Code verified to take a user message
// written to stdin mid-turn into the running turn and to report it by uuid
// (command_lifecycle, user_message_uuids). From this version every session
// uses the stdin transport and can be steered; older ones keep today's
// transports.
var minSteerVersion = claudeVersion{2, 1, 334}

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

// cliSupport is what the installed claude can do, from its --version.
type cliSupport struct {
	version claudeVersion
	known   bool
	reason  string // why the version is unknown
}

func (c cliSupport) atLeast(v claudeVersion) bool { return c.known && !c.version.less(v) }

// relay reports whether the stdio permission relay can be used.
func (c cliSupport) relay() bool { return c.atLeast(minRelayVersion) }

// steer reports whether turns can be steered over stdin.
func (c cliSupport) steer() bool { return c.atLeast(minSteerVersion) }

func (c cliSupport) relayUnavailableReason() string {
	if !c.known {
		return c.reason
	}
	return "claude " + c.version.String() + " is older than " + minRelayVersion.String()
}

var (
	cliSupportMu    sync.Mutex
	cliSupportCache = map[string]cliSupport{}
)

// cliSupport probes the claude on PATH once per binary path; a failed probe
// is cached too, so an unusable CLI costs one probe per process.
func (a *Agent) cliSupport(ctx context.Context) cliSupport {
	binary := claudeBinary()
	cliSupportMu.Lock()
	defer cliSupportMu.Unlock()
	if cached, ok := cliSupportCache[binary]; ok {
		return cached
	}
	support := probeCLISupport(ctx, binary, a.env)
	cliSupportCache[binary] = support
	if a.permissionRelay && !support.relay() {
		slog.Default().Warn("claude permission relay unavailable; tool calls that need approval stay denied",
			"binary", binary, "reason", support.relayUnavailableReason())
	}
	return support
}

func probeCLISupport(ctx context.Context, binary string, env map[string]string) cliSupport {
	ctx, cancel := context.WithTimeout(ctx, versionProbeTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, binary, "--version")
	procutil.Prepare(cmd)
	cmd.Env = runner.BuildEnv(env, "CLAUDECODE")
	out, err := cmd.Output()
	if err != nil {
		return cliSupport{reason: "claude --version failed: " + err.Error()}
	}
	version, ok := parseClaudeVersion(string(out))
	if !ok {
		return cliSupport{reason: "unrecognised claude --version output: " + strings.TrimSpace(string(out))}
	}
	return cliSupport{version: version, known: true}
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
