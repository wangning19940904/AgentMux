package checkpoint

import (
	"context"
	"fmt"
	"strconv"
	"strings"
)

// Diff limits: a file whose old or new version is over maxPatchFileBytes is
// listed without its patch, and the patch as a whole stops at
// maxPatchBytes. Both are said in the response.
const (
	defaultMaxPatchFileBytes = 1 << 20
	defaultMaxPatchBytes     = 2 << 20
)

// Diff is what one checkpoint changed against the one before it.
type Diff struct {
	ConversationID string `json:"conversation_id"`
	Number         int    `json:"number"`
	Commit         string `json:"commit"`
	// Base says what the change is measured from: "checkpoint" (the
	// previous one, numbered BaseNumber), "head" (no earlier checkpoint: the
	// commit checked out when it was taken) or "empty" (neither).
	Base       string `json:"base"`
	BaseNumber int    `json:"base_number,omitempty"`
	BaseCommit string `json:"base_commit,omitempty"`
	Files      []File `json:"files"`
	// Patch is the unified diff of every file not marked Omitted.
	Patch string `json:"patch"`
	// Truncated says why Patch stops early; Files is complete regardless.
	Truncated string `json:"truncated,omitempty"`
	// NotCaptured are untracked files this checkpoint left out, so a change
	// to them cannot be shown.
	NotCaptured     []SkippedFile `json:"not_captured,omitempty"`
	NotCapturedMore int           `json:"not_captured_more,omitempty"`
}

// File is one changed path.
type File struct {
	Path      string `json:"path"`
	OldPath   string `json:"old_path,omitempty"`
	Status    string `json:"status"` // added, modified, deleted, renamed, copied, type-changed
	Additions int    `json:"additions"`
	Deletions int    `json:"deletions"`
	Binary    bool   `json:"binary,omitempty"`
	// Omitted says why the file's patch is not in Patch.
	Omitted string `json:"omitted,omitempty"`
}

// rawEntry is one line of `git diff-tree --raw -z`.
type rawEntry struct {
	oldMode, newMode string
	oldID, newID     string
	status           byte
	path, oldPath    string
}

func parseRaw(out string) []rawEntry {
	var entries []rawEntry
	fields := strings.Split(out, "\x00")
	for i := 0; i < len(fields); i++ {
		head := fields[i]
		if !strings.HasPrefix(head, ":") {
			continue
		}
		parts := strings.Fields(strings.TrimPrefix(head, ":"))
		if len(parts) < 5 || i+1 >= len(fields) {
			break
		}
		e := rawEntry{oldMode: parts[0], newMode: parts[1], oldID: parts[2], newID: parts[3], status: parts[4][0]}
		i++
		e.path = fields[i]
		if (e.status == 'R' || e.status == 'C') && i+1 < len(fields) {
			e.oldPath, e.path = e.path, fields[i+1]
			i++
		}
		entries = append(entries, e)
	}
	return entries
}

var statusNames = map[byte]string{
	'A': "added", 'M': "modified", 'D': "deleted", 'R': "renamed", 'C': "copied", 'T': "type-changed",
}

// diffTrees reads the change from base to target.
func (s *Service) diffTrees(ctx context.Context, r repo, base, target string) ([]File, string, string, error) {
	git := r.git()
	raw, err := git.run(ctx, "diff-tree", "-r", "-z", "--raw", "-M", "--no-abbrev", base, target)
	if err != nil {
		return nil, "", "", err
	}
	entries := parseRaw(raw.out)
	numstat, err := git.run(ctx, "diff-tree", "-r", "-z", "--numstat", "-M", base, target)
	if err != nil {
		return nil, "", "", err
	}
	counts := parseNumstat(numstat.out)
	sizes := r.blobSizes(ctx, entries)
	files := make([]File, 0, len(entries))
	var exclude []string
	for i, e := range entries {
		f := File{Path: e.path, OldPath: e.oldPath, Status: statusNames[e.status]}
		if f.Status == "" {
			f.Status = string(e.status)
		}
		if i < len(counts) {
			f.Additions, f.Deletions, f.Binary = counts[i].add, counts[i].del, counts[i].binary
		}
		switch {
		case e.oldMode == "160000" || e.newMode == "160000":
			f.Omitted = "a submodule: only its commit changed"
		case max(sizes[e.oldID], sizes[e.newID]) > s.maxPatchFileBytes:
			f.Omitted = fmt.Sprintf("larger than %d bytes; its patch is left out", s.maxPatchFileBytes)
		}
		if f.Omitted != "" {
			exclude = append(exclude, ":(exclude,literal)"+e.path)
			if e.oldPath != "" {
				exclude = append(exclude, ":(exclude,literal)"+e.oldPath)
			}
		}
		files = append(files, f)
	}
	if len(entries) == 0 {
		return files, "", "", nil
	}
	args := []string{
		"-c", "diff.noprefix=false", "-c", "diff.mnemonicPrefix=false",
		"diff", "--no-color", "--no-ext-diff", "--no-textconv", "-M", base, target, "--", ":/",
	}
	patch, err := gitCmd{dir: r.top, limit: s.maxPatchBytes}.run(ctx, append(args, exclude...)...)
	if err != nil {
		return nil, "", "", err
	}
	truncated := ""
	if patch.cut {
		truncated = fmt.Sprintf("the patch stops at %d bytes; every changed file is still listed", s.maxPatchBytes)
	}
	return files, patch.out, truncated, nil
}

type numstatEntry struct {
	add, del int
	binary   bool
}

// parseNumstat reads `--numstat -z`: "add\tdel\tpath\0", or for a rename
// "add\tdel\t\0old\0new\0".
func parseNumstat(out string) []numstatEntry {
	var entries []numstatEntry
	fields := strings.Split(out, "\x00")
	for i := 0; i < len(fields); i++ {
		parts := strings.SplitN(fields[i], "\t", 3)
		if len(parts) != 3 {
			continue
		}
		e := numstatEntry{}
		if parts[0] == "-" && parts[1] == "-" {
			e.binary = true
		} else {
			e.add, _ = strconv.Atoi(parts[0])
			e.del, _ = strconv.Atoi(parts[1])
		}
		if parts[2] == "" {
			i += 2 // the old and new paths of a rename follow
		}
		entries = append(entries, e)
	}
	return entries
}

// blobSizes looks up the sizes of the entries' blobs.
func (r repo) blobSizes(ctx context.Context, entries []rawEntry) map[string]int64 {
	sizes := map[string]int64{}
	var ids []string
	for _, e := range entries {
		for _, pair := range [][2]string{{e.oldMode, e.oldID}, {e.newMode, e.newID}} {
			if pair[0] != "160000" && strings.Trim(pair[1], "0") != "" {
				ids = append(ids, pair[1])
			}
		}
	}
	if len(ids) == 0 {
		return sizes
	}
	out, err := gitCmd{dir: r.top, stdin: []byte(strings.Join(ids, "\n") + "\n")}.run(ctx, "cat-file", "--batch-check=%(objectname) %(objectsize)")
	if err != nil {
		return sizes
	}
	for _, line := range strings.Split(out.out, "\n") {
		id, size, ok := strings.Cut(line, " ")
		if n, err := strconv.ParseInt(size, 10, 64); ok && err == nil {
			sizes[id] = n
		}
	}
	return sizes
}
