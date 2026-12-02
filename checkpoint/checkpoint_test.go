package checkpoint

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/wangning19940904/AgentMux/core"
)

// isolateGit keeps the tests away from the machine's git configuration.
func isolateGit(t *testing.T) {
	t.Helper()
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_AUTHOR_NAME", "Test")
	t.Setenv("GIT_AUTHOR_EMAIL", "test@example.invalid")
	t.Setenv("GIT_COMMITTER_NAME", "Test")
	t.Setenv("GIT_COMMITTER_EMAIL", "test@example.invalid")
}

func gitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

func write(t *testing.T, dir, name, content string) {
	t.Helper()
	path := filepath.Join(dir, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, dir, name string) (string, bool) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(name)))
	if os.IsNotExist(err) {
		return "", false
	}
	if err != nil {
		t.Fatal(err)
	}
	return string(data), true
}

// newRepo makes a repository with one commit: a.txt, b.txt and a
// .gitignore that ignores *.log.
func newRepo(t *testing.T) string {
	t.Helper()
	isolateGit(t)
	dir := t.TempDir()
	gitIn(t, dir, "init", "-q", "-b", "main")
	write(t, dir, "a.txt", "a1\n")
	write(t, dir, "b.txt", "b1\n")
	write(t, dir, ".gitignore", "*.log\n")
	gitIn(t, dir, "add", "-A")
	gitIn(t, dir, "commit", "-q", "-m", "first")
	return dir
}

// worktreeWorkspace marks dir the way AgentMux marks a conversation
// worktree.
func worktreeWorkspace(t *testing.T, dir string) {
	t.Helper()
	write(t, dir, ".agentmux/workspace.json", `{"version":1,"workspace_mode":"worktree","conversation_key":"chat:x"}`)
}

type fakeConversations struct{ list []core.Conversation }

func (f *fakeConversations) ListConversations(_ context.Context, scope string, includeEnded bool) ([]core.Conversation, error) {
	var out []core.Conversation
	for _, c := range f.list {
		if (scope == "" || c.Scope == scope) && (includeEnded || c.EndedAt.IsZero()) {
			out = append(out, c)
		}
	}
	return out, nil
}

type fakeSettings map[string]string

func (f fakeSettings) GetSetting(_ context.Context, key string) (string, bool, error) {
	v, ok := f[key]
	return v, ok, nil
}

func (f fakeSettings) SetSetting(_ context.Context, key, value string) error {
	f[key] = value
	return nil
}

type fakeTickets map[string]*core.SuperAgentTicket

func (f fakeTickets) GetSuperAgentTicket(_ context.Context, id string) (*core.SuperAgentTicket, error) {
	return f[id], nil
}

func newService(t *testing.T, convs ...core.Conversation) (*Service, *fakeConversations) {
	t.Helper()
	store := &fakeConversations{list: convs}
	return New(Options{
		Conversations: store, Settings: fakeSettings{}, Tickets: fakeTickets{},
		RegistryPath: filepath.Join(t.TempDir(), "repositories.json"),
	}), store
}

// repoState is everything a capture must leave as it was.
type repoState struct {
	status, head, branch, stash, refs string
	index                             string
	indexTime                         time.Time
}

func stateOf(t *testing.T, dir string) repoState {
	t.Helper()
	index := filepath.Join(dir, ".git", "index")
	data, _ := os.ReadFile(index)
	sum := sha256.Sum256(data)
	info, _ := os.Stat(index)
	// GIT_OPTIONAL_LOCKS=0 keeps this status from refreshing the index
	// itself, which would hide what the capture did to it.
	statusCmd := exec.Command("git", "-C", dir, "status", "--porcelain=v2", "--branch", "--untracked-files=all")
	statusCmd.Env = append(os.Environ(), "GIT_OPTIONAL_LOCKS=0")
	status, err := statusCmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	st := repoState{
		status: strings.TrimSpace(string(status)),
		head:   gitIn(t, dir, "rev-parse", "HEAD"),
		branch: gitIn(t, dir, "branch", "-a", "-v"),
		stash:  gitIn(t, dir, "stash", "list"),
		refs:   gitIn(t, dir, "for-each-ref", "--format=%(refname) %(objectname)", "refs/heads", "refs/tags", "refs/stash"),
		index:  hex.EncodeToString(sum[:]),
	}
	if info != nil {
		st.indexTime = info.ModTime()
	}
	return st
}

