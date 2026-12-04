package library

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wangning19940904/AgentMux/core"
	"github.com/wangning19940904/AgentMux/skills"
)

type fakeRegistry struct {
	servers map[string]core.MCPServer
}

func (r *fakeRegistry) Name() string { return "fake" }

func (r *fakeRegistry) List(context.Context) ([]core.MCPServer, error) {
	var out []core.MCPServer
	for _, server := range r.servers {
		out = append(out, server)
	}
	return out, nil
}

func (r *fakeRegistry) Upsert(_ context.Context, server *core.MCPServer) error {
	if server.Name == "builtin" {
		return errors.New("built in")
	}
	r.servers[server.Name] = *server
	return nil
}

func (r *fakeRegistry) Delete(_ context.Context, name string) error {
	delete(r.servers, name)
	return nil
}

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// fixture is a home directory holding what Claude Code, Codex, Gemini CLI
// and OpenCode keep, and a library beside it.
type fixture struct {
	home     string
	library  *Library
	registry *fakeRegistry
	skills   *skills.FSManager
	skillDir string
}

func newFixture(t *testing.T) fixture {
	t.Helper()
	home := t.TempDir()
	write(t, filepath.Join(home, ".claude", "CLAUDE.md"), "# Mine\n\nAlways answer in English.\n")
	write(t, filepath.Join(home, ".claude", "projects", "-Users-me-app", "memory", "MEMORY.md"), "- [Deploy](deploy.md) — how\n")
	write(t, filepath.Join(home, ".claude", "projects", "-Users-me-app", "memory", "deploy.md"),
		"---\nname: deploy-steps\ndescription: How the app is deployed\n---\n\nRun make ship from main.\n")
	write(t, filepath.Join(home, ".claude", "skills", "review", "SKILL.md"), "---\nname: review\ndescription: Review a diff\n---\n\nRead the diff first.\n")
	write(t, filepath.Join(home, ".claude", "skills", "review", "checklist.md"), "- tests\n")
	write(t, filepath.Join(home, ".claude", "skills", ".hidden", "SKILL.md"), "---\nname: hidden\n---\n")
	write(t, filepath.Join(home, ".claude.json"), `{"numStartups": 3, "mcpServers": {
		"files": {"command": "npx", "args": ["-y", "files-mcp", "--api-key", "sk-live-1234567890abcdef"], "env": {"FILES_TOKEN": "secret-value"}},
		"docs": {"type": "http", "url": "https://user:pw@docs.example.com/mcp?token=abc", "headers": {"Authorization": "Bearer zzz"}}
	}}`)

	write(t, filepath.Join(home, ".codex", "AGENTS.md"), "Prefer small commits.\n")
	write(t, filepath.Join(home, ".codex", "memories", "MEMORY.md"), "# Codex memory\n\nThe staging database is read-only.\n")
	write(t, filepath.Join(home, ".codex", "memories", "raw_memories.md"), "raw\n")
	write(t, filepath.Join(home, ".codex", "config.toml"), "model = \"x\"\n\n[mcp_servers.search]\ncommand = \"search-mcp\"\nargs = [\"--stdio\"]\n\n[mcp_servers.search.env]\nSEARCH_KEY = \"k\"\n\n[mcp_servers.remote]\nurl = \"https://mcp.example.com/v1\"\nbearer_token_env_var = \"REMOTE_TOKEN\"\nenabled = false\n")
	write(t, filepath.Join(home, ".codex", "skills", ".system", "builtin", "SKILL.md"), "---\nname: builtin\n---\n")
	write(t, filepath.Join(home, ".agents", "skills", "group", "ship", "SKILL.md"), "---\nname: ship\ndescription: Ship a release\n---\n\nTag, then push.\n")

	write(t, filepath.Join(home, ".gemini", "GEMINI.md"), "Use tabs.\n")
	write(t, filepath.Join(home, ".gemini", "settings.json"), `{"mcpServers": {"stream": {"httpUrl": "https://g.example.com/mcp"}, "events": {"url": "https://g.example.com/sse"}}}`)
	write(t, filepath.Join(home, ".config", "opencode", "opencode.json"), `{"mcp": {"local": {"type": "local", "command": ["bun", "x", "tool"], "environment": {"A": "b"}}, "far": {"type": "remote", "url": "https://o.example.com/mcp"}}}`)

	skillDir := filepath.Join(home, ".agentmux", "tools", "skills")
	manager := skills.New(skillDir)
	registry := &fakeRegistry{servers: map[string]core.MCPServer{}}
	scanner := Scanner{Home: home, Getenv: func(string) string { return "" }, Skip: []string{skillDir}}
	return fixture{
		home: home, registry: registry, skills: manager, skillDir: skillDir,
		library: New(filepath.Join(home, ".agentmux", "library"), manager, registry, scanner),
	}
}

