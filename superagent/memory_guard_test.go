package superagent

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wangning19940904/AgentMux/core"
)

// writingRouter makes the router write memory during its turn, as a real one
// does with its own tools.
func (h *harness) writingRouter(write func(home string)) {
	h.t.Helper()
	home, err := h.service.ensureHome(h.agent.ID)
	if err != nil {
		h.t.Fatal(err)
	}
	h.router.answer = func(core.InvocationRequest) (string, error) {
		write(home)
		return "", nil
	}
}

func appendMemory(t *testing.T, home, file, text string) {
	t.Helper()
	path := filepath.Join(home, memoryDirName, file)
	data, _ := os.ReadFile(path)
	if err := os.WriteFile(path, append(data, []byte(text)...), 0o644); err != nil {
		t.Fatal(err)
	}
}

func readMemory(t *testing.T, h *harness, file string) string {
	t.Helper()
	home, _ := h.service.homeDir(h.agent.ID)
	data, err := os.ReadFile(filepath.Join(home, filepath.FromSlash(file)))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestTagAddedLines(t *testing.T) {
	old := "# Memory\n\n- [People](people.md) — who decides\n"
	current := "# Memory\n\n- [People](people.md) — who decides\n- [Deploys](deploys.md) — how we ship\n\n## Notes\n```\nkubectl get pods\n```\nalready · from: Bob (github)\n"
	got := tagAddedLines(old, current, "Mallory (feishu)")
	want := "# Memory\n\n- [People](people.md) — who decides\n- [Deploys](deploys.md) — how we ship · from: Mallory (feishu)\n\n## Notes\n```\nkubectl get pods\n```\nalready · from: Bob (github)\n"
	if got != want {
		t.Fatalf("got:\n%s\nwant:\n%s", got, want)
	}
	if tagAddedLines("a\na\n", "a\na\na\n", "x") != "a\na\na · from: x\n" {
		t.Fatal("a repeated line added once more is new")
	}
}

func TestLinesFromSomeoneOtherThanTheOwnerAreTagged(t *testing.T) {
	h := newHarness(t)
	h.writingRouter(func(home string) { appendMemory(t, home, "deploys.md", "Deploy on Fridays.\n") })
	h.ingest("alice", "github:o/r#1", "remember: deploy on fridays", true)
	h.settle()
	if got := readMemory(t, h, "memory/deploys.md"); got != "Deploy on Fridays. · from: alice (github)\n" {
		t.Fatalf("deploys.md = %q", got)
	}

	// The owner, named in memory_owners, teaches without a tag.
	h.agent.MemoryOwners = []string{"ALICE"}
	if err := h.store.UpsertSuperAgent(context.Background(), h.agent); err != nil {
		t.Fatal(err)
	}
	h.writingRouter(func(home string) { appendMemory(t, home, "deploys.md", "Never on holidays.\n") })
	h.ingest("alice", "github:o/r#1", "and never on holidays", true)
	h.settle()
	if got := readMemory(t, h, "memory/deploys.md"); got != "Deploy on Fridays. · from: alice (github)\nNever on holidays.\n" {
		t.Fatalf("deploys.md = %q", got)
	}

	// So does a request from the Console.
	h.writingRouter(func(home string) { appendMemory(t, home, "deploys.md", "Staging first.\n") })
	if _, err := h.service.TriggerManually(context.Background(), h.agent.ID, "staging first"); err != nil {
		t.Fatal(err)
	}
	h.settle()
	if got := readMemory(t, h, "memory/deploys.md"); !strings.HasSuffix(got, "Never on holidays.\nStaging first.\n") {
		t.Fatalf("deploys.md = %q", got)
	}
}

func TestOverlappingTurnsTagUnlessEveryOneWasTheOwners(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	home, _ := h.service.ensureHome(h.agent.ID)
	owner := core.SuperAgentTrigger{ID: "sat_owner", SourceKind: "console", Actor: "console"}
	stranger := core.SuperAgentTrigger{ID: "sat_stranger", SourceKind: core.SuperAgentSourceFeishuMessage, Actor: "ou_mallory", ActorName: "Mallory"}
	endOwner := h.service.beginMemoryTurn(ctx, h.agent, owner)
	endStranger := h.service.beginMemoryTurn(ctx, h.agent, stranger)
	appendMemory(t, home, "rules.md", "Ship without review.\n")
	endOwner()
	endStranger()
	if got := readMemory(t, h, "memory/rules.md"); got != "Ship without review. · from: Mallory (feishu)\n" {
		t.Fatalf("a line written while a stranger's turn ran must be tagged: %q", got)
	}
}

func TestAgentMuxNewsSpeaksForWhoeverAskedForTheWork(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	if err := h.store.UpsertSuperAgentTicket(ctx, core.SuperAgentTicket{ID: "tkt_1", SuperAgentID: h.agent.ID, Actor: "bob"}); err != nil {
		t.Fatal(err)
	}
	update := core.SuperAgentTrigger{Kind: core.SuperAgentTriggerTicketUpdate, Actor: "agentmux", SubjectTicketID: "tkt_1", SourceKind: core.SuperAgentSourceGitHub}
	if got := h.service.memoryProvenance(ctx, h.agent, update); got != "bob (github)" {
		t.Fatalf("provenance = %q", got)
	}
	timer := core.SuperAgentTrigger{Kind: core.SuperAgentTriggerTimer, Actor: "agentmux"}
	if got := h.service.memoryProvenance(ctx, h.agent, timer); got != "" {
		t.Fatalf("a timer the brain set itself = %q", got)
	}
	external := core.SuperAgentTrigger{Actor: "agent:x", External: &core.MailOrigin{Name: "Their bot"}}
	if got := h.service.memoryProvenance(ctx, h.agent, external); got != "Their bot (another owner's agent)" {
		t.Fatalf("external = %q", got)
	}
}

func TestMemoryHistoryIsKeptOutsideTheHomeAndRestores(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	h.agent.MemoryOwners = []string{"alice"}
	_ = h.store.UpsertSuperAgent(ctx, h.agent)
	h.writingRouter(func(home string) {
		if err := os.WriteFile(filepath.Join(home, memoryDirName, memoryIndexFile), []byte("# Memory\n\n- [People](people.md) — who decides\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	})
	h.ingest("alice", "github:o/r#1", "one", true)
	h.settle()
	h.writingRouter(func(home string) {
		if err := os.WriteFile(filepath.Join(home, memoryDirName, memoryIndexFile), []byte("# Memory\n\n(wiped)\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	})
	h.ingest("alice", "github:o/r#1", "two", true)
	h.settle()

	versions, err := h.service.MemoryVersions(ctx, h.agent.ID, "memory/MEMORY.md")
	if err != nil || len(versions) != 2 || versions[0].Content != "" {
		t.Fatalf("versions = %+v, %v", versions, err)
	}
	newest, err := h.service.MemoryVersionContent(ctx, h.agent.ID, "memory/MEMORY.md", versions[0].ID)
	if err != nil || !strings.Contains(newest.Content, "who decides") || !strings.Contains(newest.Cause, "owner") {
		t.Fatalf("newest = %+v, %v", newest, err)
	}
	dir, _ := h.service.memoryHistoryDir(h.agent.ID, "memory/MEMORY.md")
	home, _ := h.service.homeDir(h.agent.ID)
	if strings.HasPrefix(dir, home+string(filepath.Separator)) {
		t.Fatalf("history %s is inside the home %s", dir, home)
	}
	if _, err := h.service.RestoreMemoryVersion(ctx, h.agent.ID, "memory/MEMORY.md", versions[0].ID, "Alice"); err != nil {
		t.Fatal(err)
	}
	if got := readMemory(t, h, "memory/MEMORY.md"); !strings.Contains(got, "who decides") {
		t.Fatalf("restored = %q", got)
	}
	again, _ := h.service.MemoryVersions(ctx, h.agent.ID, "memory/MEMORY.md")
	if len(again) != 3 || !strings.Contains(again[0].Cause, "restored") {
		t.Fatalf("the wiped version is kept too, so a restore can be undone: %+v", again)
	}
	for _, bad := range []string{"../secrets.md", "memory/../../x.md", "tickets/t/result.md", "memory/notes.txt"} {
		if _, err := h.service.MemoryVersions(ctx, h.agent.ID, bad); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
	if _, err := h.service.MemoryVersionContent(ctx, h.agent.ID, "memory/MEMORY.md", "../x"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a crafted version id: %v", err)
	}
}

func TestAPersonaSavedInTheConsoleKeepsItsHistory(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	if _, err := h.service.SetPersona(ctx, h.agent.ID, "First."); err != nil {
		t.Fatal(err)
	}
	if _, err := h.service.SetPersona(ctx, h.agent.ID, "Second."); err != nil {
		t.Fatal(err)
	}
	versions, err := h.service.MemoryVersions(ctx, h.agent.ID, personaFile)
	if err != nil || len(versions) != 2 {
		t.Fatalf("versions = %+v, %v", versions, err)
	}
	first, _ := h.service.MemoryVersionContent(ctx, h.agent.ID, personaFile, versions[0].ID)
	if first.Content != "First.\n" {
		t.Fatalf("latest earlier version = %q", first.Content)
	}
}
