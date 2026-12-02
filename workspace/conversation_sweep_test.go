package workspace

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/wangning19940904/AgentMux/core"
)

// sweepFixture is a repository with conversation worktrees in three states:
// quiet and clean, recently active, and quiet with work that is not
// committed. A Ticket's worktree and a shared-mode conversation sit beside
// them and are never the sweep's.
type sweepFixture struct {
	repo                 string
	quiet, recent, dirty string
	ticket               string
	now                  time.Time
	conversations        []core.Conversation
}

func newSweepFixture(t *testing.T) *sweepFixture {
	t.Helper()
	f := &sweepFixture{repo: initGitRepository(t), now: time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)}
	initializer := &Initializer{}
	make := func(key string, lastActive time.Time) string {
		res := initialize(t, initializer, conversation(f.repo, key))
		f.conversations = append(f.conversations, core.Conversation{
			ID: "conv-" + strings.TrimPrefix(key, "chat:"), Scope: "channel:test", ConversationKey: key,
			WorkDir: res.WorkDir, LastActiveAt: lastActive, CreatedAt: lastActive.Add(-time.Hour), UpdatedAt: lastActive,
		})
		// The sweep also reads every turn's workspace.json.
		stamp := filepath.Join(res.WorkDir, ".agentmux", "workspace.json")
		if err := os.Chtimes(stamp, lastActive, lastActive); err != nil {
			t.Fatal(err)
		}
		return res.WorkDir
	}
	f.quiet = make("chat:quiet", f.now.Add(-30*24*time.Hour))
	f.recent = make("chat:recent", f.now.Add(-2*24*time.Hour))
	f.dirty = make("chat:dirty", f.now.Add(-30*24*time.Hour))
	if err := os.WriteFile(filepath.Join(f.dirty, "notes.txt"), []byte("unsaved"), 0o644); err != nil {
		t.Fatal(err)
	}
	// An ended conversation that used the quiet worktree long ago adds
	// nothing newer.
	f.conversations = append(f.conversations, core.Conversation{
		ID: "conv-quiet-old", Scope: "channel:test", ConversationKey: "chat:quiet", WorkDir: f.quiet,
		LastActiveAt: f.now.Add(-60 * 24 * time.Hour), EndedAt: f.now.Add(-59 * 24 * time.Hour),
	})
	_, ticket := placedWorktree(t, f.repo, "ticket")
	f.ticket = ticket.WorkDir
	f.conversations = append(f.conversations,
		core.Conversation{ID: "conv-ticket", Scope: "superagent", WorkDir: f.ticket, LastActiveAt: f.now.Add(-90 * 24 * time.Hour)},
		core.Conversation{ID: "conv-shared", Scope: "channel:test", WorkDir: f.repo, LastActiveAt: f.now.Add(-90 * 24 * time.Hour)},
	)
	return f
}

func (f *sweepFixture) sweep(hold func(context.Context, string, []string, func(context.Context) error) (string, error)) *ConversationWorktreeSweep {
	return &ConversationWorktreeSweep{
		Conversations: func(context.Context) ([]core.Conversation, error) { return f.conversations, nil },
		QuietFor:      14 * 24 * time.Hour,
		Hold:          hold,
		Now:           func() time.Time { return f.now },
	}
}

func decisionsByWorktree(decisions []SweepDecision) map[string]SweepDecision {
	out := map[string]SweepDecision{}
	for _, decision := range decisions {
		out[decision.Worktree] = decision
	}
	return out
}

