package core

import (
	"context"
	"testing"
)

func TestTurnMCPDefinitionsKeepNamedEnabledServers(t *testing.T) {
	ctx := context.Background()
	if got := TurnMCPDefinitionsFrom(WithTurnMCPDefinitions(ctx)); got != nil {
		t.Fatalf("no servers = %+v", got)
	}
	ctx = WithTurnMCPDefinitions(ctx,
		MCPServer{Name: "search", Command: "search-mcp", Enabled: true},
		MCPServer{Name: "off", Command: "off-mcp"},
		MCPServer{Name: " ", Command: "unnamed", Enabled: true},
	)
	got := TurnMCPDefinitionsFrom(ctx)
	if len(got) != 1 || got[0].Name != "search" {
		t.Fatalf("definitions = %+v", got)
	}
	if len(TurnMCPServersFrom(ctx)) != 0 {
		t.Fatal("definitions are not token servers")
	}
}
