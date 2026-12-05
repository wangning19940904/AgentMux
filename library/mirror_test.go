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

// machine is one machine's library with its own skill library and registry.
type machine struct {
	library  *Library
	registry *fakeRegistry
	skills   *skills.FSManager
	skillDir string
}

func newMachine(t *testing.T) machine {
	t.Helper()
	root := t.TempDir()
	skillDir := filepath.Join(root, "skills")
	manager := skills.New(skillDir)
	registry := &fakeRegistry{servers: map[string]core.MCPServer{}}
	return machine{
		library:  New(filepath.Join(root, "library"), manager, registry, Scanner{Home: filepath.Join(root, "home")}),
		registry: registry, skills: manager, skillDir: skillDir,
	}
}

// hubSource serves one machine's library to another, as the link does.
type hubSource struct {
	hub     machine
	fetched []string
	err     error
}

func (h *hubSource) Bundle(ctx context.Context) (Bundle, error) {
	if h.err != nil {
		return Bundle{}, h.err
	}
	bundle, err := h.hub.library.Export(ctx)
	if err != nil {
		return bundle, err
	}
	// What a machine gets went through JSON.
	data, _ := json.Marshal(bundle)
	var received Bundle
	return received, json.Unmarshal(data, &received)
}

func (h *hubSource) Skill(ctx context.Context, name string) (map[string]string, error) {
	h.fetched = append(h.fetched, name)
	return h.hub.library.SkillFiles(ctx, name)
}

func newHub(t *testing.T) machine {
	t.Helper()
	hub := newMachine(t)
	if err := hub.library.SetInstructions("# Rules\n\nNever push to main."); err != nil {
		t.Fatal(err)
	}
	if err := hub.library.PutTopic(Topic{File: "people.md", Title: "People", Description: "Who owns what", Content: "Ana owns billing."}); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(hub.skillDir, "review", "SKILL.md"), "---\nname: review\ndescription: Review a diff\n---\n\nRead the diff first.\n")
	write(t, filepath.Join(hub.skillDir, "review", "notes", "checklist.md"), "- tests\n")
	hub.registry.servers["search"] = core.MCPServer{Name: "search", Transport: "stdio", Command: "search-mcp", Args: []string{"--stdio"}, Env: map[string]string{"SEARCH_KEY": "hub-secret"}, Enabled: true}
	hub.registry.servers["docs"] = core.MCPServer{Name: "docs", Transport: "http", URL: "https://docs.example.com/mcp", Enabled: true}
	hub.registry.servers["keyed"] = core.MCPServer{Name: "keyed", Transport: "stdio", Command: "keyed-mcp", Args: []string{"--api-key", "sk-live-1234567890abcdef"}, Enabled: true}
	hub.registry.servers["off"] = core.MCPServer{Name: "off", Transport: "stdio", Command: "off-mcp"}
	return hub
}

