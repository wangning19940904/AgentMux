package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wangning19940904/AgentMux/config"
	"github.com/wangning19940904/AgentMux/core"
	"github.com/wangning19940904/AgentMux/library"
	linkpkg "github.com/wangning19940904/AgentMux/link"
	"github.com/wangning19940904/AgentMux/mcp"
	"github.com/wangning19940904/AgentMux/skills"
	"github.com/wangning19940904/AgentMux/store"
)

// withLibrary gives a live server a library of its own, in a folder of its own.
func withLibrary(t *testing.T, machine liveServer) (skillDir string) {
	t.Helper()
	root := t.TempDir()
	skillDir = filepath.Join(root, "skills")
	machine.library = library.New(filepath.Join(root, "library"), skills.New(skillDir), mcp.New(machine.st), library.Scanner{Home: filepath.Join(root, "home")})
	machine.librarySync = library.NewSyncer(machine.library, hubLibrary{machine.Server}, nil)
	return skillDir
}

// A machine linked to a hub mirrors the hub's library over its link, and its
// own library routes then refuse changes.
func TestALinkedMachineMirrorsItsHubsLibrary(t *testing.T) {
	const token = "node-bridge-token"
	hub := newLiveServer(t, nil)
	node := newLiveServer(t, func(cfg *config.Config) { cfg.Bridge.Enabled, cfg.Bridge.Token = true, token })
	yes, no := true, false
	hub.primaryHubForTest, node.primaryHubForTest = &yes, &no
	hubSkills := withLibrary(t, hub)
	nodeSkills := withLibrary(t, node)
	ctx := context.Background()

	if err := hub.library.SetInstructions("Never push to main."); err != nil {
		t.Fatal(err)
	}
	if err := hub.library.PutTopic(library.Topic{File: "people.md", Title: "People", Content: "Ana owns billing."}); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(hubSkills, "review"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(hubSkills, "review", "SKILL.md"), []byte("---\nname: review\n---\n\nRead the diff first.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := hub.st.UpsertMCPServer(ctx, &core.MCPServer{Name: "search", Transport: "stdio", Command: "search-mcp", Env: map[string]string{"SEARCH_KEY": "hub-secret"}, Enabled: true}); err != nil {
		t.Fatal(err)
	}

	var before librarySyncView
	if code := node.call(t, http.MethodGet, "/api/v1/library/sync", token, nil, &before); code != http.StatusOK || before.Role != "standalone" || before.Following {
		t.Fatalf("before joining: code %d, %+v", code, before)
	}
	joinNode(t, hub, node, token)
	var status librarySyncView
	eventually(t, "the node to mirror the hub's library", func() bool {
		// A fresh value each time: a field the answer leaves out would
		// otherwise keep what an earlier answer set.
		status = librarySyncView{}
		node.call(t, http.MethodPost, "/api/v1/library/sync", token, nil, &status)
		return status.Following && status.Error == ""
	})
	if status.Role != "node" || len(status.Conflicts) != 0 || len(status.NeedsCredentials["search"]) != 1 {
		t.Fatalf("status = %+v", status)
	}
	if instructions, _ := node.library.Instructions(); instructions != "Never push to main.\n" {
		t.Errorf("the node's instructions = %q", instructions)
	}
	if topics, _ := node.library.Topics(); len(topics) != 1 || topics[0].File != "people.md" {
		t.Errorf("the node's topics = %+v", topics)
	}
	if data, _ := os.ReadFile(filepath.Join(nodeSkills, "review", "SKILL.md")); !strings.Contains(string(data), "Read the diff first.") {
		t.Errorf("the node's skill = %q", data)
	}
	servers, _ := node.st.ListMCPServers(ctx)
	if len(servers) != 1 || servers[0].Name != "search" || len(servers[0].Env) != 0 || servers[0].Enabled {
		t.Errorf("the node's servers = %+v", servers)
	}

	// The node's own routes refuse to change a library that is its hub's.
	var view libraryView
	if code := node.call(t, http.MethodGet, "/api/v1/library", token, nil, &view); code != http.StatusOK || !view.Following {
		t.Fatalf("library view: code %d, following %v", code, view.Following)
	}
	for path, body := range map[string]any{
		"/api/v1/library/instructions": map[string]any{"instructions": "mine"},
		"/api/v1/library/memory":       map[string]any{"file": "x.md", "content": "x"},
	} {
		if code := node.call(t, http.MethodPut, path, token, body, nil); code != http.StatusConflict {
			t.Errorf("PUT %s on a following machine = %d", path, code)
		}
	}
	if code := node.call(t, http.MethodPost, "/api/v1/library/import", token, map[string]any{"ids": []string{"x"}}, nil); code != http.StatusConflict {
		t.Errorf("import on a following machine = %d", code)
	}

	// The hub says what it is, and still changes its own library.
	var hubStatus librarySyncView
	if code := hub.call(t, http.MethodGet, "/api/v1/library/sync", "", nil, &hubStatus); code != http.StatusOK || hubStatus.Role != "hub" || hubStatus.Following {
		t.Fatalf("hub status: code %d, %+v", code, hubStatus)
	}
	if code := hub.call(t, http.MethodPut, "/api/v1/library/instructions", "", map[string]any{"instructions": "Ask first."}, nil); code != http.StatusOK {
		t.Fatalf("the hub cannot change its own library: %d", code)
	}
	status = librarySyncView{}
	node.call(t, http.MethodPost, "/api/v1/library/sync", token, nil, &status)
	if instructions, _ := node.library.Instructions(); status.Error != "" || instructions != "Ask first.\n" {
		t.Errorf("the hub's change did not arrive: %q", instructions)
	}
}

// The hub gives its library only to its administrators' machines, and only
// over a link.
func TestTheHubSharesItsLibraryOnlyWithAdministratorsMachines(t *testing.T) {
	s, st := newTestServer(t)
	root := t.TempDir()
	s.library = library.New(filepath.Join(root, "library"), skills.New(filepath.Join(root, "skills")), mcp.New(st), library.Scanner{Home: root})
	ctx := context.Background()
	ask := func(deviceID string) int {
		request := httptest.NewRequest(http.MethodGet, libraryUplinkPath, nil)
		if deviceID != "" {
			request = request.WithContext(linkpkg.WithDeviceID(request.Context(), deviceID))
		}
		recorder := httptest.NewRecorder()
		s.handleUplinkLibrary(recorder, request)
		return recorder.Code
	}
	if code := ask(""); code != http.StatusUnauthorized {
		t.Errorf("without a link = %d", code)
	}
	if role := s.librarySyncStatus(ctx, library.SyncStatus{}).Role; role != "standalone" {
		t.Errorf("a machine with no hub and no linked machines is %q", role)
	}
	if code := ask("dev_unknown"); code != http.StatusUnauthorized {
		t.Errorf("an unknown device = %d", code)
	}
	device := func(name, owner string) string {
		t.Helper()
		code, err := st.CreateDevicePairingCode(ctx, name)
		if err != nil {
			t.Fatal(err)
		}
		paired, _, err := st.RedeemDevicePairingCode(ctx, code.Code, core.DeviceInfo{Name: name})
		if err != nil {
			t.Fatal(err)
		}
		if owner != "" {
			if err := st.SetDeviceOwner(ctx, paired.ID, owner); err != nil {
				t.Fatal(err)
			}
		}
		return paired.ID
	}
	account := func(login, role string) string {
		t.Helper()
		created, err := st.CreateAccount(ctx, store.NewAccount{Login: login, Role: role, Password: "test-only-password"})
		if err != nil {
			t.Fatal(err)
		}
		return created.ID
	}
	admin, member := account("ana", core.AccountRoleAdmin), account("bob", core.AccountRoleMember)
	for name, tc := range map[string]struct {
		owner string
		want  int
	}{
		"paired by the hub's own administrator": {"", http.StatusOK},
		"an administrator's machine":            {admin, http.StatusOK},
		"a member's machine":                    {member, http.StatusForbidden},
	} {
		if code := ask(device(strings.ReplaceAll(name, " ", "-"), tc.owner)); code != tc.want {
			t.Errorf("%s = %d, want %d", name, code, tc.want)
		}
	}
	// Machines are paired with it, so it is their hub, standby or not.
	if role := s.librarySyncStatus(ctx, library.SyncStatus{}).Role; role != "hub" {
		t.Errorf("a machine with linked machines is %q", role)
	}
}
