package server

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wangning19940904/AgentMux/library"
	"github.com/wangning19940904/AgentMux/mcp"
	"github.com/wangning19940904/AgentMux/skills"
)

func TestLibraryRoutesDiscoverImportAndEdit(t *testing.T) {
	s, st := newTestServer(t)
	home := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, ".codex"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".codex", "AGENTS.md"), []byte("Prefer small commits.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".codex", "config.toml"), []byte("[mcp_servers.search]\ncommand = \"search-mcp\"\n\n[mcp_servers.search.env]\nSEARCH_KEY = \"hunter2\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	skillRoot := filepath.Join(home, "skills")
	registry := mcp.New(st)
	s.library = library.New(filepath.Join(home, "library"), skills.New(skillRoot), registry,
		library.Scanner{Home: home, Getenv: func(string) string { return "" }, Skip: []string{skillRoot}})

	rec := doJSON(t, s, http.MethodGet, "/api/v1/library/discovery", nil)
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "hunter2") {
		t.Fatalf("discovery: code = %d body = %s", rec.Code, rec.Body.String())
	}
	var scan library.Scan
	if err := json.Unmarshal(rec.Body.Bytes(), &scan); err != nil {
		t.Fatal(err)
	}
	if len(scan.Frameworks) != 1 || scan.Frameworks[0].Framework != "codex" || len(scan.Frameworks[0].Items) != 2 {
		t.Fatalf("scan = %+v", scan)
	}
	if rec := doJSON(t, s, http.MethodGet, "/api/v1/library/discovery?framework=claudecode", nil); !strings.Contains(rec.Body.String(), `"frameworks":[]`) {
		t.Fatalf("a framework that holds nothing: %s", rec.Body.String())
	}

	rec = doJSON(t, s, http.MethodPost, "/api/v1/library/import", map[string]any{"ids": []string{"codex:instructions:AGENTS.md", "codex:mcp_server:search"}})
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), `"error"`) {
		t.Fatalf("import: code = %d body = %s", rec.Code, rec.Body.String())
	}
	if rec := doJSON(t, s, http.MethodPost, "/api/v1/library/import", map[string]any{}); rec.Code != http.StatusBadRequest {
		t.Fatalf("an import of nothing: code = %d", rec.Code)
	}
	servers, _ := registry.List(t.Context())
	found := false
	for _, server := range servers {
		found = found || server.Name == "search" && server.Env["SEARCH_KEY"] == "hunter2"
	}
	if !found {
		t.Fatalf("the MCP registry did not get the server: %+v", servers)
	}

	rec = doJSON(t, s, http.MethodGet, "/api/v1/library", nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Prefer small commits.") {
		t.Fatalf("library: code = %d body = %s", rec.Code, rec.Body.String())
	}
	if rec := doJSON(t, s, http.MethodPut, "/api/v1/library/instructions", map[string]any{"instructions": "# Rules\n\nAsk before deleting."}); rec.Code != http.StatusOK {
		t.Fatalf("set instructions: code = %d body = %s", rec.Code, rec.Body.String())
	}
	if rec := doJSON(t, s, http.MethodPut, "/api/v1/library/memory", map[string]any{"file": "people.md", "title": "People", "content": "Ana owns billing."}); rec.Code != http.StatusOK {
		t.Fatalf("put topic: code = %d body = %s", rec.Code, rec.Body.String())
	}
	if rec := doJSON(t, s, http.MethodPut, "/api/v1/library/memory", map[string]any{"file": "../x.md", "content": "x"}); rec.Code != http.StatusBadRequest {
		t.Fatalf("a path as a topic file: code = %d", rec.Code)
	}
	if rec := doJSON(t, s, http.MethodGet, "/api/v1/library/memory?file=people.md", nil); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Ana owns billing.") {
		t.Fatalf("get topic: code = %d body = %s", rec.Code, rec.Body.String())
	}
	if rec := doJSON(t, s, http.MethodDelete, "/api/v1/library/memory?file=people.md", nil); rec.Code != http.StatusOK {
		t.Fatalf("delete topic: code = %d", rec.Code)
	}
	if rec := doJSON(t, s, http.MethodGet, "/api/v1/library/memory?file=people.md", nil); rec.Code != http.StatusNotFound {
		t.Fatalf("a deleted topic: code = %d", rec.Code)
	}

	s.library = nil
	if rec := doJSON(t, s, http.MethodGet, "/api/v1/library", nil); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("without a library: code = %d", rec.Code)
	}
}