func TestExportSharesNoCredentials(t *testing.T) {
	hub := newHub(t)
	bundle, err := hub.library.Export(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(bundle)
	for _, secret := range []string{"hub-secret", "sk-live-1234567890abcdef"} {
		if strings.Contains(string(data), secret) {
			t.Errorf("the bundle holds %q", secret)
		}
	}
	var names []string
	for _, server := range bundle.MCPServers {
		names = append(names, server.Name)
	}
	if got := strings.Join(names, ","); got != "docs,search" {
		t.Errorf("shared servers = %s", got)
	}
	if bundle.MCPServers[1].EnvKeys[0] != "SEARCH_KEY" {
		t.Errorf("env keys = %v", bundle.MCPServers[1].EnvKeys)
	}
	if len(bundle.Skipped) != 1 || !strings.Contains(bundle.Skipped[0], "MCP server keyed") {
		t.Errorf("skipped = %v", bundle.Skipped)
	}
	if len(bundle.Skills) != 1 || bundle.Skills[0].Name != "review" || len(bundle.Topics) != 1 {
		t.Errorf("bundle = %+v", bundle)
	}
	other, _ := hub.library.Export(context.Background())
	if bundle.Digest() != other.Digest() {
		t.Error("the same library has two digests")
	}
}

func TestMirrorMakesAMachinesLibraryTheHubs(t *testing.T) {
	ctx := context.Background()
	hub, node := newHub(t), newMachine(t)
	// What the node had of its own.
	if err := node.library.SetInstructions("Node rules."); err != nil {
		t.Fatal(err)
	}
	if err := node.library.PutTopic(Topic{File: "local.md", Title: "Local", Content: "Only here."}); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(node.skillDir, "mine", "SKILL.md"), "---\nname: mine\n---\n")
	node.registry.servers["own"] = core.MCPServer{Name: "own", Command: "own-mcp", Enabled: true}

	source := &hubSource{hub: hub}
	syncer := NewSyncer(node.library, source, nil)
	status := syncer.Sync(ctx)
	if status.Error != "" || !status.Following || len(status.Conflicts) != 0 {
		t.Fatalf("status = %+v", status)
	}
	if instructions, _ := node.library.Instructions(); instructions != "# Rules\n\nNever push to main.\n" {
		t.Errorf("instructions = %q", instructions)
	}
	topics, _ := node.library.Topics()
	if len(topics) != 1 || topics[0].File != "people.md" || topics[0].Description != "Who owns what" {
		t.Errorf("topics = %+v", topics)
	}
	for _, kept := range []string{"AGENTS.md", "memory/local.md"} {
		if _, err := os.Stat(filepath.Join(node.library.Dir(), "before-hub", kept)); err != nil {
			t.Errorf("the node's own %s was not kept aside: %v", kept, err)
		}
	}
	if data, err := os.ReadFile(filepath.Join(node.skillDir, "review", "notes", "checklist.md")); err != nil || string(data) != "- tests\n" {
		t.Errorf("the hub's skill did not arrive whole: %q %v", data, err)
	}
	if _, err := os.Stat(filepath.Join(node.skillDir, "mine", "SKILL.md")); err != nil {
		t.Error("the node's own skill was removed")
	}
	search := node.registry.servers["search"]
	if search.Command != "search-mcp" || len(search.Env) != 0 || search.Enabled {
		t.Errorf("a server that needs credentials must arrive without them, turned off: %+v", search)
	}
	if docs := node.registry.servers["docs"]; !docs.Enabled || docs.URL != "https://docs.example.com/mcp" {
		t.Errorf("a server that needs none must arrive turned on: %+v", docs)
	}
	if _, ok := node.registry.servers["own"]; !ok {
		t.Error("the node's own server was removed")
	}
	if got := status.NeedsCredentials["search"]; len(got) != 1 || got[0] != "SEARCH_KEY" {
		t.Errorf("needs credentials = %v", status.NeedsCredentials)
	}
	if len(status.Skipped) != 1 {
		t.Errorf("what the hub does not share = %v", status.Skipped)
	}

	// The library is the hub's now.
	for name, err := range map[string]error{
		"instructions": node.library.SetInstructions("mine again"),
		"topic":        node.library.PutTopic(Topic{File: "x.md", Content: "x"}),
		"delete":       node.library.DeleteTopic("people.md"),
	} {
		if !errors.Is(err, ErrFollowing) {
			t.Errorf("%s on a following machine: %v", name, err)
		}
	}
	if _, err := node.library.Import(ctx, []string{"x"}, false); !errors.Is(err, ErrFollowing) {
		t.Errorf("import on a following machine: %v", err)
	}

	// The node sets its own credentials and state; the hub changes things.
	search.Env, search.Enabled = map[string]string{"SEARCH_KEY": "node-secret"}, true
	node.registry.servers["search"] = search
	source.fetched = nil
	if status = syncer.Sync(ctx); len(source.fetched) != 0 || len(status.NeedsCredentials) != 0 {
		t.Fatalf("an unchanged library was fetched again, or credentials are still asked for: %v %+v", source.fetched, status)
	}
	hubSearch := hub.registry.servers["search"]
	hubSearch.Args = []string{"--stdio", "--fast"}
	hub.registry.servers["search"] = hubSearch
	delete(hub.registry.servers, "docs")
	write(t, filepath.Join(hub.skillDir, "review", "SKILL.md"), "---\nname: review\ndescription: Review a diff\n---\n\nRead the tests first.\n")
	if err := hub.library.DeleteTopic("people.md"); err != nil {
		t.Fatal(err)
	}
	if err := hub.library.PutTopic(Topic{File: "deploy.md", Title: "Deploy", Content: "Run make ship."}); err != nil {
		t.Fatal(err)
	}
	if status = syncer.Sync(ctx); status.Error != "" || len(status.Conflicts) != 0 {
		t.Fatalf("status after the hub changed = %+v", status)
	}
	search = node.registry.servers["search"]
	if strings.Join(search.Args, " ") != "--stdio --fast" || search.Env["SEARCH_KEY"] != "node-secret" || !search.Enabled {
		t.Errorf("the hub's change must keep the node's credentials and state: %+v", search)
	}
	if _, ok := node.registry.servers["docs"]; ok {
		t.Error("a server the hub no longer shares stayed")
	}
	if data, _ := os.ReadFile(filepath.Join(node.skillDir, "review", "SKILL.md")); !strings.Contains(string(data), "tests first") {
		t.Errorf("the changed skill did not arrive: %s", data)
	}
	if topics, _ := node.library.Topics(); len(topics) != 1 || topics[0].File != "deploy.md" {
		t.Errorf("topics after the hub changed = %+v", topics)
	}
	index, _ := os.ReadFile(filepath.Join(node.library.Dir(), "memory", "MEMORY.md"))
	if strings.Contains(string(index), "people.md") || !strings.Contains(string(index), "deploy.md") {
		t.Errorf("index = %s", index)
	}

	// The hub stops sharing the skill.
	if err := hub.skills.SetEnabled(ctx, "review", false); err != nil {
		t.Fatal(err)
	}
	syncer.Sync(ctx)
	if _, err := os.Stat(filepath.Join(node.skillDir, "review")); !os.IsNotExist(err) {
		t.Errorf("a skill the hub no longer shares stayed: %v", err)
	}

	// The hub is away: the library stays its, and says why it is old.
	source.err = errors.New("the hub did not answer")
	if status = syncer.Sync(ctx); status.Error == "" || !status.Following {
		t.Fatalf("status while the hub is away = %+v", status)
	}
	// The machine leaves the hub: the library is its own again, as it stands.
	source.err = ErrNoHub
	if status = syncer.Sync(ctx); status.Following || status.Error != "" {
		t.Fatalf("status after leaving = %+v", status)
	}
	if err := node.library.SetInstructions("mine again"); err != nil {
		t.Errorf("the library must be changeable again: %v", err)
	}
}

