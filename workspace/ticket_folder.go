package workspace

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// A ticket folder is a directory a worker that shares its Agent's directory
// with other Tickets is given for one Ticket's own files: the clones,
// worktrees, downloads, builds and evidence it makes. It belongs to the
// Ticket, so it can be removed once the Ticket is done, which a shared
// directory never can.
//
// RemoveTicketFolder saves what exists nowhere else first. Every git
// repository in the folder is looked at:
//
//   - commits on no remote, from its branches and HEAD, go into a git bundle;
//   - a repository with no remote at all is bundled whole when it is small;
//   - changes to tracked files that were never committed go into a patch.
//
// The bundles and patches are archived together in one .tar.gz with a
// MANIFEST.json. Files git does not track (builds, caches, downloads) are not
// saved. A linked worktree whose repository is outside the folder is removed
// through that repository, so its branch stays there.

const (
	// maxNoRemoteBundle bounds a repository with no remote that is bundled
	// whole; a bigger one is usually an unpacked package, and is named in the
	// manifest instead.
	maxNoRemoteBundle = 100 << 20
	// maxTicketFolderPatch bounds one repository's uncommitted diff.
	maxTicketFolderPatch = 50 << 20
	// maxRepositoryDepth is how deep below the folder repositories are looked
	// for.
	maxRepositoryDepth = 4
)

// TicketFolderRemoval is what RemoveTicketFolder did.
type TicketFolderRemoval struct {
	Removed bool `json:"removed"`
	// Archive is the archive written, empty when nothing needed saving.
	Archive string `json:"archive,omitempty"`
	// Commits counts the commits saved in bundles, Patches the repositories
	// whose uncommitted changes were saved, and Repositories the
	// repositories found.
	Commits      int `json:"commits,omitempty"`
	Patches      int `json:"patches,omitempty"`
	Repositories int `json:"repositories,omitempty"`
}

// ticketFolderEntry is one repository in an archive's MANIFEST.json.
type ticketFolderEntry struct {
	Path    string `json:"path"`
	Branch  string `json:"branch,omitempty"`
	Head    string `json:"head,omitempty"`
	Bundle  string `json:"bundle,omitempty"`
	Commits int    `json:"commits,omitempty"`
	Patch   string `json:"patch,omitempty"`
	Note    string `json:"note,omitempty"`
}

// RemoveTicketFolder deletes dir after saving what exists only there into
// archive, a .tar.gz path outside dir that is written only when something
// needs saving. A missing dir is not an error.
//
// Callers make sure nothing is working in dir.
func RemoveTicketFolder(ctx context.Context, dir, archive string) (TicketFolderRemoval, error) {
	dir = filepath.Clean(dir)
	info, err := os.Lstat(dir)
	if errors.Is(err, os.ErrNotExist) {
		return TicketFolderRemoval{Removed: true}, nil
	}
	if err != nil {
		return TicketFolderRemoval{}, err
	}
	if !info.IsDir() {
		return TicketFolderRemoval{}, fmt.Errorf("%s is not a directory", dir)
	}
	if archive == "" || pathContainedBy(dir, archive) {
		return TicketFolderRemoval{}, fmt.Errorf("the archive must be outside %s", dir)
	}
	stage, err := os.MkdirTemp(filepath.Dir(archive), ".ticket-folder-*")
	if err != nil {
		return TicketFolderRemoval{}, fmt.Errorf("create the archive's staging directory: %w", err)
	}
	defer os.RemoveAll(stage)

	var result TicketFolderRemoval
	var entries []ticketFolderEntry
	// Repositories outside the folder whose worktrees are inside it. They
	// are removed through those repositories once everything is saved, since
	// a worktree can hold repositories of its own.
	outside := map[string][]string{}
	for _, repo := range repositoriesIn(dir) {
		if ctx.Err() != nil {
			return TicketFolderRemoval{}, ctx.Err()
		}
		result.Repositories++
		entry, common := saveRepository(ctx, dir, repo, stage)
		if common != "" && !pathContainedBy(dir, common) {
			outside[common] = append(outside[common], repo)
		}
		result.Commits += entry.Commits
		if entry.Patch != "" {
			result.Patches++
		}
		if entry.Bundle != "" || entry.Patch != "" || entry.Note != "" {
			entries = append(entries, entry)
		}
	}
	if entries != nil {
		manifest, _ := json.MarshalIndent(map[string]any{
			"folder": dir, "saved_at": time.Now().UTC(), "repositories": entries,
		}, "", "  ")
		if err := os.WriteFile(filepath.Join(stage, "MANIFEST.json"), append(manifest, '\n'), 0o600); err != nil {
			return TicketFolderRemoval{}, err
		}
		if err := writeTarGz(archive, stage, strings.TrimSuffix(filepath.Base(archive), ".tar.gz")); err != nil {
			return TicketFolderRemoval{}, fmt.Errorf("write the archive: %w", err)
		}
		result.Archive = archive
	}
	for common, repos := range outside {
		for _, repo := range repos {
			if worktreeOf(ctx, common, repo) {
				// Its branch and commits stay in the repository.
				_, _ = gitOutput(ctx, filepath.Dir(common), "worktree", "remove", "--force", "--force", repo)
			}
		}
	}
	if err := os.RemoveAll(dir); err != nil {
		return result, fmt.Errorf("remove %s: %w", dir, err)
	}
	for common := range outside {
		_, _ = gitOutput(ctx, filepath.Dir(common), "worktree", "prune")
	}
	result.Removed = true
	return result, nil
}