func treeFiles(t *testing.T, dir, tree string) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, name := range strings.Split(gitIn(t, dir, "ls-tree", "-r", "--name-only", "-z", tree), "\x00") {
		if name != "" {
			out[name] = gitIn(t, dir, "cat-file", "-p", tree+":"+name)
		}
	}
	return out
}

func TestCaptureTakesWorkingTreeAndTouchesNothingElse(t *testing.T) {
	dir := newRepo(t)
	write(t, dir, "stashed.txt", "x\n")
	gitIn(t, dir, "stash", "push", "-q", "-u", "-m", "user stash")
	write(t, dir, "a.txt", "a2\n")     // tracked, modified
	write(t, dir, "staged.txt", "s\n") // staged new file
	gitIn(t, dir, "add", "staged.txt")
	if err := os.Remove(filepath.Join(dir, "b.txt")); err != nil { // tracked, deleted
		t.Fatal(err)
	}
	write(t, dir, "new/c.txt", "c\n") // untracked
	write(t, dir, "debug.log", "log") // ignored
	before := stateOf(t, dir)

	svc, _ := newService(t)
	c, created, err := svc.Capture(context.Background(), "conv-1", dir)
	if err != nil || !created {
		t.Fatalf("capture: %v created=%v", err, created)
	}
	after := stateOf(t, dir)
	if before != after {
		t.Fatalf("capture changed the checkout:\nbefore %+v\nafter  %+v", before, after)
	}
	if c.Ref != RefPrefix+"conv-1/000001" || c.Number != 1 || c.Kind != KindTurn {
		t.Fatalf("checkpoint = %+v", c)
	}
	if c.Head != before.head {
		t.Fatalf("head = %q, want %q", c.Head, before.head)
	}
	files := treeFiles(t, dir, c.Tree)
	want := map[string]string{"a.txt": "a2", "staged.txt": "s", "new/c.txt": "c", ".gitignore": "*.log"}
	for name, content := range want {
		if files[name] != content {
			t.Errorf("tree %s = %q, want %q", name, files[name], content)
		}
	}
	for _, name := range []string{"b.txt", "debug.log", "stashed.txt"} {
		if _, ok := files[name]; ok {
			t.Errorf("tree holds %s", name)
		}
	}
	if strings.Contains(gitIn(t, dir, "branch", "-a"), "agentmux") {
		t.Fatal("checkpoint shows as a branch")
	}
}

func TestCaptureSkipsWhenNothingChanged(t *testing.T) {
	dir := newRepo(t)
	svc, _ := newService(t)
	ctx := context.Background()
	first, created, err := svc.Capture(ctx, "conv", dir)
	if err != nil || !created {
		t.Fatalf("first capture: %v %v", err, created)
	}
	again, created, err := svc.Capture(ctx, "conv", dir)
	if err != nil || created || again.Commit != first.Commit {
		t.Fatalf("unchanged capture: created=%v err=%v %+v", created, err, again)
	}
	write(t, dir, "a.txt", "a2\n")
	second, created, err := svc.Capture(ctx, "conv", dir)
	if err != nil || !created || second.Number != 2 {
		t.Fatalf("changed capture: created=%v err=%v %+v", created, err, second)
	}
	// Another conversation in the same checkout numbers its own.
	other, created, err := svc.Capture(ctx, "other", dir)
	if err != nil || !created || other.Number != 1 {
		t.Fatalf("other conversation: %v %v %+v", err, created, other)
	}
}

func TestCaptureDetachedHead(t *testing.T) {
	dir := newRepo(t)
	write(t, dir, "a.txt", "a2\n")
	gitIn(t, dir, "commit", "-qam", "second")
	gitIn(t, dir, "checkout", "-q", "--detach", "HEAD~1")
	write(t, dir, "b.txt", "b2\n")
	before := stateOf(t, dir)
	svc, _ := newService(t)
	c, created, err := svc.Capture(context.Background(), "conv", dir)
	if err != nil || !created {
		t.Fatalf("capture: %v", err)
	}
	if c.Head != before.head {
		t.Fatalf("head = %q, want detached %q", c.Head, before.head)
	}
	if got := treeFiles(t, dir, c.Tree); got["a.txt"] != "a1" || got["b.txt"] != "b2" {
		t.Fatalf("tree = %v", got)
	}
	if after := stateOf(t, dir); after != before {
		t.Fatalf("capture changed the checkout")
	}
}

