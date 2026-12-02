package claudecode

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/wangning19940904/AgentMux/core"
)

// envClaude installs a `claude` on PATH that writes the MCP token variable it
// was started with, then ends the turn.
func envClaude(t *testing.T) (envFile string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("shell mock is unix-only")
	}
	bin := t.TempDir()
	envFile = filepath.Join(bin, "env")
	script := `#!/bin/sh
printf '%s|%s' "${AGENTMUX_MCP_TOKEN-unset}" "${KEPT-unset}" > "` + envFile + `"
echo '{"type":"result","subtype":"success","result":"ok","session_id":"s1"}'
`
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	return envFile
}

func runMCPEnvTurn(t *testing.T, ctx context.Context, envFile string) string {
	t.Helper()
	_ = os.Remove(envFile)
	agent, err := core.CreateAgent("claudecode", map[string]any{
		// An Agent's own value never outlives a Ticket's token.
		"env": map[string]string{"AGENTMUX_MCP_TOKEN": "agent-own", "KEPT": "yes"},
	})
	if err != nil {
		t.Fatal(err)
	}
	session, err := agent.StartSession(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	events, err := session.Send(ctx, "hello")
	if err != nil {
		t.Fatal(err)
	}
	timeout := time.After(10 * time.Second)
	for {
		select {
		case _, ok := <-events:
			if !ok {
				data, err := os.ReadFile(envFile)
				if err != nil {
					t.Fatal(err)
				}
				return string(data)
			}
		case <-timeout:
			t.Fatal("turn did not end")
		}
	}
}

func TestTicketTurnGivesClaudeItsMCPToken(t *testing.T) {
	envFile := envClaude(t)
	server := core.MCPServer{Name: "agentmux", Transport: "http", URL: "http://127.0.0.1:1/mcp", BearerTokenEnv: "AGENTMUX_MCP_TOKEN", Enabled: true}
	ticket := core.WithTurnMCPServers(context.Background(), core.TurnMCPServer{Server: server, Token: "amd1..tkt_1.secret"})

	if got := runMCPEnvTurn(t, ticket, envFile); got != "amd1..tkt_1.secret|yes" {
		t.Fatalf("Ticket turn environment = %q", got)
	}
	if got := runMCPEnvTurn(t, context.Background(), envFile); got != "agent-own|yes" || strings.Contains(got, "tkt_1") {
		t.Fatalf("another turn's environment = %q", got)
	}
}
