package workspace

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// readArchive returns the files in a .tar.gz by base name.
func readArchive(t *testing.T, path string) map[string][]byte {
	t.Helper()
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	zipped, err := gzip.NewReader(file)
	if err != nil {
		t.Fatal(err)
	}
	files := map[string][]byte{}
	archive := tar.NewReader(zipped)
	for {
		header, err := archive.Next()
		if err == io.EOF {
			return files
		}
		if err != nil {
			t.Fatal(err)
		}
		data, _ := io.ReadAll(archive)
		files[filepath.Base(header.Name)] = data
	}
}

func TestRemoveTicketFolderArchivesWhatExistsOnlyThere(t *testing.T) {
	ctx := context.Background()
	// A shared project the worker made a worktree of, and an upstream the
	// worker cloned.
	project := initGitRepository(t)
	upstream := initGitRepository(t)
	folder := filepath.Join(t.TempDir(), "tkt_1")
	if err := os.MkdirAll(folder, 0o755); err != nil {
		t.Fatal(err)
	}

	clone := filepath.Join(folder, "clone")
	gitRun(t, folder, "clone", "-q", upstream, clone)
	gitRun(t, clone, "config", "user.email", "agentmux@example.test")
	gitRun(t, clone, "config", "user.name", "AgentMux Test")
	if err := os.WriteFile(filepath.Join(clone, "fix.txt"), []byte("fix"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitRun(t, clone, "add", "fix.txt")
	gitRun(t, clone, "commit", "-q", "-m", "local only")
	local := gitRun(t, clone, "rev-parse", "HEAD")
	if err := os.WriteFile(filepath.Join(clone, "README.md"), []byte("edited"), 0o644); err != nil {
		t.Fatal(err)
	}

	tree := filepath.Join(folder, "review")
	gitRun(t, project, "worktree", "add", "-q", "-b", "review/tkt_1", tree)
	if err := os.WriteFile(filepath.Join(tree, "notes.txt"), []byte("notes"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitRun(t, tree, "add", "notes.txt")
	gitRun(t, tree, "commit", "-q", "-m", "review notes")
	reviewed := gitRun(t, tree, "rev-parse", "HEAD")
	if err := os.MkdirAll(filepath.Join(folder, "build"), 0o755); err != nil {
		t.Fatal(err)
	}

	archive := filepath.Join(t.TempDir(), "archive", "tkt_1.tar.gz")
	if err := os.MkdirAll(filepath.Dir(archive), 0o700); err != nil {
		t.Fatal(err)
	}
	removal, err := RemoveTicketFolder(ctx, folder, archive)
	if err != nil {
		t.Fatal(err)
	}
	if !removal.Removed || removal.Archive != archive || removal.Repositories != 2 || removal.Patches != 1 || removal.Commits < 1 {
		t.Fatalf("removal = %+v", removal)
	}
	if _, err := os.Lstat(folder); !os.IsNotExist(err) {
		t.Fatalf("the folder is gone: %v", err)
	}
	if got := gitRun(t, project, "rev-parse", "review/tkt_1"); got != reviewed {
		t.Fatalf("the worktree's branch stays in its repository: %s != %s", got, reviewed)
	}
	if list := gitRun(t, project, "worktree", "list", "--porcelain"); strings.Contains(list, "tkt_1") {
		t.Fatalf("the repository forgets the worktree:\n%s", list)
	}

	files := readArchive(t, archive)
	var manifest struct {
		Repositories []ticketFolderEntry `json:"repositories"`
	}
	if err := json.Unmarshal(files["MANIFEST.json"], &manifest); err != nil {
		t.Fatalf("manifest: %v (%v)", err, files)
	}
	var cloneEntry *ticketFolderEntry
	for i := range manifest.Repositories {
		if manifest.Repositories[i].Path == "clone" {
			cloneEntry = &manifest.Repositories[i]
		}
	}
	if cloneEntry == nil || cloneEntry.Bundle == "" || cloneEntry.Patch == "" || cloneEntry.Commits != 1 || cloneEntry.Head != local {
		t.Fatalf("clone entry = %+v", cloneEntry)
	}
	if !strings.Contains(string(files[cloneEntry.Patch]), "edited") {
		t.Fatalf("the patch holds the uncommitted change:\n%s", files[cloneEntry.Patch])
	}

	// The bundle brings the local-only commit back into a fresh clone.
	bundle := filepath.Join(t.TempDir(), "clone.bundle")
	if err := os.WriteFile(bundle, files[cloneEntry.Bundle], 0o600); err != nil {
		t.Fatal(err)
	}
	restored := filepath.Join(t.TempDir(), "restored")
	gitRun(t, filepath.Dir(restored), "clone", "-q", upstream, restored)
	gitRun(t, restored, "fetch", "-q", bundle, "HEAD:refs/heads/restored")
	if got := gitRun(t, restored, "rev-parse", "restored"); got != local {
		t.Fatalf("restored %s, want %s", got, local)
	}
}

func TestRemoveTicketFolderWritesNoArchiveWhenNothingIsOnlyThere(t *testing.T) {
	upstream := initGitRepository(t)
	folder := filepath.Join(t.TempDir(), "tkt_2")
	if err := os.MkdirAll(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	gitRun(t, folder, "clone", "-q", upstream, filepath.Join(folder, "clone"))
	if err := os.WriteFile(filepath.Join(folder, "download.bin"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	archive := filepath.Join(t.TempDir(), "tkt_2.tar.gz")
	removal, err := RemoveTicketFolder(context.Background(), folder, archive)
	if err != nil || !removal.Removed || removal.Archive != "" {
		t.Fatalf("removal = %+v, %v", removal, err)
	}
	if _, err := os.Stat(archive); !os.IsNotExist(err) {
		t.Fatalf("no archive: %v", err)
	}
	if _, err := os.Lstat(folder); !os.IsNotExist(err) {
		t.Fatalf("the folder is gone: %v", err)
	}
	// A folder that is already gone counts as removed.
	if removal, err := RemoveTicketFolder(context.Background(), folder, archive); err != nil || !removal.Removed {
		t.Fatalf("again = %+v, %v", removal, err)
	}
}

func TestRemoveTicketFolderRefusesAnArchiveInsideIt(t *testing.T) {
	folder := t.TempDir()
	if _, err := RemoveTicketFolder(context.Background(), folder, filepath.Join(folder, "a.tar.gz")); err == nil {
		t.Fatal("an archive inside the folder would be deleted with it")
	}
	if _, err := os.Stat(folder); err != nil {
		t.Fatalf("the folder stays: %v", err)
	}
}

func TestPruneTicketFolderArchives(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC)
	for name, age := range map[string]time.Duration{"old.tar.gz": 100 * 24 * time.Hour, "new.tar.gz": time.Hour, "old.txt": 100 * 24 * time.Hour} {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, now.Add(-age), now.Add(-age)); err != nil {
			t.Fatal(err)
		}
	}
	if pruned := PruneTicketFolderArchives(dir, 90*24*time.Hour, now); pruned != 1 {
		t.Fatalf("pruned %d", pruned)
	}
	for name, want := range map[string]bool{"old.tar.gz": false, "new.tar.gz": true, "old.txt": true} {
		if _, err := os.Stat(filepath.Join(dir, name)); (err == nil) != want {
			t.Fatalf("%s exists = %v, want %v", name, err == nil, want)
		}
	}
}