func TestMirrorNeverOverwritesWhatTheMachineHadItself(t *testing.T) {
	ctx := context.Background()
	hub, node := newHub(t), newMachine(t)
	write(t, filepath.Join(node.skillDir, "review", "SKILL.md"), "---\nname: review\ndescription: Ours\n---\n")
	node.registry.servers["docs"] = core.MCPServer{Name: "docs", Transport: "http", URL: "https://other.example.com/mcp", Enabled: true}
	status := NewSyncer(node.library, &hubSource{hub: hub}, nil).Sync(ctx)
	if got := strings.Join(status.Conflicts, "\n"); !strings.Contains(got, "skill review") || !strings.Contains(got, "MCP server docs") {
		t.Fatalf("conflicts = %v", status.Conflicts)
	}
	if data, _ := os.ReadFile(filepath.Join(node.skillDir, "review", "SKILL.md")); !strings.Contains(string(data), "Ours") {
		t.Error("the node's own skill was overwritten")
	}
	if node.registry.servers["docs"].URL != "https://other.example.com/mcp" {
		t.Error("the node's own server was overwritten")
	}
	// And never removes them when the hub stops sharing its own.
	delete(hub.registry.servers, "docs")
	if err := hub.skills.SetEnabled(ctx, "review", false); err != nil {
		t.Fatal(err)
	}
	NewSyncer(node.library, &hubSource{hub: hub}, nil).Sync(ctx)
	if _, ok := node.registry.servers["docs"]; !ok {
		t.Error("the node's own server was removed")
	}
	if _, err := os.Stat(filepath.Join(node.skillDir, "review", "SKILL.md")); err != nil {
		t.Error("the node's own skill was removed")
	}
}

func TestMirrorRefusesASkillWithAnUnsafePath(t *testing.T) {
	ctx := context.Background()
	hub, node := newHub(t), newMachine(t)
	bundle, _ := hub.library.Export(ctx)
	state, err := node.library.Mirror(ctx, bundle, func(context.Context, string) (map[string]string, error) {
		return map[string]string{"SKILL.md": "LS0tCm5hbWU6IHJldmlldwotLS0K", "../../escape.md": "eA=="}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(state.Conflicts, "\n"); !strings.Contains(got, "unsafe path") {
		t.Fatalf("conflicts = %v", state.Conflicts)
	}
	if _, err := os.Stat(filepath.Join(node.skillDir, "review")); !os.IsNotExist(err) {
		t.Error("a refused skill was installed")
	}
}