func itemsByID(scan Scan) map[string]Item {
	out := map[string]Item{}
	for _, framework := range scan.Frameworks {
		for _, item := range framework.Items {
			out[item.ID] = item
		}
	}
	return out
}

func TestScanFindsWhatEachFrameworkHolds(t *testing.T) {
	f := newFixture(t)
	scan, err := f.library.Discover(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var kinds []string
	for _, framework := range scan.Frameworks {
		kinds = append(kinds, framework.Framework)
	}
	if got := strings.Join(kinds, ","); got != "claudecode,codex,gemini,opencode" {
		t.Fatalf("frameworks = %s", got)
	}
	items := itemsByID(scan)
	for _, id := range []string{
		"claudecode:instructions:CLAUDE.md",
		"claudecode:memory:projects/-Users-me-app/memory/deploy.md",
		"claudecode:mcp_server:files", "claudecode:mcp_server:docs", "claudecode:skill:skills/review",
		"codex:instructions:AGENTS.md", "codex:memory:memories/MEMORY.md",
		"codex:mcp_server:search", "codex:mcp_server:remote", "codex:skill:skills/group/ship",
		"gemini:instructions:GEMINI.md", "gemini:mcp_server:stream", "gemini:mcp_server:events",
		"opencode:mcp_server:local", "opencode:mcp_server:far",
	} {
		if item, ok := items[id]; !ok {
			t.Errorf("missing %s", id)
		} else if item.State != StateNew {
			t.Errorf("%s state = %s", id, item.State)
		}
	}
	for id := range items {
		// Claude Code's MEMORY.md only indexes; the others are the
		// frameworks' own files.
		if strings.HasPrefix(id, "claudecode:memory:") && strings.HasSuffix(id, "/MEMORY.md") {
			t.Errorf("unexpected item %s", id)
		}
		for _, unwanted := range []string{"raw_memories", "hidden", "builtin"} {
			if strings.Contains(id, unwanted) {
				t.Errorf("unexpected item %s", id)
			}
		}
	}
	memory := items["claudecode:memory:projects/-Users-me-app/memory/deploy.md"]
	if memory.Name != "deploy-steps" || memory.Description != "How the app is deployed" || memory.Group != "Users-me-app" || memory.Preview != "Run make ship from main." {
		t.Errorf("memory item = %+v", memory)
	}
	if got := items["gemini:mcp_server:stream"].MCP.Transport; got != "http" {
		t.Errorf("httpUrl transport = %s", got)
	}
	if got := items["gemini:mcp_server:events"].MCP.Transport; got != "sse" {
		t.Errorf("sse url transport = %s", got)
	}
	if local := items["opencode:mcp_server:local"].MCP; local.Command != "bun" || strings.Join(local.Args, " ") != "x tool" {
		t.Errorf("opencode command = %+v", local)
	}
	if remote := items["codex:mcp_server:remote"]; !strings.Contains(remote.Note, "turned off") || strings.Join(remote.MCP.EnvKeys, ",") != "REMOTE_TOKEN" {
		t.Errorf("codex remote = %+v %+v", remote, remote.MCP)
	}
}

func TestScanNeverShowsCredentials(t *testing.T) {
	f := newFixture(t)
	scan, err := f.library.Discover(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(scan)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"sk-live-1234567890abcdef", "secret-value", "user:pw", "token=abc", "Bearer zzz", "\"k\""} {
		if strings.Contains(string(encoded), secret) {
			t.Errorf("scan output holds %q", secret)
		}
	}
	files := itemsByID(scan)["claudecode:mcp_server:files"]
	if strings.Join(files.MCP.EnvKeys, ",") != "FILES_TOKEN" || files.MCP.Args[3] != masked {
		t.Errorf("files view = %+v", files.MCP)
	}
	if docs := itemsByID(scan)["claudecode:mcp_server:docs"]; !strings.Contains(docs.Note, "headers") {
		t.Errorf("docs note = %q", docs.Note)
	}
}

func TestImportBringsItemsIntoTheLibrary(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	ids := []string{
		"claudecode:instructions:CLAUDE.md", "codex:instructions:AGENTS.md",
		"claudecode:memory:projects/-Users-me-app/memory/deploy.md",
		"claudecode:skill:skills/review", "claudecode:mcp_server:files", "nope:skill:x",
	}
	results, err := f.library.Import(ctx, ids, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, result := range results[:5] {
		if result.Error != "" {
			t.Errorf("%s: %s", result.ID, result.Error)
		}
	}
	if results[5].Error == "" {
		t.Error("an unknown item was imported")
	}

	instructions, _ := f.library.Instructions()
	for _, want := range []string{"## From Claude Code (CLAUDE.md)", "Always answer in English.", "## From Codex (AGENTS.md)", "Prefer small commits."} {
		if !strings.Contains(instructions, want) {
			t.Errorf("AGENTS.md lacks %q:\n%s", want, instructions)
		}
	}
	topics, err := f.library.Topics()
	if err != nil || len(topics) != 1 {
		t.Fatalf("topics = %+v, %v", topics, err)
	}
	if topics[0].Title != "deploy-steps" || topics[0].Description != "How the app is deployed" || topics[0].Source != ids[2] || !strings.HasPrefix(topics[0].File, "claudecode-deploy-") {
		t.Errorf("topic = %+v", topics[0])
	}
	topic, _ := f.library.Topic(topics[0].File)
	if topic.Content != "Run make ship from main.\n" {
		t.Errorf("topic content = %q", topic.Content)
	}
	if _, err := os.Stat(filepath.Join(f.skillDir, "review", "checklist.md")); err != nil {
		t.Errorf("the skill's other files were not copied: %v", err)
	}
	// The registry gets the real values; they are the operator's own.
	if got := f.registry.servers["files"]; got.Env["FILES_TOKEN"] != "secret-value" || got.Args[3] != "sk-live-1234567890abcdef" || !got.Enabled {
		t.Errorf("registry server = %+v", got)
	}

	items := itemsByID(mustDiscover(t, f))
	for _, id := range ids[:5] {
		if items[id].State != StateImported {
			t.Errorf("%s state after import = %s", id, items[id].State)
		}
	}
	if items["codex:skill:skills/group/ship"].State != StateNew {
		t.Error("a skill that was not imported is not new")
	}
}

func mustDiscover(t *testing.T, f fixture) Scan {
	t.Helper()
	scan, err := f.library.Discover(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return scan
}

func TestImportAgainReplacesItsOwnBlockOnly(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	id := "claudecode:instructions:CLAUDE.md"
	if err := f.library.SetInstructions("# Team rules\n\nNever push to main.\n"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.library.Import(ctx, []string{id}, false); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(f.home, ".claude", "CLAUDE.md"), "Answer in German now.\n")
	if state := itemsByID(mustDiscover(t, f))[id].State; state != StateDiffers {
		t.Fatalf("state after the framework's file changed = %s", state)
	}
	current, _ := f.library.Instructions()
	if err := f.library.SetInstructions(current + "\n## After\n\nKeep me.\n"); err != nil {
		t.Fatal(err)
	}
	if results, err := f.library.Import(ctx, []string{id}, false); err != nil || results[0].Error != "" {
		t.Fatalf("import again: %v %+v", err, results)
	}
	instructions, _ := f.library.Instructions()
	if strings.Contains(instructions, "Always answer in English.") || strings.Count(instructions, "## From Claude Code") != 1 {
		t.Errorf("the old block was kept:\n%s", instructions)
	}
	for _, want := range []string{"Never push to main.", "Answer in German now.", "Keep me."} {
		if !strings.Contains(instructions, want) {
			t.Errorf("AGENTS.md lost %q:\n%s", want, instructions)
		}
	}
	if strings.Index(instructions, "Never push") > strings.Index(instructions, "German") || strings.Index(instructions, "German") > strings.Index(instructions, "Keep me") {
		t.Errorf("the block moved:\n%s", instructions)
	}
}

func TestImportNeedsReplaceToOverwriteAnotherSkillOrServer(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	write(t, filepath.Join(f.skillDir, "review", "SKILL.md"), "---\nname: review\ndescription: Ours\n---\n")
	f.registry.servers["search"] = core.MCPServer{Name: "search", Transport: "stdio", Command: "other", Enabled: true}
	ids := []string{"claudecode:skill:skills/review", "codex:mcp_server:search"}
	results, err := f.library.Import(ctx, ids, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, result := range results {
		if !strings.Contains(result.Error, "replace") {
			t.Errorf("%s was overwritten unasked: %+v", result.ID, result)
		}
	}
	if f.registry.servers["search"].Command != "other" {
		t.Error("the registry's server changed")
	}
	results, err = f.library.Import(ctx, ids, true)
	if err != nil || results[0].Error != "" || results[1].Error != "" {
		t.Fatalf("import with replace: %v %+v", err, results)
	}
	if f.registry.servers["search"].Command != "search-mcp" {
		t.Error("replace did not overwrite the server")
	}
}

func TestScanSkipsSkillsThatLinkIntoTheLibrary(t *testing.T) {
	f := newFixture(t)
	write(t, filepath.Join(f.skillDir, "ours", "SKILL.md"), "---\nname: ours\n---\n")
	if err := os.Symlink(filepath.Join(f.skillDir, "ours"), filepath.Join(f.home, ".claude", "skills", "ours")); err != nil {
		t.Skip("no symlinks here:", err)
	}
	if _, found := itemsByID(mustDiscover(t, f))["claudecode:skill:skills/ours"]; found {
		t.Error("a skill linked from the library was offered for import")
	}
}

func TestTopicsAndIndex(t *testing.T) {
	f := newFixture(t)
	if err := f.library.PutTopic(Topic{File: "people.md", Title: "People", Description: "Who owns what", Content: "Ana owns billing."}); err != nil {
		t.Fatal(err)
	}
	if err := f.library.PutTopic(Topic{File: "../escape.md", Content: "x"}); err == nil {
		t.Error("a path was accepted as a topic file")
	}
	if err := f.library.PutTopic(Topic{File: "MEMORY.md", Content: "x"}); err == nil {
		t.Error("the index was accepted as a topic file")
	}
	index, _ := os.ReadFile(filepath.Join(f.library.Dir(), "memory", "MEMORY.md"))
	if !strings.Contains(string(index), "- [People](people.md) — Who owns what") {
		t.Errorf("index = %s", index)
	}
	if err := f.library.PutTopic(Topic{File: "people.md", Title: "People", Description: "Owners", Content: "Ana owns billing and tax."}); err != nil {
		t.Fatal(err)
	}
	index, _ = os.ReadFile(filepath.Join(f.library.Dir(), "memory", "MEMORY.md"))
	if strings.Count(string(index), "people.md") != 1 || !strings.Contains(string(index), "— Owners") {
		t.Errorf("index after an update = %s", index)
	}
	if err := f.library.DeleteTopic("people.md"); err != nil {
		t.Fatal(err)
	}
	index, _ = os.ReadFile(filepath.Join(f.library.Dir(), "memory", "MEMORY.md"))
	if topics, _ := f.library.Topics(); len(topics) != 0 || strings.Contains(string(index), "people.md") {
		t.Errorf("after delete: topics %+v, index %s", topics, index)
	}
}

func TestCatalogAndSelect(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	if f.library.Catalog(ctx).Empty() != true {
		t.Fatal("a new library is not empty")
	}
	if _, err := f.library.Import(ctx, []string{"claudecode:instructions:CLAUDE.md", "claudecode:skill:skills/review", "codex:skill:skills/group/ship"}, false); err != nil {
		t.Fatal(err)
	}
	if err := f.library.PutTopic(Topic{File: "people.md", Title: "People", Description: "Who owns what", Content: "Ana owns billing."}); err != nil {
		t.Fatal(err)
	}
	if err := f.skills.SetEnabled(ctx, "ship", false); err != nil {
		t.Fatal(err)
	}
	catalog := f.library.Catalog(ctx)
	if strings.Contains(catalog.Instructions, "agentmux:from") || !strings.Contains(catalog.Instructions, "Always answer in English.") {
		t.Errorf("catalog instructions = %q", catalog.Instructions)
	}
	if len(catalog.Skills) != 1 || catalog.Skills[0] != (Entry{Name: "review", Description: "Review a diff"}) {
		t.Errorf("catalog skills = %+v", catalog.Skills)
	}
	if len(catalog.Topics) != 1 || catalog.Topics[0] != (Entry{Name: "people.md", Description: "People: Who owns what"}) {
		t.Errorf("catalog topics = %+v", catalog.Topics)
	}

	selected := f.library.Select(ctx, Selection{Skills: []string{"review", "ship", "review", "none"}, Topics: []string{"people", "gone.md"}}, false)
	if len(selected.Skills) != 1 || selected.Skills[0].Path != filepath.Join(f.skillDir, "review", "SKILL.md") || selected.Skills[0].Body != "" {
		t.Errorf("selected skills = %+v", selected.Skills)
	}
	if len(selected.Topics) != 1 || selected.Topics[0].Content != "Ana owns billing." {
		t.Errorf("selected topics = %+v", selected.Topics)
	}
	if got := strings.Join(selected.Unknown, ","); got != "memory topic gone.md,skill ship,skill none" {
		t.Errorf("unknown = %s", got)
	}
	if inline := f.library.Select(ctx, Selection{Skills: []string{"review"}}, true); !strings.Contains(inline.Skills[0].Body, "Read the diff first.") {
		t.Errorf("inline skill = %+v", inline.Skills)
	}
}

func TestTwoSkillRootsWithTheSameFolderGetDifferentIDs(t *testing.T) {
	f := newFixture(t)
	write(t, filepath.Join(f.home, ".codex", "skills", "tool", "SKILL.md"), "---\nname: tool-a\n---\n")
	write(t, filepath.Join(f.home, ".agents", "skills", "tool", "SKILL.md"), "---\nname: tool-b\n---\n")
	items := itemsByID(mustDiscover(t, f))
	if items["codex:skill:skills/tool"].Name != "tool-a" || items["codex:skill:skills/tool@.agents"].Name != "tool-b" {
		t.Errorf("skill ids = %v", items)
	}
}

func TestCatalogShowsAChangeMadeThroughTheLibraryAtOnce(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	if !f.library.Catalog(ctx).Empty() {
		t.Fatal("a new library is not empty")
	}
	if err := f.library.SetInstructions("Ask first."); err != nil {
		t.Fatal(err)
	}
	if got := f.library.Catalog(ctx).Instructions; got != "Ask first." {
		t.Errorf("catalog after a change = %q", got)
	}
	if _, err := f.library.Import(ctx, []string{"claudecode:skill:skills/review"}, false); err != nil {
		t.Fatal(err)
	}
	if got := f.library.Catalog(ctx).Skills; len(got) != 1 {
		t.Errorf("catalog after an import = %+v", got)
	}
}

func TestEditingAnImportedTopicKeepsItImported(t *testing.T) {
	f := newFixture(t)
	id := "claudecode:memory:projects/-Users-me-app/memory/deploy.md"
	if _, err := f.library.Import(context.Background(), []string{id}, false); err != nil {
		t.Fatal(err)
	}
	topics, _ := f.library.Topics()
	if err := f.library.PutTopic(Topic{File: topics[0].File, Title: "Deploy", Content: "Run make ship from the release branch."}); err != nil {
		t.Fatal(err)
	}
	topic, _ := f.library.Topic(topics[0].File)
	if topic.Source != id || topic.Content != "Run make ship from the release branch.\n" {
		t.Errorf("edited topic = %+v", topic)
	}
	if state := itemsByID(mustDiscover(t, f))[id].State; state != StateImported {
		t.Errorf("state after an edit in the library = %s", state)
	}
}
