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

func TestTurnMCPDefinitionsReachClaudeAsAPrivateFileThatIsRemoved(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell mock is unix-only")
	}
	bin := t.TempDir()
	seen := filepath.Join(bin, "seen")
	// The mock records its first two arguments, the file's mode and content.
	script := `#!/bin/sh
{ printf '%s %s\n' "$1" "$2"; ls -l "$2" | cut -c1-10; cat "$2"; } > "` + seen + `"
echo '{"type":"result","subtype":"success","result":"ok","session_id":"s1"}'
`
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	ctx := core.WithTurnMCPDefinitions(context.Background(),
		core.MCPServer{Name: "search", Transport: "stdio", Command: "search-mcp", Args: []string{"--stdio"}, Env: map[string]string{"KEY": "v"}, Enabled: true},
		core.MCPServer{Name: "files", Transport: "http", URL: "https://files.example.com/mcp", BearerTokenEnv: "FILES_TOKEN", Enabled: true},
	)
	agent, err := core.CreateAgent("claudecode", map[string]any{})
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
	for range events {
	}
	data, err := os.ReadFile(seen)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.SplitN(string(data), "\n", 3)
	if len(lines) != 3 || !strings.HasPrefix(lines[0], "--mcp-config ") {
		t.Fatalf("claude was started with: %s", data)
	}
	if lines[1] != "-rw-------" {
		t.Errorf("the file's mode = %s", lines[1])
	}
	for _, want := range []string{`"search":{"args":["--stdio"],"command":"search-mcp","env":{"KEY":"v"}}`, `"type":"http"`, `"url":"https://files.example.com/mcp"`, `Bearer ${FILES_TOKEN:-}`} {
		if !strings.Contains(lines[2], want) {
			t.Errorf("the configuration lacks %s:\n%s", want, lines[2])
		}
	}
	file := strings.TrimPrefix(lines[0], "--mcp-config ")
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Errorf("the file outlived its turn: %v", err)
	}

	// A turn without definitions gets no flag.
	events, err = session.Send(context.Background(), "again")
	if err != nil {
		t.Fatal(err)
	}
	for range events {
	}
	if data, _ := os.ReadFile(seen); strings.HasPrefix(string(data), "--mcp-config") {
		t.Errorf("a plain turn was given a configuration: %s", data)
	}
}
