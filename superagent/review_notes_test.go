package superagent

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wangning19940904/AgentMux/core"
)

func run(t *testing.T, dir string, args ...string) {
	t.Helper()
	command := exec.Command(args[0], args[1:]...)
	command.Dir = dir
	command.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("%v: %v\n%s", args, err, output)
	}
}

// workTree makes a repository with a main checkout and a worker's worktree
// on its own branch, with one commit and some uncommitted work.
func workTree(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	main := filepath.Join(root, "repo")
	if err := os.MkdirAll(main, 0o755); err != nil {
		t.Fatal(err)
	}
	run(t, main, "git", "init", "-q", "-b", "main")
	write := func(dir, name, text string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(main, "calc.go", "package calc\n\nfunc Add(a, b int) int {\n\treturn a + b\n}\n")
	run(t, main, "git", "add", ".")
	run(t, main, "git", "commit", "-q", "-m", "base")
	work := filepath.Join(root, "work")
	run(t, main, "git", "worktree", "add", "-q", "-b", "ticket", work)
	write(work, "calc.go", "package calc\n\nfunc Add(a, b int) int {\n\treturn a - b\n}\n")
	run(t, work, "git", "commit", "-q", "-am", "work")
	write(work, "calc.go", "package calc\n\nfunc Add(a, b int) int {\n\treturn a - b\n}\n\nfunc Sub(a, b int) int { return a + b }\n")
	write(work, "notes.txt", "todo\n")
	return work
}

func TestParseUnifiedDiff(t *testing.T) {
	patch := "diff --git a/x.go b/x.go\nindex 1..2 100644\n--- a/x.go\n+++ b/x.go\n@@ -2,3 +2,3 @@ func\n one\n-two\n+TWO\n three\ndiff --git a/new.txt b/new.txt\nnew file mode 100644\n--- /dev/null\n+++ b/new.txt\n@@ -0,0 +1 @@\n+hello\n"
	files := parseUnifiedDiff(patch)
	if len(files) != 2 || files[0].Path != "x.go" || files[1].Path != "new.txt" || files[1].Status != "added" {
		t.Fatalf("files = %+v", files)
	}
	lines := files[0].Hunks[0].Lines
	if lines[0] != (DiffLine{Kind: "context", Old: 2, New: 2, Text: "one"}) || lines[1] != (DiffLine{Kind: "del", Old: 3, Text: "two"}) ||
		lines[2] != (DiffLine{Kind: "add", New: 3, Text: "TWO"}) || lines[3] != (DiffLine{Kind: "context", Old: 4, New: 4, Text: "three"}) {
		t.Fatalf("lines = %+v", lines)
	}
	if files[1].Hunks[0].Lines[0] != (DiffLine{Kind: "add", New: 1, Text: "hello"}) {
		t.Fatalf("new file = %+v", files[1].Hunks)
	}
}

func TestTicketDiffShowsCommittedAndUncommittedWork(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	work := workTree(t)
	ticket := core.SuperAgentTicket{ID: "tkt_d", SuperAgentID: h.agent.ID, Status: core.SuperAgentTicketReady, Worker: core.SuperAgentWorker{ID: "local", AgentID: "coder"},
		Workspace: &core.SuperAgentTicketWorkspace{Dir: work}}
	if err := h.store.UpsertSuperAgentTicket(ctx, ticket); err != nil {
		t.Fatal(err)
	}
	diff, err := h.service.TicketDiff(ctx, "tkt_d")
	if err != nil || diff.Unavailable != "" {
		t.Fatalf("diff = %+v, %v", diff, err)
	}
	var paths []string
	for _, file := range diff.Files {
		paths = append(paths, file.Path+":"+file.Status)
	}
	if strings.Join(paths, ",") != "calc.go:modified,notes.txt:added" {
		t.Fatalf("files = %q", paths)
	}
	text := ""
	for _, line := range diff.Files[0].Hunks[0].Lines {
		text += line.Kind + " " + line.Text + "\n"
	}
	if !strings.Contains(text, "del \treturn a + b\nadd \treturn a - b\n") || !strings.Contains(text, "add func Sub(a, b int) int { return a + b }") {
		t.Fatalf("calc.go against the main checkout, with what is not committed:\n%s", text)
	}

	remote := core.SuperAgentTicket{ID: "tkt_r", SuperAgentID: h.agent.ID, Worker: core.SuperAgentWorker{ID: "remote", HostID: "host-1"}}
	_ = h.store.UpsertSuperAgentTicket(ctx, remote)
	if diff, err := h.service.TicketDiff(ctx, "tkt_r"); err != nil || !strings.Contains(diff.Unavailable, "another machine") {
		t.Fatalf("remote = %+v, %v", diff, err)
	}
	if _, err := h.service.TicketDiff(ctx, "tkt_missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing: %v", err)
	}
}