// saveRepository writes repo's local-only commits and uncommitted changes
// into stage, and returns what it saved with the repository's shared git
// directory.
func saveRepository(ctx context.Context, folder, repo, stage string) (ticketFolderEntry, string) {
	rel, _ := filepath.Rel(folder, repo)
	entry := ticketFolderEntry{Path: filepath.ToSlash(rel)}
	if entry.Path == "." {
		entry.Path = ""
	}
	key := strings.NewReplacer("/", "__", "\\", "__").Replace(entry.Path)
	if key == "" {
		key = "folder"
	}
	common, err := gitCommonDir(ctx, repo)
	if err != nil {
		entry.Note = "not a readable git repository"
		return entry, ""
	}
	entry.Head, _ = gitOutput(ctx, repo, "rev-parse", "--verify", "--quiet", "HEAD")
	if entry.Head == "" {
		return ticketFolderEntry{Path: entry.Path}, common // No commits yet.
	}
	entry.Branch, _ = gitOutput(ctx, repo, "rev-parse", "--abbrev-ref", "HEAD")
	linked := !samePath(common, filepath.Join(repo, ".git"))
	remotes, _ := gitOutput(ctx, repo, "remote")
	bundle := filepath.Join(stage, key+".bundle")
	switch {
	case strings.TrimSpace(remotes) != "":
		refs := []string{"HEAD"}
		if !linked {
			refs = []string{"--branches", "HEAD"}
		}
		count, _ := gitOutput(ctx, repo, append(append([]string{"rev-list", "--count"}, refs...), "--not", "--remotes")...)
		if n, _ := strconv.Atoi(count); n > 0 {
			if _, err := gitOutput(ctx, repo, append(append([]string{"bundle", "create", bundle}, refs...), "--not", "--remotes")...); err == nil {
				entry.Bundle, entry.Commits = filepath.Base(bundle), n
			} else {
				entry.Note = "its local-only commits could not be bundled"
			}
		}
	case linked && !pathContainedBy(folder, common):
		// The repository outside the folder keeps the branch; only a
		// detached HEAD would be lost.
		if entry.Branch == "HEAD" {
			if _, err := gitOutput(ctx, repo, "bundle", "create", bundle, "HEAD"); err == nil {
				entry.Bundle = filepath.Base(bundle)
			}
		}
	case !linked:
		if size := directorySize(common); size > maxNoRemoteBundle {
			entry.Note = fmt.Sprintf("no remote, and its history (%d MB) is too big to keep", size>>20)
		} else if _, err := gitOutput(ctx, repo, "bundle", "create", bundle, "--all"); err == nil {
			entry.Bundle = filepath.Base(bundle)
			count, _ := gitOutput(ctx, repo, "rev-list", "--count", "--all")
			entry.Commits, _ = strconv.Atoi(count)
		}
	}
	if patch := uncommittedPatch(ctx, repo); len(patch) > 0 {
		if len(patch) > maxTicketFolderPatch {
			entry.Note = strings.TrimPrefix(entry.Note+"; ", "; ") + fmt.Sprintf("uncommitted changes (%d MB) too big to keep", len(patch)>>20)
		} else if os.WriteFile(filepath.Join(stage, key+".patch"), patch, 0o600) == nil {
			entry.Patch = key + ".patch"
		}
	}
	return entry, common
}