func TestCaptureRepositoryWithoutCommits(t *testing.T) {
	isolateGit(t)
	dir := t.TempDir()
	gitIn(t, dir, "init", "-q", "-b", "main")
	write(t, dir, "x.txt", "x\n")
	svc, _ := newService(t, core.Conversation{ID: "conv", WorkDir: dir})
	c, created, err := svc.Capture(context.Background(), "conv", dir)
	if err != nil || !created || c.Head != "" {
		t.Fatalf("capture: %v %v %+v", err, created, c)
	}
	if _, err := os.Stat(filepath.Join(dir, ".git", "index")); !os.IsNotExist(err) {
		t.Fatalf("capture created the index: %v", err)
	}
	if status := gitIn(t, dir, "status", "--porcelain"); status != "?? x.txt" {
		t.Fatalf("status = %q", status)
	}
	diff, err := svc.Diff(context.Background(), Target{ConversationID: "conv"}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if diff.Base != "empty" || len(diff.Files) != 1 || diff.Files[0].Path != "x.txt" || diff.Files[0].Status != "added" {
		t.Fatalf("diff = %+v", diff)
	}
}

func TestCaptureOutsideRepository(t *testing.T) {
	isolateGit(t)
	svc, _ := newService(t)
	dir := t.TempDir()
	if _, _, err := svc.Capture(context.Background(), "conv", dir); !errors.Is(err, ErrNotRepository) {
		t.Fatalf("err = %v, want ErrNotRepository", err)
	}
	if _, _, err := svc.Capture(context.Background(), "conv", filepath.Join(dir, "missing")); !errors.Is(err, ErrWorkDirGone) {
		t.Fatalf("err = %v, want ErrWorkDirGone", err)
	}
}

func TestCaptureLeavesOutLargeAndNestedAndStateFiles(t *testing.T) {
	dir := newRepo(t)
	worktreeWorkspace(t, dir)
	write(t, dir, "big.bin", strings.Repeat("x", 2048))
	write(t, dir, "small.txt", "s")
	nested := filepath.Join(dir, "vendor", "lib")
	if err := os.MkdirAll(nested, 0o755); err != nil {
		t.Fatal(err)
	}
	gitIn(t, nested, "init", "-q")
	svc, _ := newService(t)
	svc.maxFileBytes = 1024
	c, _, err := svc.Capture(context.Background(), "conv", dir)
	if err != nil {
		t.Fatal(err)
	}
	files := treeFiles(t, dir, c.Tree)
	if _, ok := files["big.bin"]; ok {
		t.Fatal("large file captured")
	}
	if _, ok := files[".agentmux/workspace.json"]; ok {
		t.Fatal("AgentMux state captured")
	}
	if files["small.txt"] != "s" {
		t.Fatalf("small file missing: %v", files)
	}
	reasons := map[string]string{}
	for _, s := range c.Skipped {
		reasons[s.Path] = s.Reason
	}
	if !strings.Contains(reasons["big.bin"], "larger than 1024") || reasons["vendor/lib/"] == "" {
		t.Fatalf("skipped = %+v", c.Skipped)
	}
	// The list survives the round trip through the commit message.
	list, err := mustRepo(t, dir).conversationRefs(context.Background(), "conv")
	if err != nil || len(list) != 1 || len(list[0].Skipped) != 2 || list[0].Skipped[0].Size == 0 && list[0].Skipped[1].Size == 0 {
		t.Fatalf("listed = %+v, %v", list, err)
	}
}

func mustRepo(t *testing.T, dir string) repo {
	t.Helper()
	r, err := openRepo(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestCaptureThroughSymlinkedPath(t *testing.T) {
	isolateGit(t)
	base := t.TempDir()
	if runtime.GOOS == "darwin" {
		// /tmp is a symlink to /private/tmp on macOS.
		var err error
		if base, err = os.MkdirTemp("/tmp", "agentmux-checkpoint-test-"); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.RemoveAll(base) })
	}
	real := filepath.Join(base, "real")
	if err := os.MkdirAll(real, 0o755); err != nil {
		t.Fatal(err)
	}
	gitIn(t, real, "init", "-q", "-b", "main")
	write(t, real, "a.txt", "a1\n")
	gitIn(t, real, "add", "-A")
	gitIn(t, real, "commit", "-qm", "first")
	worktreeWorkspace(t, real)
	link := filepath.Join(base, "link")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	svc, _ := newService(t, core.Conversation{ID: "conv", WorkDir: link})
	ctx := context.Background()
	first, _, err := svc.Capture(ctx, "conv", link)
	if err != nil {
		t.Fatal(err)
	}
	physicalTop, _ := filepath.EvalSymlinks(real)
	if first.Worktree != physicalTop {
		t.Fatalf("worktree = %q, want physical %q", first.Worktree, physicalTop)
	}
	write(t, link, "a.txt", "a2\n")
	if _, created, err := svc.Capture(ctx, "conv", link); err != nil || !created {
		t.Fatalf("second capture: %v", err)
	}
	// Reached through the other spelling, it is the same checkout.
	if _, created, err := svc.Capture(ctx, "conv", real); err != nil || created {
		t.Fatalf("capture through the real path: created=%v err=%v", created, err)
	}
	result, err := svc.Restore(ctx, RestoreRequest{Target: Target{ConversationID: "conv"}, Number: 1, FilesOnly: true})
	if err != nil {
		t.Fatalf("restore: %v", err)
	}
	if got, _ := read(t, real, "a.txt"); got != "a1\n" || result.Undo != 2 {
		t.Fatalf("a.txt = %q, result %+v", got, result)
	}
}

func TestDiffBetweenCheckpoints(t *testing.T) {
	dir := newRepo(t)
	svc, _ := newService(t, core.Conversation{ID: "conv", WorkDir: dir})
	svc.maxPatchFileBytes = 64
	ctx := context.Background()
	write(t, dir, "a.txt", "a2\n")
	if _, _, err := svc.Capture(ctx, "conv", dir); err != nil {
		t.Fatal(err)
	}
	first, err := svc.Diff(ctx, Target{ConversationID: "conv"}, 1)
	if err != nil {
		t.Fatal(err)
	}
	if first.Base != "head" || len(first.Files) != 1 || first.Files[0].Path != "a.txt" || !strings.Contains(first.Patch, "+a2") {
		t.Fatalf("first diff = %+v", first)
	}

	write(t, dir, "a.txt", "a3\n")
	write(t, dir, "big.txt", strings.Repeat("line\n", 100))
	if err := os.Rename(filepath.Join(dir, "b.txt"), filepath.Join(dir, "renamed.txt")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.Capture(ctx, "conv", dir); err != nil {
		t.Fatal(err)
	}
	diff, err := svc.Diff(ctx, Target{ConversationID: "conv"}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if diff.Number != 2 || diff.Base != "checkpoint" || diff.BaseNumber != 1 {
		t.Fatalf("diff = %+v", diff)
	}
	byPath := map[string]File{}
	for _, f := range diff.Files {
		byPath[f.Path] = f
	}
	if f := byPath["a.txt"]; f.Status != "modified" || f.Additions != 1 || f.Deletions != 1 {
		t.Fatalf("a.txt = %+v", f)
	}
	if f := byPath["renamed.txt"]; f.Status != "renamed" || f.OldPath != "b.txt" {
		t.Fatalf("renamed.txt = %+v", f)
	}
	if f := byPath["big.txt"]; f.Status != "added" || f.Additions != 100 || !strings.Contains(f.Omitted, "larger than 64 bytes") {
		t.Fatalf("big.txt = %+v", f)
	}
	if strings.Contains(diff.Patch, "big.txt") || !strings.Contains(diff.Patch, "+a3") || !strings.Contains(diff.Patch, "rename to renamed.txt") {
		t.Fatalf("patch = %s", diff.Patch)
	}

	svc.maxPatchBytes = 40
	cut, err := svc.Diff(ctx, Target{ConversationID: "conv"}, 2)
	if err != nil || cut.Truncated == "" || len(cut.Patch) != 40 || len(cut.Files) != 3 {
		t.Fatalf("cut diff = %+v, %v", cut, err)
	}
	if _, err := svc.Diff(ctx, Target{ConversationID: "conv"}, 9); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing checkpoint: %v", err)
	}
}

func TestRestoreAndUndo(t *testing.T) {
	dir := newRepo(t)
	worktreeWorkspace(t, dir)
	svc, _ := newService(t, core.Conversation{ID: "conv", WorkDir: dir})
	ctx := context.Background()
	if _, _, err := svc.Capture(ctx, "conv", dir); err != nil { // 1: as committed
		t.Fatal(err)
	}
	write(t, dir, "a.txt", "a2\n")
	write(t, dir, "deep/new.txt", "n\n")
	if err := os.Remove(filepath.Join(dir, "b.txt")); err != nil {
		t.Fatal(err)
	}
	gitIn(t, dir, "add", "-A")
	gitIn(t, dir, "commit", "-qm", "agent work")
	if _, _, err := svc.Capture(ctx, "conv", dir); err != nil { // 2: after the turn
		t.Fatal(err)
	}
	write(t, dir, "a.txt", "a3 not yet checkpointed\n")
	before := stateOf(t, dir)

	result, err := svc.Restore(ctx, RestoreRequest{Target: Target{ConversationID: "conv"}, Number: 1, FilesOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	if result.Restored != 1 || result.Undo != 3 || result.Notice != FilesOnlyNotice {
		t.Fatalf("result = %+v", result)
	}
	for name, want := range map[string]string{"a.txt": "a1\n", "b.txt": "b1\n"} {
		if got, _ := read(t, dir, name); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
	if _, ok := read(t, dir, "deep/new.txt"); ok {
		t.Error("deep/new.txt still there")
	}
	if _, err := os.Stat(filepath.Join(dir, "deep")); !os.IsNotExist(err) {
		t.Error("emptied directory left behind")
	}
	if !worktreeMode(dir) {
		t.Fatal("restore removed AgentMux's workspace file")
	}
	after := stateOf(t, dir)
	if after.head != before.head || after.branch != before.branch || after.refs != before.refs {
		t.Fatal("restore moved HEAD or a branch")
	}

	list, err := svc.List(ctx, Target{ConversationID: "conv"})
	if err != nil || len(list.Checkpoints) != 3 || !list.Restorable {
		t.Fatalf("list = %+v, %v", list, err)
	}
	undo := list.Checkpoints[2]
	if undo.Kind != KindBeforeRestore || undo.RestoreOf != 1 {
		t.Fatalf("undo checkpoint = %+v", undo)
	}

	// Undo the restore.
	if _, err := svc.Restore(ctx, RestoreRequest{Target: Target{ConversationID: "conv"}, Number: 3, FilesOnly: true}); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{"a.txt": "a3 not yet checkpointed\n", "deep/new.txt": "n\n"} {
		if got, _ := read(t, dir, name); got != want {
			t.Errorf("after undo %s = %q, want %q", name, got, want)
		}
	}
	if _, ok := read(t, dir, "b.txt"); ok {
		t.Error("after undo b.txt is back")
	}
	if status := stateOf(t, dir).status; status != before.status {
		t.Fatalf("status after undo:\n%s\nwant\n%s", status, before.status)
	}
}

func TestRestoreRefusals(t *testing.T) {
	dir := newRepo(t)
	worktreeWorkspace(t, dir)
	plain := newRepo(t)
	svc, store := newService(t,
		core.Conversation{ID: "conv", WorkDir: dir},
		core.Conversation{ID: "plain", WorkDir: plain},
	)
	ctx := context.Background()
	for _, c := range []struct{ id, dir string }{{"conv", dir}, {"plain", plain}} {
		if _, _, err := svc.Capture(ctx, c.id, c.dir); err != nil {
			t.Fatal(err)
		}
	}
	restore := func(id string, number int, filesOnly bool) error {
		_, err := svc.Restore(ctx, RestoreRequest{Target: Target{ConversationID: id}, Number: number, FilesOnly: filesOnly})
		return err
	}
	if err := restore("conv", 1, false); !errors.Is(err, ErrFilesOnly) {
		t.Errorf("without files_only: %v", err)
	}
	if err := restore("plain", 1, true); !errors.Is(err, ErrNotWorktree) {
		t.Errorf("shared workspace: %v", err)
	}
	if err := restore("conv", 7, true); !errors.Is(err, ErrNotFound) {
		t.Errorf("missing checkpoint: %v", err)
	}
	if err := restore("nobody", 1, true); !errors.Is(err, ErrNotFound) {
		t.Errorf("missing conversation: %v", err)
	}
	svc.busy = func(id string) bool { return id == "conv" }
	if err := restore("conv", 1, true); !errors.Is(err, ErrTurnRunning) {
		t.Errorf("turn running: %v", err)
	}
	svc.busy = func(string) bool { return false }

	store.list = append(store.list, core.Conversation{ID: "neighbour", WorkDir: dir})
	if err := restore("conv", 1, true); !errors.Is(err, ErrSharedWorktree) {
		t.Errorf("shared worktree: %v", err)
	}
	store.list = store.list[:2]

	// An ignored file where the checkpoint has a tracked one would be lost.
	write(t, dir, "gone.txt", "g\n")
	if _, _, err := svc.Capture(ctx, "conv", dir); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, "gone.txt")); err != nil {
		t.Fatal(err)
	}
	write(t, dir, ".gitignore", "*.log\ngone.txt\n")
	write(t, dir, "gone.txt", "precious, ignored\n")
	err := restore("conv", 2, true)
	if !errors.Is(err, ErrUnsavedFiles) || !strings.Contains(err.Error(), "gone.txt") {
		t.Fatalf("overwriting an ignored file: %v", err)
	}
	if got, _ := read(t, dir, "gone.txt"); got != "precious, ignored\n" {
		t.Fatalf("gone.txt = %q", got)
	}

	// Nothing is restored for a remote Ticket worker.
	svc.tickets = fakeTickets{"t1": {ID: "t1", ConversationID: "superagent-t1", Worker: core.SuperAgentWorker{AgentID: "a", HostID: "h"}}}
	if _, err := svc.List(ctx, Target{TicketID: "t1"}); !errors.Is(err, ErrRemoteWorker) {
		t.Errorf("remote ticket: %v", err)
	}
}

func TestTicketTargetFindsWorkerConversation(t *testing.T) {
	dir := newRepo(t)
	svc, _ := newService(t,
		core.Conversation{ID: "old", Scope: "api-agent:worker", ChatID: "superagent-t1", WorkDir: dir, EndedAt: time.Now()},
		core.Conversation{ID: "live", Scope: "api-agent:worker", ChatID: "superagent-t1", WorkDir: dir},
	)
	svc.tickets = fakeTickets{"t1": {ID: "t1", ConversationID: "superagent-t1", Worker: core.SuperAgentWorker{AgentID: "worker"}}}
	if _, _, err := svc.Capture(context.Background(), "live", dir); err != nil {
		t.Fatal(err)
	}
	list, err := svc.List(context.Background(), Target{TicketID: "t1"})
	if err != nil || list.ConversationID != "live" || len(list.Checkpoints) != 1 {
		t.Fatalf("list = %+v, %v", list, err)
	}
}

func TestCapPerConversation(t *testing.T) {
	dir := newRepo(t)
	svc, _ := newService(t)
	svc.maxPerConversation = 3
	ctx := context.Background()
	for i := range 5 {
		write(t, dir, "a.txt", strings.Repeat("x", i+1))
		if _, _, err := svc.Capture(ctx, "conv", dir); err != nil {
			t.Fatal(err)
		}
	}
	list, err := mustRepo(t, dir).conversationRefs(ctx, "conv")
	if err != nil || len(list) != 3 || list[0].Number != 3 || list[2].Number != 5 {
		t.Fatalf("list = %+v, %v", list, err)
	}
}

func TestSweep(t *testing.T) {
	dir := newRepo(t)
	isolateGit(t)
	parent := t.TempDir()
	worktree := filepath.Join(parent, "wt")
	gitIn(t, dir, "worktree", "add", "-q", "-b", "wt", worktree)
	now := time.Now()
	svc, store := newService(t,
		core.Conversation{ID: "main", WorkDir: dir},
		core.Conversation{ID: "wt", WorkDir: worktree},
		core.Conversation{ID: "ended", WorkDir: dir, EndedAt: now.Add(-30 * 24 * time.Hour)},
		core.Conversation{ID: "ended-recently", WorkDir: dir, EndedAt: now.Add(-time.Hour)},
	)
	ctx := context.Background()
	for _, id := range []string{"main", "ended", "ended-recently", "deleted"} {
		if _, _, err := svc.Capture(ctx, id, dir); err != nil {
			t.Fatal(err)
		}
	}
	write(t, worktree, "w.txt", "w")
	if _, _, err := svc.Capture(ctx, "wt", worktree); err != nil {
		t.Fatal(err)
	}
	// A checkpoint another database wrote is not judged by this one's
	// conversations.
	foreign := New(Options{Settings: fakeSettings{storeIDSetting: "someone-else"}})
	write(t, dir, "a.txt", "foreign")
	if _, _, err := foreign.Capture(ctx, "theirs", dir); err != nil {
		t.Fatal(err)
	}

	// The worktree goes, and with it the only path to its conversation's
	// directory: the registry still leads the sweep to the repository.
	gitIn(t, dir, "worktree", "remove", "--force", worktree)
	store.list = store.list[:1:1]
	store.list = append(store.list,
		core.Conversation{ID: "ended", WorkDir: dir, EndedAt: now.Add(-30 * 24 * time.Hour)},
		core.Conversation{ID: "ended-recently", WorkDir: dir, EndedAt: now.Add(-time.Hour)},
	)
	store.list[0].WorkDir = filepath.Join(parent, "nowhere") // only the registry knows the repository
	result, err := svc.Sweep(ctx)
	if err != nil {
		t.Fatal(err)
	}
	all, err := mustRepo(t, dir).listRefs(ctx, RefPrefix)
	if err != nil {
		t.Fatal(err)
	}
	left := map[string]bool{}
	for _, c := range all {
		left[c.ConversationID] = true
	}
	for _, id := range []string{"main", "ended-recently", "theirs"} {
		if !left[id] {
			t.Errorf("%s was swept", id)
		}
	}
	for _, id := range []string{"wt", "ended", "deleted"} {
		if left[id] {
			t.Errorf("%s was kept", id)
		}
	}
	if result.Deleted != 3 || result.Repositories != 1 {
		t.Fatalf("result = %+v", result)
	}
}

func TestTurnCompletedCapturesInBackground(t *testing.T) {
	dir := newRepo(t)
	svc, _ := newService(t)
	write(t, dir, "a.txt", "after turn\n")
	svc.TurnCompleted("conv", dir)
	svc.TurnCompleted("conv", dir) // coalesced with the one running
	svc.TurnCompleted("elsewhere", t.TempDir())
	svc.Wait()
	list, err := mustRepo(t, dir).conversationRefs(context.Background(), "conv")
	if err != nil || len(list) != 1 {
		t.Fatalf("list = %+v, %v", list, err)
	}
}

func TestRefDirForUnsafeConversationIDs(t *testing.T) {
	for _, id := range []string{"a/b", "..", "x.lock", "with space", strings.Repeat("y", 200)} {
		dir := refDir(id)
		if !strings.HasPrefix(dir, "h-") {
			t.Errorf("refDir(%q) = %q", id, dir)
		}
	}
	if refDir("conv_8f3a-1") != "conv_8f3a-1" {
		t.Fatal("a safe id is kept as it is")
	}
}

func TestCaptureRespectsHiddenUntrackedFiles(t *testing.T) {
	dir := newRepo(t)
	gitIn(t, dir, "config", "status.showUntrackedFiles", "no")
	write(t, dir, "a.txt", "a2\n")
	write(t, dir, "private/notes.txt", "n\n")
	svc, _ := newService(t)
	c, _, err := svc.Capture(context.Background(), "conv", dir)
	if err != nil {
		t.Fatal(err)
	}
	files := treeFiles(t, dir, c.Tree)
	if files["a.txt"] != "a2" {
		t.Fatalf("tracked change missing: %v", files)
	}
	if _, ok := files["private/notes.txt"]; ok || len(c.Skipped) != 1 || !strings.Contains(c.Skipped[0].Reason, "showUntrackedFiles") {
		t.Fatalf("untracked files taken in a repository that hides them: %v %+v", files, c.Skipped)
	}
}

func TestCaptureNotesNewlySkippedFile(t *testing.T) {
	dir := newRepo(t)
	svc, _ := newService(t)
	svc.maxFileBytes = 16
	ctx := context.Background()
	if _, _, err := svc.Capture(ctx, "conv", dir); err != nil {
		t.Fatal(err)
	}
	// The tree is the same, but a file now stays out of it: the checkpoint
	// must say so, so a restore knows the file is there.
	write(t, dir, "big.bin", strings.Repeat("x", 64))
	c, created, err := svc.Capture(ctx, "conv", dir)
	if err != nil || !created || len(c.Skipped) != 1 || c.Skipped[0].Path != "big.bin" {
		t.Fatalf("capture = %+v created=%v err=%v", c, created, err)
	}
	if _, created, _ := svc.Capture(ctx, "conv", dir); created {
		t.Fatal("unchanged capture wrote a checkpoint")
	}
}
