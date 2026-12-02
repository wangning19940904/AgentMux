package cliagents

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wangning19940904/AgentMux/core"
)

// A Ticket's thread on the shared app-server gets the AgentMux MCP server
// with the Ticket's token as a header; another thread on the same server gets
// nothing.
func TestCodexTicketThreadCarriesItsMCPToken(t *testing.T) {
	dir, cfg := fakeCodex(t)
	agent := newFakeCodexAgent(t, cfg)
	defer agent.Stop(context.Background())
	server := core.MCPServer{Name: "agentmux", Transport: "http", URL: "http://127.0.0.1:8765/mcp/v1/agentmux", BearerTokenEnv: "AGENTMUX_MCP_TOKEN", Enabled: true}
	ticket := core.WithTurnMCPServers(context.Background(), core.TurnMCPServer{Server: server, Token: "amd1..tkt_1.secret"})

	first, err := agent.StartSession(ticket, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close(context.Background())
	second, err := agent.StartSession(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close(context.Background())

	if starts := readLines(dir, "starts"); len(starts) != 1 {
		t.Fatalf("app-server starts = %q; want one shared server", starts)
	}
	data, err := os.ReadFile(filepath.Join(dir, "thread-configs"))
	if err != nil {
		t.Fatal(err)
	}
	configs := map[string]map[string]any{}
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		id, raw, _ := strings.Cut(line, " ")
		var config map[string]any
		if err := json.Unmarshal([]byte(raw), &config); err != nil {
			t.Fatal(err)
		}
		configs[id] = config
	}
	if len(configs) != 2 {
		t.Fatalf("thread configs = %v; want one per thread on one app-server", configs)
	}
	got := configs[first.(*codexSession).ID()]
	headers, _ := got["mcp_servers.agentmux.http_headers"].(map[string]any)
	if got["mcp_servers.agentmux.url"] != server.URL || headers["Authorization"] != "Bearer amd1..tkt_1.secret" {
		t.Fatalf("Ticket thread config = %v", got)
	}
	if other := configs[second.(*codexSession).ID()]; other != nil {
		t.Fatalf("another thread's config = %v; want none", other)
	}
}

func TestCodexTurnMCPConfigSkipsWhatItCannotName(t *testing.T) {
	config := codexTurnMCPConfig([]core.TurnMCPServer{
		{Server: core.MCPServer{Name: "a.b", Transport: "http", URL: "http://x"}, Token: "t"},
		{Server: core.MCPServer{Name: "local", Transport: "stdio", Command: "x"}, Token: "t"},
		{Server: core.MCPServer{Name: "nourl", Transport: "http"}, Token: "t"},
	})
	if len(config) != 0 {
		t.Fatalf("config = %v", config)
	}
}