// uncommittedPatch is the diff of tracked files against HEAD.
func uncommittedPatch(ctx context.Context, repo string) []byte {
	status, err := gitOutput(ctx, repo, "status", "--porcelain", "--untracked-files=no")
	if err != nil || status == "" {
		return nil
	}
	command := exec.CommandContext(ctx, "git", "-C", repo, "diff", "HEAD", "--binary")
	output, err := command.Output()
	if err != nil {
		return nil
	}
	return output
}

// worktreeOf reports whether repo is one of the linked worktrees of the
// repository whose shared git directory is common.
func worktreeOf(ctx context.Context, common, repo string) bool {
	list, err := gitOutput(ctx, filepath.Dir(common), "worktree", "list", "--porcelain")
	if err != nil {
		return false
	}
	for _, line := range strings.Split(list, "\n") {
		if path, ok := strings.CutPrefix(line, "worktree "); ok && samePath(path, repo) {
			return true
		}
	}
	return false
}

// repositoriesIn finds git repositories and worktrees at or below dir, a
// repository before the ones nested in it, skipping dependency folders.
func repositoriesIn(dir string) []string {
	var found []string
	var walk func(path string, depth int)
	walk = func(path string, depth int) {
		if _, err := os.Lstat(filepath.Join(path, ".git")); err == nil {
			found = append(found, path)
		}
		if depth >= maxRepositoryDepth {
			return
		}
		children, err := os.ReadDir(path)
		if err != nil {
			return
		}
		for _, child := range children {
			switch child.Name() {
			case ".git", "node_modules", ".venv", "venv", "__pycache__":
				continue
			}
			if child.IsDir() && child.Type()&os.ModeSymlink == 0 {
				walk(filepath.Join(path, child.Name()), depth+1)
			}
		}
	}
	walk(dir, 0)
	return found
}

func directorySize(dir string) int64 {
	var size int64
	_ = filepath.WalkDir(dir, func(_ string, entry os.DirEntry, err error) error {
		if err == nil && entry.Type().IsRegular() {
			if info, err := entry.Info(); err == nil {
				size += info.Size()
			}
		}
		return nil
	})
	return size
}

// writeTarGz archives the files directly in dir under prefix/ and moves the
// result into place only once it is complete.
func writeTarGz(target, dir, prefix string) error {
	partial, err := os.CreateTemp(filepath.Dir(target), ".partial-*.tar.gz")
	if err != nil {
		return err
	}
	defer os.Remove(partial.Name())
	zipped := gzip.NewWriter(partial)
	archive := tar.NewWriter(zipped)
	files, err := os.ReadDir(dir)
	if err != nil {
		partial.Close()
		return err
	}
	for _, file := range files {
		if !file.Type().IsRegular() {
			continue
		}
		if err := addTarFile(archive, filepath.Join(dir, file.Name()), prefix+"/"+file.Name()); err != nil {
			partial.Close()
			return err
		}
	}
	if err := archive.Close(); err != nil {
		partial.Close()
		return err
	}
	if err := zipped.Close(); err != nil {
		partial.Close()
		return err
	}
	if err := partial.Chmod(0o600); err != nil {
		partial.Close()
		return err
	}
	if err := partial.Close(); err != nil {
		return err
	}
	return os.Rename(partial.Name(), target)
}

func addTarFile(archive *tar.Writer, path, name string) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return err
	}
	header, err := tar.FileInfoHeader(info, "")
	if err != nil {
		return err
	}
	header.Name = name
	if err := archive.WriteHeader(header); err != nil {
		return err
	}
	_, err = io.Copy(archive, file)
	return err
}

// PruneTicketFolderArchives deletes archives in dir older than maxAge.
func PruneTicketFolderArchives(dir string, maxAge time.Duration, now time.Time) int {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0
	}
	pruned := 0
	for _, entry := range entries {
		if !entry.Type().IsRegular() || !strings.HasSuffix(entry.Name(), ".tar.gz") {
			continue
		}
		info, err := entry.Info()
		if err == nil && now.Sub(info.ModTime()) > maxAge && os.Remove(filepath.Join(dir, entry.Name())) == nil {
			pruned++
		}
	}
	return pruned
}
