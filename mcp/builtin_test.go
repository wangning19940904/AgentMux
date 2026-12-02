package mcp

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/wangning19940904/AgentMux/core"
	"github.com/wangning19940904/AgentMux/store"
)

func TestBuiltInServersAreListedAndCannotBeReplaced(t *testing.T) {
	st, err := store.OpenLegacySQLite(filepath.Join(t.TempDir(), "mcp.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	registry := New(st)
	builtIn := core.MCPServer{Name: "agentmux", Transport: "http", URL: "http://127.0.0.1:8765/mcp/v1/agentmux", BearerTokenEnv: "AGENTMUX_MCP_TOKEN", Enabled: true}
	registry.AddBuiltIn(builtIn)
	ctx := context.Background()
	if err := registry.Upsert(ctx, &core.MCPServer{Name: "files", Command: "npx", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	items, err := registry.List(ctx)
	if err != nil || len(items) != 2 || items[0].Name != "files" || items[1].URL != builtIn.URL || items[1].BearerTokenEnv != builtIn.BearerTokenEnv {
		t.Fatalf("items = %+v, %v", items, err)
	}
	if err := registry.Upsert(ctx, &core.MCPServer{Name: "AgentMux", Transport: "http", URL: "http://example.com", Enabled: true}); err == nil {
		t.Fatal("a stored server replaced the built-in one")
	}
	if err := registry.Delete(ctx, "agentmux"); err == nil {
		t.Fatal("the built-in server was deleted")
	}
}
