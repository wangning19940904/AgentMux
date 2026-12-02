package workspace

import (
	"encoding/json"
	"testing"

	"github.com/BurntSushi/toml"

	"github.com/wangning19940904/AgentMux/core"
)

// An http server whose token a turn holds is rendered so that Claude Code
// reads the variable and Codex names no token at all (its thread config
// carries the header); the file never holds a token.
func TestMCPConfigReadsTheBearerTokenFromTheEnvironment(t *testing.T) {
	definition := core.MCPServer{
		Name: "agentmux", Transport: "http", URL: "http://127.0.0.1:8765/mcp/v1/agentmux",
		BearerTokenEnv: "AGENTMUX_MCP_TOKEN", Enabled: true,
	}
	data, err := renderMCPConfig("claudecode", []core.MCPServer{definition})
	if err != nil {
		t.Fatal(err)
	}
	var claude struct {
		MCPServers map[string]struct {
			Type    string            `json:"type"`
			URL     string            `json:"url"`
			Headers map[string]string `json:"headers"`
		} `json:"mcpServers"`
	}
	if err := json.Unmarshal(data, &claude); err != nil {
		t.Fatal(err)
	}
	entry := claude.MCPServers["agentmux"]
	if entry.Type != "http" || entry.URL != definition.URL || entry.Headers["Authorization"] != "Bearer ${AGENTMUX_MCP_TOKEN:-}" {
		t.Fatalf("claude entry = %+v", entry)
	}

	data, err = renderMCPConfig("codex", []core.MCPServer{definition})
	if err != nil {
		t.Fatal(err)
	}
	var codex struct {
		MCPServers map[string]map[string]any `toml:"mcp_servers"`
	}
	if _, err := toml.Decode(string(data), &codex); err != nil {
		t.Fatal(err)
	}
	if got := codex.MCPServers["agentmux"]; got["url"] != definition.URL || len(got) != 1 {
		t.Fatalf("codex entry = %v", got)
	}

	// Without a token variable an http entry is rendered as before.
	definition.BearerTokenEnv = ""
	data, err = renderMCPConfig("codex", []core.MCPServer{definition})
	if err != nil {
		t.Fatal(err)
	}
	codex.MCPServers = nil
	if _, err := toml.Decode(string(data), &codex); err != nil || len(codex.MCPServers["agentmux"]) != 1 {
		t.Fatalf("codex entry without a token = %v, %v", codex.MCPServers, err)
	}
}