func TestReviewNotesReachTheWorkerAsAPersonsReworkRound(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	work := workTree(t)
	h.ingest("alice", "github:o/r#1", "fix it", true)
	h.settle()
	ticket := h.store.allTickets()[0]
	if err := h.service.mutateTicket(ctx, ticket.ID, func(current *core.SuperAgentTicket) error {
		current.Workspace = &core.SuperAgentTicketWorkspace{Dir: work}
		current.ReworkRounds = maxReworkRounds
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	notes := []core.SuperAgentReviewNote{
		{File: "calc.go", Line: 4, Code: "whatever the browser showed", Text: "Add must add; this subtracts."},
		{File: "calc.go", Line: 7, Side: "new", Text: "Sub adds. Swap it.\nAnd add a test."},
	}
	saved, err := h.service.SendReviewNotes(ctx, ticket.ID, notes, "Two bugs in the arithmetic.", "Wang Ning")
	if err != nil {
		t.Fatal(err)
	}
	if saved.ReworkRounds != maxReworkRounds || saved.Status != core.SuperAgentTicketQueued {
		t.Fatalf("a person's round must not count: %+v", saved)
	}
	review := saved.Reviews[len(saved.Reviews)-1]
	if review.By != "Wang Ning" || review.Verdict != core.SuperAgentReviewRework || len(review.Notes) != 2 || review.Notes[0].Code != "\treturn a - b" {
		t.Fatalf("review = %+v", review)
	}
	if got := reviewSummary(saved); !strings.Contains(got, "rework notes from Wang Ning on 2 lines") {
		t.Fatalf("summary = %q", got)
	}
	h.settle()
	calls := h.workerCalls()
	input := calls[len(calls)-1].input
	for _, want := range []string{"REVIEW NOTES from Wang Ning", "does not count against its rework rounds", "Two bugs in the arithmetic.", "1. calc.go:4\n   > \treturn a - b\n   Add must add; this subtracts.", "2. calc.go:7\n   > func Sub(a, b int) int { return a + b }\n   Sub adds. Swap it.\n   And add a test."} {
		if !strings.Contains(input, want) {
			t.Fatalf("the worker's input lacks %q:\n%s", want, input)
		}
	}

	for name, bad := range map[string][]core.SuperAgentReviewNote{
		"no file": {{Line: 1, Text: "x"}},
		"no line": {{File: "a", Text: "x"}},
		"empty":   {{File: "a", Line: 1}},
		"side":    {{File: "a", Line: 1, Text: "x", Side: "left"}},
	} {
		if _, err := h.service.SendReviewNotes(ctx, ticket.ID, bad, "", "x"); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	if _, err := h.service.SendReviewNotes(ctx, ticket.ID, nil, "", "x"); err == nil {
		t.Error("an empty batch was accepted")
	}
	_ = h.service.StopTicket(ctx, ticket.ID)
	if _, err := h.service.SendReviewNotes(ctx, ticket.ID, notes, "", "x"); !errors.Is(err, ErrConflict) {
		t.Fatalf("notes to a stopped ticket: %v", err)
	}
}
