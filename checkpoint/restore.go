package checkpoint

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// FilesOnlyNotice is said with every restore: AgentMux puts files back but
// cannot rewind the framework's own record of the conversation.
const FilesOnlyNotice = "Only files were restored. The agent's own conversation history was not rewound: " +
	"it still remembers the later turns and may refer to changes that are no longer on disk."

// RestoreResult is what a restore did.
type RestoreResult struct {
	ConversationID string `json:"conversation_id"`
	// Restored is the checkpoint the working tree now matches.
	Restored int `json:"restored"`
	// Undo is the checkpoint of the files as they were just before; restore
	// it to undo this restore.
	Undo    int      `json:"undo"`
	Written []string `json:"written"`
	Deleted []string `json:"deleted"`
	// Untouched are paths the restore left as they are, and why.
	Untouched []SkippedFile `json:"untouched,omitempty"`
	Notice    string        `json:"notice"`
}

// workspaceFile is the part of .agentmux/workspace.json a restore reads.
type workspaceFile struct {
	WorkspaceMode string `json:"workspace_mode"`
}

// worktreeMode reports whether dir is a conversation worktree AgentMux made
// (workspace_mode=worktree in its .agentmux/workspace.json).
func worktreeMode(dir string) bool {
	data, err := os.ReadFile(filepath.Join(dir, ".agentmux", "workspace.json"))
	if err != nil {
		return false
	}
	var file workspaceFile
	return json.Unmarshal(data, &file) == nil && file.WorkspaceMode == "worktree"
}

// restoreTree puts r's working tree at target, starting from the files as
// they are now (current, a tree just snapshotted). Paths the snapshot left
// out are never written over or removed: the restore is refused instead.
// Submodules are left as they are.
func (s *Service) restoreTree(ctx context.Context, r repo, current Checkpoint, target string) (RestoreResult, error) {
	result := RestoreResult{Written: []string{}, Deleted: []string{}}
	raw, err := r.git().run(ctx, "diff-tree", "-r", "-z", "--raw", "--no-renames", "--no-abbrev", current.Tree, target)
	if err != nil {
		return result, err
	}
	var write, remove []string
	var blocked []string
	for _, e := range parseRaw(raw.out) {
		if e.oldMode == "160000" || e.newMode == "160000" {
			result.Untouched = append(result.Untouched, SkippedFile{Path: e.path, Reason: "a submodule"})
			continue
		}
		if strings.HasPrefix(e.path, stateDir) {
			result.Untouched = append(result.Untouched, SkippedFile{Path: e.path, Reason: "AgentMux's own workspace files"})
			continue
		}
		switch e.status {
		case 'D':
			remove = append(remove, e.path)
		case 'A':
			// Not in the snapshot just taken: anything on disk there is
			// ignored or was too large to save, and would be lost.
			if _, err := os.Lstat(filepath.Join(r.top, filepath.FromSlash(e.path))); err == nil {
				blocked = append(blocked, e.path)
			}
			write = append(write, e.path)
		default:
			write = append(write, e.path)
		}
	}
	for _, skipped := range current.Skipped {
		for _, path := range write {
			if path == skipped.Path || strings.HasPrefix(path, strings.TrimSuffix(skipped.Path, "/")+"/") {
				blocked = append(blocked, path)
			}
		}
	}
	if len(blocked) > 0 {
		return result, fmt.Errorf("%w: %s", ErrUnsavedFiles, strings.Join(dedupe(blocked), ", "))
	}
	for _, path := range remove {
		full := filepath.Join(r.top, filepath.FromSlash(path))
		if err := os.Remove(full); err != nil && !os.IsNotExist(err) {
			return result, fmt.Errorf("remove %s: %w", path, err)
		}
		result.Deleted = append(result.Deleted, path)
		removeEmptyParents(r.top, filepath.Dir(full))
	}
	if len(write) > 0 {
		index, cleanup, err := tempIndex()
		if err != nil {
			return result, err
		}
		defer cleanup()
		env := []string{"GIT_INDEX_FILE=" + index}
		if _, err := (gitCmd{dir: r.top, env: env}).run(ctx, "read-tree", target); err != nil {
			return result, err
		}
		checkout := gitCmd{dir: r.top, env: env, stdin: []byte(strings.Join(write, "\x00") + "\x00")}
		if _, err := checkout.run(ctx, "checkout-index", "--force", "-z", "--stdin"); err != nil {
			return result, err
		}
		result.Written = write
	}
	return result, nil
}

// removeEmptyParents removes dir and its parents up to top while they are
// empty.
func removeEmptyParents(top, dir string) {
	for dir != top && strings.HasPrefix(dir, top+string(filepath.Separator)) {
		if os.Remove(dir) != nil {
			return
		}
		dir = filepath.Dir(dir)
	}
}

func dedupe(list []string) []string {
	seen := map[string]bool{}
	out := list[:0]
	for _, item := range list {
		if !seen[item] {
			seen[item] = true
			out = append(out, item)
		}
	}
	return out
}
