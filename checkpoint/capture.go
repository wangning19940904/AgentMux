package checkpoint

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Snapshot limits. An untracked file over maxFileBytes, past the first
// maxUntrackedFiles, or past maxUntrackedBytes in all stays out of the
// snapshot and is named in it.
const (
	defaultMaxFileBytes      = 10 << 20
	defaultMaxUntrackedFiles = 5000
	maxUntrackedBytes        = 100 << 20
)

// stateDir is AgentMux's bookkeeping inside a workspace
// (.agentmux/workspace.json). Snapshots and restores leave it alone when it
// is untracked, so a restore cannot remove the file that says the workspace
// is a worktree.
const stateDir = ".agentmux/"

// snapshot is a working tree written as a tree object.
type snapshot struct {
	tree        string
	head        string
	skipped     []SkippedFile
	skippedMore int
}

// snapshotTree writes the working tree as git would commit it after
// `git add -A`, through a private copy of the index: the real index, HEAD,
// branch and stash are not touched, and `git status` reads the same after.
// Tracked files are taken as they are; untracked files that are not
// ignored are added unless too large or too many.
func (s *Service) snapshotTree(ctx context.Context, r repo) (snapshot, error) {
	index, cleanup, err := tempIndex()
	if err != nil {
		return snapshot{}, err
	}
	defer cleanup()
	env := []string{"GIT_INDEX_FILE=" + index}
	git := gitCmd{dir: r.top, env: env}
	if err := copyIndex(r.index, index); err != nil {
		return snapshot{}, err
	} else if _, statErr := os.Stat(index); statErr != nil {
		if _, err := git.run(ctx, "read-tree", "--empty"); err != nil {
			return snapshot{}, err
		}
	}
	// Tracked files: modified, deleted and type changes. With no pathspec
	// --update covers the whole checkout, and matches nothing quietly when
	// nothing is tracked yet.
	if _, err := git.run(ctx, "add", "--update"); err != nil {
		return snapshot{}, err
	}
	var add []string
	snap := snapshot{}
	skip := func(file SkippedFile) {
		if len(snap.skipped) < maxSkippedListed {
			snap.skipped = append(snap.skipped, file)
		} else {
			snap.skippedMore++
		}
	}
	listing := ""
	// A repository that hides untracked files, such as a home directory
	// kept as a dotfiles repository, would otherwise be walked whole.
	if shown, _ := git.output(ctx, "config", "--get", "status.showUntrackedFiles"); shown == "no" || shown == "false" {
		skip(SkippedFile{Path: "./", Reason: "every untracked file: this repository hides them (status.showUntrackedFiles=no)"})
	} else {
		untracked, err := git.run(ctx, "ls-files", "-z", "--others", "--exclude-standard", "--exclude=/"+stateDir)
		if err != nil {
			return snapshot{}, err
		}
		listing = untracked.out
	}
	var total int64
	for _, name := range strings.Split(listing, "\x00") {
		if name == "" {
			continue
		}
		info, err := os.Lstat(filepath.Join(r.top, filepath.FromSlash(strings.TrimSuffix(name, "/"))))
		switch {
		case err != nil:
			continue // gone since it was listed
		case info.IsDir():
			skip(SkippedFile{Path: name, Reason: "a nested git repository"})
		case info.Mode().IsRegular() && info.Size() > s.maxFileBytes:
			skip(SkippedFile{Path: name, Size: info.Size(), Reason: fmt.Sprintf("larger than %d bytes", s.maxFileBytes)})
		case len(add) >= s.maxUntrackedFiles:
			skip(SkippedFile{Path: name, Size: info.Size(), Reason: fmt.Sprintf("past the first %d untracked files", s.maxUntrackedFiles)})
		case total+info.Size() > maxUntrackedBytes:
			skip(SkippedFile{Path: name, Size: info.Size(), Reason: fmt.Sprintf("past %d bytes of untracked files", maxUntrackedBytes)})
		default:
			total += info.Size()
			add = append(add, name)
		}
	}
	if len(add) > 0 {
		adder := gitCmd{dir: r.top, env: append(env, "GIT_LITERAL_PATHSPECS=1"), stdin: []byte(strings.Join(add, "\x00"))}
		if _, err := adder.run(ctx, "add", "--pathspec-from-file=-", "--pathspec-file-nul"); err != nil {
			return snapshot{}, err
		}
	}
	tree, err := git.output(ctx, "write-tree")
	if err != nil {
		return snapshot{}, err
	}
	snap.tree, snap.head = tree, r.headCommit(ctx)
	return snap, nil
}