func TestSweepDryRunChangesNothing(t *testing.T) {
	f := newSweepFixture(t)
	before := gitRun(t, f.repo, "worktree", "list", "--porcelain")
	decisions, err := f.sweep(nil).Plan(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(decisions) != 3 {
		t.Fatalf("decisions = %+v; only conversation worktrees are swept", decisions)
	}
	byPath := decisionsByWorktree(decisions)
	if d := byPath[f.quiet]; d.Action != SweepRemove || !reflect.DeepEqual(d.Conversations, []string{"conv-quiet", "conv-quiet-old"}) ||
		!samePath(d.Checkout, f.repo) || !d.QuietSince.Equal(f.now.Add(-30*24*time.Hour)) {
		t.Fatalf("quiet = %+v", d)
	}
	if d := byPath[f.recent]; d.Action != SweepKeep || !strings.Contains(d.Reason, "last active 2d ago") {
		t.Fatalf("recent = %+v", d)
	}
	if d := byPath[f.dirty]; d.Action != SweepKeep || d.Reason != "it has work that is not committed" {
		t.Fatalf("dirty = %+v", d)
	}
	for _, dir := range []string{f.quiet, f.recent, f.dirty, f.ticket} {
		assertDir(t, dir)
		if _, ok := ReadRemovedWorktree(dir); ok {
			t.Fatalf("a dry run left a note for %s", dir)
		}
	}
	if after := gitRun(t, f.repo, "worktree", "list", "--porcelain"); after != before {
		t.Fatalf("a dry run changed the worktrees:\n%s\n%s", before, after)
	}
	// A sweep without the daemon's hold only plans.
	if _, err := f.sweep(nil).Run(context.Background()); err == nil {
		t.Fatal("Run without Hold removed worktrees")
	}
}

func TestSweepRemovesOnlyQuietCleanWorktrees(t *testing.T) {
	f := newSweepFixture(t)
	branch := gitRun(t, f.quiet, "branch", "--show-current")
	head := gitRun(t, f.quiet, "rev-parse", "HEAD")
	var held []string
	hold := func(ctx context.Context, scope string, ids []string, remove func(context.Context) error) (string, error) {
		held = append(held, scope+" "+strings.Join(ids, ","))
		return "", remove(ctx)
	}
	decisions, err := f.sweep(hold).Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	byPath := decisionsByWorktree(decisions)
	if d := byPath[f.quiet]; d.Action != SweepRemoved || d.Branch != branch || !strings.Contains(d.Reason, removedWorktreeSuffix) {
		t.Fatalf("quiet = %+v", d)
	}
	if !reflect.DeepEqual(held, []string{"channel:test conv-quiet,conv-quiet-old"}) {
		t.Fatalf("held = %q", held)
	}
	if _, err := os.Lstat(f.quiet); !os.IsNotExist(err) {
		t.Fatalf("the quiet worktree is gone: %v", err)
	}
	if got := gitRun(t, f.repo, "rev-parse", branch); got != head {
		t.Fatalf("its branch stays: %s != %s", got, head)
	}
	note, ok := ReadRemovedWorktree(f.quiet)
	if !ok || note.Branch != branch || note.Commit != head {
		t.Fatalf("note = %+v", note)
	}
	for _, dir := range []string{f.recent, f.dirty, f.ticket} {
		assertDir(t, dir)
	}
	assertFile(t, filepath.Join(f.dirty, "notes.txt"))

	// The conversation's next turn brings the worktree back on its branch.
	res := initialize(t, &Initializer{}, conversation(f.repo, "chat:quiet"))
	if !samePath(res.WorkDir, f.quiet) || gitRun(t, res.WorkDir, "branch", "--show-current") != branch {
		t.Fatalf("restored = %s", res.WorkDir)
	}
	if _, ok := ReadRemovedWorktree(f.quiet); ok {
		t.Fatal("the note goes once the worktree is back")
	}
}

func TestSweepKeepsWhatTheDaemonHolds(t *testing.T) {
	f := newSweepFixture(t)
	hold := func(context.Context, string, []string, func(context.Context) error) (string, error) {
		return "a turn is running in it", nil
	}
	decisions, err := f.sweep(hold).Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if d := decisionsByWorktree(decisions)[f.quiet]; d.Action != SweepKeep || d.Reason != "a turn is running in it" {
		t.Fatalf("quiet = %+v", d)
	}
	assertDir(t, f.quiet)

}

func TestConversationWorktreeOf(t *testing.T) {
	for _, tc := range []struct{ in, top, checkout string }{
		{"/src/app.agentmux-worktrees/chat-1", "/src/app.agentmux-worktrees/chat-1", "/src/app"},
		{"/src/app.agentmux-worktrees/chat-1/web/ui", "/src/app.agentmux-worktrees/chat-1", "/src/app"},
		{"/src/app", "", ""},
		{"/src/app.agentmux-worktrees", "", ""},
		{"relative.agentmux-worktrees/x", "", ""},
		{"", "", ""},
	} {
		top, checkout, ok := conversationWorktreeOf(tc.in)
		if top != tc.top || checkout != tc.checkout || ok != (tc.top != "") {
			t.Errorf("conversationWorktreeOf(%q) = %q, %q, %v", tc.in, top, checkout, ok)
		}
	}
}
