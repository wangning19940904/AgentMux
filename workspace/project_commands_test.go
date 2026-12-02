package workspace

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/wangning19940904/AgentMux/core"
)

// fakeApprovals approves the commands in it, for the repository of the test.
type fakeApprovals struct {
	mu       sync.Mutex
	approved map[string]bool // repository + "\x00" + digest
	err      error
}

func (a *fakeApprovals) approve(t *testing.T, checkout string, commands ...string) {
	t.Helper()
	repository, _, err := RepositoryOf(context.Background(), checkout)
	if err != nil {
		t.Fatal(err)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.approved == nil {
		a.approved = map[string]bool{}
	}
	for _, command := range commands {
		a.approved[repository+"\x00"+CommandDigest(command)] = true
	}
}

func (a *fakeApprovals) WorktreeCommandApproved(_ context.Context, repository, digest string) (bool, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.approved[repository+"\x00"+digest], a.err
}

func writeProjectFile(t *testing.T, checkout, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(checkout, ProjectFileName), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// conversation is the options of one channel conversation's worktree.
func conversation(repo, key string) core.WorkspaceInitOptions {
	return core.WorkspaceInitOptions{
		AgentID: "agent", RuntimeID: "codex", WorkDir: repo, WorkspaceMode: "worktree",
		ConversationScope: "channel:test", ConversationKey: key,
	}
}

func initialize(t *testing.T, initializer *Initializer, opts core.WorkspaceInitOptions) *core.WorkspaceInitResult {
	t.Helper()
	res, err := initializer.InitializeWorkspace(context.Background(), opts)
	if err != nil {
		t.Fatalf("a setup never fails the turn: %v", err)
	}
	return res
}

func countLines(t *testing.T, path string) int {
	t.Helper()
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return 0
	}
	if err != nil {
		t.Fatal(err)
	}
	return strings.Count(string(data), "\n")
}

func TestApprovedSetupRunsOnceWhenTheWorktreeIsCreated(t *testing.T) {
	repo := initGitRepository(t)
	counter := filepath.Join(t.TempDir(), "count")
	command := `sh -c 'echo "$AGENTMUX_PROJECT_COMMAND $AGENTMUX_WORKTREE_BRANCH" >> "$SETUP_COUNTER"; echo installed'`
	writeProjectFile(t, repo, `{"setup": [`+jsonString(command)+`]}`)
	t.Setenv("SETUP_COUNTER", counter)
	approvals := &fakeApprovals{}
	approvals.approve(t, repo, command)
	initializer := &Initializer{Approvals: approvals}

	res := initialize(t, initializer, conversation(repo, "chat:one"))
	if len(res.Warnings) != 0 {
		t.Fatalf("warnings = %q", res.Warnings)
	}
	record, ok := ReadSetupRecord(res.WorkDir)
	if !ok || record.Status != CommandsOK || len(record.Steps) != 1 || !strings.Contains(record.Steps[0].Output, "installed") {
		t.Fatalf("record = %+v", record)
	}
	if code := record.Steps[0].ExitCode; code == nil || *code != 0 {
		t.Fatalf("exit code = %v", code)
	}
	// Later turns of the same conversation find the worktree and run nothing.
	initialize(t, initializer, conversation(repo, "chat:one"))
	initialize(t, initializer, conversation(repo, "chat:one"))
	if got := countLines(t, counter); got != 1 {
		t.Fatalf("setup ran %d times, want once", got)
	}
	data, _ := os.ReadFile(counter)
	if !strings.HasPrefix(string(data), "setup agentmux/one-") {
		t.Fatalf("the command sees its kind and branch: %q", data)
	}
	// Another conversation gets a worktree of its own, set up once too.
	initialize(t, initializer, conversation(repo, "chat:two"))
	if got := countLines(t, counter); got != 2 {
		t.Fatalf("setup ran %d times for two worktrees", got)
	}
}

func TestUnapprovedAndChangedSetupIsSkippedWithANote(t *testing.T) {
	repo := initGitRepository(t)
	counter := filepath.Join(t.TempDir(), "count")
	t.Setenv("SETUP_COUNTER", counter)
	approved := `sh -c 'echo ran >> "$SETUP_COUNTER"'`
	approvals := &fakeApprovals{}
	approvals.approve(t, repo, approved)
	initializer := &Initializer{Approvals: approvals}

	for name, command := range map[string]string{
		"unapproved": `sh -c 'echo other >> "$SETUP_COUNTER"'`,
		// One changed character is a new command.
		"changed": `sh -c 'echo ran  >> "$SETUP_COUNTER"'`,
	} {
		t.Run(name, func(t *testing.T) {
			writeProjectFile(t, repo, `{"setup": [`+jsonString(approved)+`, `+jsonString(command)+`]}`)
			res := initialize(t, initializer, conversation(repo, "chat:"+name))
			if len(res.Warnings) != 1 || !strings.Contains(res.Warnings[0], "not_approved") || !strings.Contains(res.Warnings[0], "amux worktrees approve") {
				t.Fatalf("warnings = %q", res.Warnings)
			}
			record, ok := ReadSetupRecord(res.WorkDir)
			if !ok || record.Status != CommandsNotApproved {
				t.Fatalf("record = %+v", record)
			}
			// Nothing runs, not even the approved command before it.
			if record.Steps[0].Status != CommandNotRun || !record.Steps[0].Approved || record.Steps[1].Status != CommandsNotApproved || record.Steps[1].Approved {
				t.Fatalf("steps = %+v", record.Steps)
			}
			if got := countLines(t, counter); got != 0 {
				t.Fatalf("an unapproved setup ran %d commands", got)
			}
		})
	}

	// Without any approvals source nothing is approved.
	writeProjectFile(t, repo, `{"setup": `+jsonString(approved)+`}`)
	res := initialize(t, &Initializer{}, conversation(repo, "chat:no-store"))
	if record, _ := ReadSetupRecord(res.WorkDir); record.Status != CommandsNotApproved {
		t.Fatalf("record = %+v", record)
	}
	// An approval that cannot be read is not one.
	failing := &fakeApprovals{err: errors.New("database down")}
	failing.approve(t, repo, approved)
	res = initialize(t, &Initializer{Approvals: failing}, conversation(repo, "chat:store-down"))
	if record, _ := ReadSetupRecord(res.WorkDir); record.Status != CommandsNotApproved || !strings.Contains(record.Steps[0].Error, "database down") {
		t.Fatalf("record = %+v", record)
	}
	if got := countLines(t, counter); got != 0 {
		t.Fatalf("ran %d commands", got)
	}
}

func TestFailedAndTimedOutSetupIsReportedWithoutFailingTheTurn(t *testing.T) {
	repo := initGitRepository(t)
	failing := `sh -c 'echo broken >&2; exit 3'`
	after := `sh -c 'echo never > "$AGENTMUX_WORKTREE/after"'`
	slow := "sleep 30"
	approvals := &fakeApprovals{}
	approvals.approve(t, repo, failing, after, slow)
	initializer := &Initializer{Approvals: approvals}

	writeProjectFile(t, repo, `{"setup": [`+jsonString(failing)+`, `+jsonString(after)+`]}`)
	res := initialize(t, initializer, conversation(repo, "chat:fails"))
	record, _ := ReadSetupRecord(res.WorkDir)
	if record.Status != CommandsFailed || record.Steps[0].ExitCode == nil || *record.Steps[0].ExitCode != 3 ||
		!strings.Contains(record.Steps[0].Output, "broken") || record.Steps[1].Status != CommandNotRun {
		t.Fatalf("record = %+v", record)
	}
	if _, err := os.Stat(filepath.Join(res.WorkDir, "after")); !os.IsNotExist(err) {
		t.Fatal("a command after a failed one ran")
	}
	if len(res.Warnings) != 1 || !strings.Contains(res.Warnings[0], "failed") {
		t.Fatalf("warnings = %q", res.Warnings)
	}
	assertDir(t, res.WorkDir)

	writeProjectFile(t, repo, `{"setup": `+jsonString(slow)+`, "timeout": "1s"}`)
	started := time.Now()
	res = initialize(t, initializer, conversation(repo, "chat:slow"))
	if elapsed := time.Since(started); elapsed > 15*time.Second {
		t.Fatalf("the timeout stopped the command only after %s", elapsed)
	}
	record, _ = ReadSetupRecord(res.WorkDir)
	if record.Status != CommandsTimedOut || record.Steps[0].Status != CommandsTimedOut || !strings.Contains(record.Note, "1s") {
		t.Fatalf("record = %+v", record)
	}
	if len(res.Warnings) != 1 || !strings.Contains(res.Warnings[0], "timed_out") {
		t.Fatalf("warnings = %q", res.Warnings)
	}
	// The agent's own files were still written after the setup.
	assertFile(t, filepath.Join(res.WorkDir, "AGENTS.md"))
}

func TestSetupIsReadFromTheBaseCheckout(t *testing.T) {
	repo := initGitRepository(t)
	fromCommit := `sh -c 'echo commit > "$AGENTMUX_WORKTREE/ran"'`
	fromBase := `sh -c 'echo base > "$AGENTMUX_WORKTREE/ran"'`
	// The commit the worktree checks out holds one setup; the base checkout,
	// where a person edits, holds another. Both are approved.
	writeProjectFile(t, repo, `{"setup": `+jsonString(fromCommit)+`}`)
	gitRun(t, repo, "add", ProjectFileName)
	gitRun(t, repo, "commit", "-q", "-m", "project file")
	writeProjectFile(t, repo, `{"setup": `+jsonString(fromBase)+`}`)
	approvals := &fakeApprovals{}
	approvals.approve(t, repo, fromCommit, fromBase)

	res := initialize(t, &Initializer{Approvals: approvals}, conversation(repo, "chat:base"))
	data, err := os.ReadFile(filepath.Join(res.WorkDir, "ran"))
	if err != nil || strings.TrimSpace(string(data)) != "base" {
		t.Fatalf("ran = %q, %v", data, err)
	}
	record, _ := ReadSetupRecord(res.WorkDir)
	if !samePath(record.ProjectFile, filepath.Join(repo, ProjectFileName)) {
		t.Fatalf("project file = %s", record.ProjectFile)
	}
}

func TestInvalidProjectFileRunsNothing(t *testing.T) {
	repo := initGitRepository(t)
	command := `sh -c 'echo ran > "$AGENTMUX_WORKTREE/ran"'`
	writeProjectFile(t, repo, `{"setup": `+jsonString(command)+`, "postCreate": "make"}`)
	approvals := &fakeApprovals{}
	approvals.approve(t, repo, command)

	res := initialize(t, &Initializer{Approvals: approvals}, conversation(repo, "chat:invalid"))
	record, _ := ReadSetupRecord(res.WorkDir)
	if record.Status != CommandsInvalidFile || !strings.Contains(record.Note, `unknown key "postCreate"`) {
		t.Fatalf("record = %+v", record)
	}
	if _, err := os.Stat(filepath.Join(res.WorkDir, "ran")); !os.IsNotExist(err) {
		t.Fatal("a command of an invalid file ran")
	}
	if len(res.Warnings) != 1 || !strings.Contains(res.Warnings[0], "postCreate") {
		t.Fatalf("warnings = %q", res.Warnings)
	}
}

func TestNoProjectFileRecordsNothing(t *testing.T) {
	repo := initGitRepository(t)
	res := initialize(t, &Initializer{Approvals: &fakeApprovals{}}, conversation(repo, "chat:plain"))
	if _, ok := ReadSetupRecord(res.WorkDir); ok || len(res.Warnings) != 0 {
		t.Fatalf("warnings = %q", res.Warnings)
	}
}

func TestApprovedTeardownRunsBeforeRemoval(t *testing.T) {
	repo := initGitRepository(t)
	outside := filepath.Join(t.TempDir(), "teardown")
	t.Setenv("TEARDOWN_MARK", outside)
	teardown := `sh -c 'test -d "$AGENTMUX_WORKTREE" && echo "$AGENTMUX_PROJECT_COMMAND" > "$TEARDOWN_MARK" && echo stopped'`
	writeProjectFile(t, repo, `{"teardown": `+jsonString(teardown)+`}`)
	approvals := &fakeApprovals{}
	approvals.approve(t, repo, teardown)
	res := initialize(t, &Initializer{Approvals: approvals}, conversation(repo, "chat:teardown"))
	branch := gitRun(t, res.WorkDir, "branch", "--show-current")

	removal, err := RemoveCleanWorktreeWith(context.Background(), res.WorkDir, time.Now(), RemovalOptions{Teardown: approvals})
	if err != nil || !removal.Removed {
		t.Fatalf("removal = %+v, %v", removal, err)
	}
	data, err := os.ReadFile(outside)
	if err != nil || strings.TrimSpace(string(data)) != "teardown" {
		t.Fatalf("teardown mark = %q, %v", data, err)
	}
	note, ok := ReadRemovedWorktree(res.WorkDir)
	if !ok || note.Branch != branch || note.Teardown == nil || note.Teardown.Status != CommandsOK || !strings.Contains(note.Teardown.Steps[0].Output, "stopped") {
		t.Fatalf("note = %+v", note)
	}

	// An unapproved teardown does not run; the worktree still goes, and the
	// note says why nothing ran.
	if err := os.Remove(outside); err != nil {
		t.Fatal(err)
	}
	res = initialize(t, &Initializer{Approvals: approvals}, conversation(repo, "chat:unapproved-teardown"))
	removal, err = RemoveCleanWorktreeWith(context.Background(), res.WorkDir, time.Now(), RemovalOptions{Teardown: &fakeApprovals{}})
	if err != nil || !removal.Removed || removal.Note.Teardown == nil || removal.Note.Teardown.Status != CommandsNotApproved {
		t.Fatalf("removal = %+v, %v", removal, err)
	}
	if _, err := os.Stat(outside); !os.IsNotExist(err) {
		t.Fatal("an unapproved teardown ran")
	}
}

func jsonString(text string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range text {
		switch r {
		case '"', '\\':
			b.WriteByte('\\')
		}
		b.WriteRune(r)
	}
	b.WriteByte('"')
	return b.String()
}

func TestTicketWorktreeTeardownReadsTheMainCheckout(t *testing.T) {
	repo := initGitRepository(t)
	teardown := `sh -c 'echo "$AGENTMUX_REPOSITORY" > "$AGENTMUX_WORKTREE.teardown"'`
	writeProjectFile(t, repo, `{"teardown": `+jsonString(teardown)+`}`)
	approvals := &fakeApprovals{}
	approvals.approve(t, repo, teardown)
	_, res := placedWorktree(t, repo, "ticket-teardown")

	removal, err := RemoveCleanWorktreeWith(context.Background(), res.WorkDir, time.Now(), RemovalOptions{Teardown: approvals})
	if err != nil || !removal.Removed || removal.Note.Teardown == nil || removal.Note.Teardown.Status != CommandsOK {
		t.Fatalf("removal = %+v, %v", removal, err)
	}
	data, err := os.ReadFile(res.WorkDir + ".teardown")
	if err != nil || !samePath(strings.TrimSpace(string(data)), repo) {
		t.Fatalf("teardown read the file from %q, %v; want %s", data, err, repo)
	}
}

func TestDeferredSetupRunsInTheBackgroundUntilItIsDone(t *testing.T) {
	repo := initGitRepository(t)
	gate := filepath.Join(t.TempDir(), "gate")
	t.Setenv("SETUP_GATE", gate)
	command := `sh -c 'while [ ! -e "$SETUP_GATE" ]; do sleep 0.05; done; echo ready > "$AGENTMUX_WORKTREE/ready"'`
	writeProjectFile(t, repo, `{"setup": `+jsonString(command)+`, "timeout": "30s"}`)
	approvals := &fakeApprovals{}
	approvals.approve(t, repo, command)
	initializer := &Initializer{Approvals: approvals}

	opts := conversation(repo, "chat:deferred")
	opts.DeferSetup = true
	res := initialize(t, initializer, opts)
	// InitializeWorkspace returned with the setup still held at its gate.
	if _, err := os.Stat(filepath.Join(res.WorkDir, "ready")); !os.IsNotExist(err) {
		t.Fatal("the setup finished before the gate opened")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	if err := initializer.WaitWorkspaceSetup(ctx, res.WorkDir); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("wait = %v, want the setup still running", err)
	}
	// The next turn of the same conversation finds the worktree, starts no
	// second setup, and waits for the first.
	again := initialize(t, initializer, opts)
	if again.WorkDir != res.WorkDir {
		t.Fatalf("work dir = %s, want %s", again.WorkDir, res.WorkDir)
	}
	// Other conversations are not held up.
	other := conversation(repo, "chat:other")
	other.DeferSetup = true
	otherRes := initialize(t, initializer, other)
	t.Cleanup(func() { _ = initializer.WaitWorkspaceSetup(context.Background(), otherRes.WorkDir) })

	if err := os.WriteFile(gate, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := initializer.WaitWorkspaceSetup(context.Background(), res.WorkDir); err != nil {
		t.Fatal(err)
	}
	assertFile(t, filepath.Join(res.WorkDir, "ready"))
	record, ok := ReadSetupRecord(res.WorkDir)
	if !ok || record.Status != CommandsOK {
		t.Fatalf("record = %+v", record)
	}
	// Nothing is running now, so waiting returns at once.
	if err := initializer.WaitWorkspaceSetup(context.Background(), filepath.Join(repo, "nowhere")); err != nil {
		t.Fatal(err)
	}
}