// copyIndex copies the checkout's index to path, keeping its modification
// time: git trusts a file's cached stat only when the file is older than the
// index, so a copy stamped "now" could hide a change made just before it.
// A checkout without an index leaves path absent.
func copyIndex(from, to string) error {
	info, err := os.Stat(from)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(to, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	return os.Chtimes(to, info.ModTime(), info.ModTime())
}

// capture snapshots r for a conversation and stores it as the conversation's
// next checkpoint. When the files are the same as in its latest checkpoint
// it writes nothing and returns that one with created false. The caller
// holds the repository's lock.
func (s *Service) capture(ctx context.Context, r repo, conversationID, kind string, restoreOf int) (Checkpoint, bool, error) {
	snap, err := s.snapshotTree(ctx, r)
	if err != nil {
		return Checkpoint{}, false, err
	}
	existing, err := r.conversationRefs(ctx, conversationID)
	if err != nil {
		return Checkpoint{}, false, err
	}
	number := 1
	if n := len(existing); n > 0 {
		latest := existing[n-1]
		if latest.Tree == snap.tree && latest.Worktree == r.top && sameSkipped(latest, snap) {
			return latest, false, nil
		}
		number = latest.Number + 1
	}
	now := s.now().UTC().Truncate(time.Second)
	c := Checkpoint{
		ConversationID: conversationID, Number: number, Kind: kind, Ref: refName(conversationID, number),
		Tree: snap.tree, Head: snap.head, Worktree: r.top, RestoreOf: restoreOf, CreatedAt: now,
		Skipped: snap.skipped, SkippedMore: snap.skippedMore, store: s.storeID(ctx),
	}
	date := fmt.Sprintf("@%d +0000", now.Unix())
	args := []string{"commit-tree", "--no-gpg-sign", c.Tree, "-F", "-"}
	if c.Head != "" {
		args = append(args, "-p", c.Head)
	}
	commit, err := gitCmd{dir: r.top, stdin: []byte(c.message()), env: []string{
		"GIT_AUTHOR_NAME=AgentMux", "GIT_AUTHOR_EMAIL=checkpoints@agentmux.invalid", "GIT_AUTHOR_DATE=" + date,
		"GIT_COMMITTER_NAME=AgentMux", "GIT_COMMITTER_EMAIL=checkpoints@agentmux.invalid", "GIT_COMMITTER_DATE=" + date,
	}}.output(ctx, args...)
	if err != nil {
		return Checkpoint{}, false, err
	}
	c.Commit = commit
	// The empty old value makes this fail rather than replace a checkpoint
	// another process wrote under the same number.
	if _, err := r.git().run(ctx, "update-ref", "-m", "agentmux checkpoint", c.Ref, c.Commit, ""); err != nil {
		return Checkpoint{}, false, err
	}
	s.remember(r)
	if over := len(existing) + 1 - s.maxPerConversation; over > 0 {
		if err := r.deleteRefs(ctx, existing[:over]); err != nil {
			s.log.Warn("prune old checkpoints", "conversation", conversationID, "err", err)
		}
	}
	return c, true, nil
}

// sameSkipped reports whether a snapshot left out what c left out, so c
// still describes the files as they are.
func sameSkipped(c Checkpoint, snap snapshot) bool {
	if len(c.Skipped) != len(snap.skipped) || c.SkippedMore != snap.skippedMore {
		return false
	}
	for i, file := range c.Skipped {
		if file != snap.skipped[i] {
			return false
		}
	}
	return true
}
