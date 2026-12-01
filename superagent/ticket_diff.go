package superagent

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/wangning19940904/AgentMux/core"
)

// A Ticket's change as the Console shows it, for a person to read and leave
// notes on (review_notes.go). It is read from the worker's directory on this
// machine, without touching the worker's index or files: the committed work
// against the Ticket's base, plus what is not committed yet, untracked files
// included. A remote worker's directory is not on this machine, so its change
// cannot be shown here.

const (
	maxDiffBytes     = 400_000
	maxDiffFiles     = 200
	maxUntrackedSize = 100_000
	diffTimeout      = 30 * time.Second
)

// TicketDiff is a Ticket's change. Unavailable says why there is none to
// show; Truncated says the change was cut short.
type TicketDiff struct {
	TicketID    string     `json:"ticket_id"`
	Base        string     `json:"base,omitempty"`
	Head        string     `json:"head,omitempty"`
	Files       []DiffFile `json:"files"`
	Truncated   bool       `json:"truncated,omitempty"`
	Unavailable string     `json:"unavailable,omitempty"`
}

// DiffFile is one file's change.
type DiffFile struct {
	Path   string     `json:"path"`
	Status string     `json:"status"` // modified, added, deleted, renamed
	Hunks  []DiffHunk `json:"hunks"`
	Binary bool       `json:"binary,omitempty"`
}

// DiffHunk is one stretch of change with its context.
type DiffHunk struct {
	Header string     `json:"header"`
	Lines  []DiffLine `json:"lines"`
}

// DiffLine is one line: Kind is "context", "add" or "del", with its numbers
// in the old and new versions (0 where it has none).
type DiffLine struct {
	Kind string `json:"kind"`
	Old  int    `json:"old,omitempty"`
	New  int    `json:"new,omitempty"`
	Text string `json:"text"`
}

// TicketDiff reads a Ticket's change.
func (s *Service) TicketDiff(ctx context.Context, ticketID string) (TicketDiff, error) {
	ticket, err := s.store.GetSuperAgentTicket(ctx, ticketID)
	if err != nil {
		return TicketDiff{}, err
	}
	if ticket == nil {
		return TicketDiff{}, ErrNotFound
	}
	out := TicketDiff{TicketID: ticket.ID, Files: []DiffFile{}}
	if ticket.Worker.HostID != "" {
		out.Unavailable = "its worker runs on another machine, whose files this machine cannot read"
		return out, nil
	}
	dir, err := s.ticketWorkDir(ctx, *ticket)
	if err != nil || dir == "" {
		out.Unavailable = "its worker's directory is not known on this machine"
		return out, nil
	}
	ctx, cancel := context.WithTimeout(ctx, diffTimeout)
	defer cancel()
	top, err := git(ctx, dir, "rev-parse", "--show-toplevel")
	if err != nil {
		out.Unavailable = "its worker's directory is not a git repository"
		return out, nil
	}
	head, err := git(ctx, top, "rev-parse", "HEAD")
	if err != nil {
		out.Unavailable = "its repository has no commit yet"
		return out, nil
	}
	out.Head, out.Base = head, s.diffBase(ctx, *ticket, top, head)
	patch, err := git(ctx, top, "-c", "core.quotepath=off", "diff", "--no-color", "--no-ext-diff", "-M", out.Base)
	if err != nil {
		return out, err
	}
	untracked, _ := git(ctx, top, "-c", "core.quotepath=off", "ls-files", "--others", "--exclude-standard")
	for _, name := range strings.Split(untracked, "\n") {
		if name = strings.TrimSpace(name); name == "" || len(patch) > maxDiffBytes {
			continue
		}
		info, err := os.Lstat(filepath.Join(top, name))
		if err != nil || !info.Mode().IsRegular() || info.Size() > maxUntrackedSize {
			continue
		}
		// --no-index exits 1 when the files differ, which they do.
		added, _ := gitAllowDiff(ctx, top, "diff", "--no-color", "--no-index", "--", "/dev/null", name)
		patch += "\n" + added
	}
	if len(patch) > maxDiffBytes {
		patch, out.Truncated = patch[:maxDiffBytes], true
	}
	out.Files = parseUnifiedDiff(patch)
	if len(out.Files) > maxDiffFiles {
		out.Files, out.Truncated = out.Files[:maxDiffFiles], true
	}
	return out, nil
}

// ticketWorkDir is the directory the Ticket's worker works in here.
func (s *Service) ticketWorkDir(ctx context.Context, ticket core.SuperAgentTicket) (string, error) {
	placement, err := s.placeTicket(ctx, ticket)
	if err != nil {
		return "", err
	}
	if dir := firstNonEmpty(placement.WorkDir, placement.ConversationDir); dir != "" {
		return dir, nil
	}
	if ticket.Workspace != nil && ticket.Workspace.Dir != "" && ticket.Worker.HostID == "" {
		return ticket.Workspace.Dir, nil
	}
	return "", nil
}

// diffBase is the commit the change is measured from: where the work left
// its base Ticket's last commit, or the repository's main checkout. Failing
// both, it is HEAD, so the uncommitted work is what is shown.
func (s *Service) diffBase(ctx context.Context, ticket core.SuperAgentTicket, top, head string) string {
	from := s.baseCommit(ctx, ticket)
	if from == "" {
		if common, err := git(ctx, top, "rev-parse", "--path-format=absolute", "--git-common-dir"); err == nil {
			from, _ = git(ctx, "", "--git-dir="+common, "rev-parse", "HEAD")
		}
	}
	if from != "" {
		if base, err := git(ctx, top, "merge-base", head, from); err == nil && base != "" {
			return base
		}
	}
	return head
}

// gitAllowDiff runs a git diff that exits 1 when there are differences.
func gitAllowDiff(ctx context.Context, dir string, args ...string) (string, error) {
	return gitOutput(ctx, dir, args...)
}

// parseUnifiedDiff reads git's unified diff into files, hunks and lines.
func parseUnifiedDiff(patch string) []DiffFile {
	files := []DiffFile{}
	var file *DiffFile
	var hunk *DiffHunk
	oldLine, newLine := 0, 0
	flush := func() {
		if file != nil {
			if hunk != nil {
				file.Hunks = append(file.Hunks, *hunk)
			}
			files = append(files, *file)
		}
		file, hunk = nil, nil
	}
	for _, line := range strings.Split(patch, "\n") {
		switch {
		case strings.HasPrefix(line, "diff --git "):
			flush()
			file = &DiffFile{Status: "modified", Hunks: []DiffHunk{}}
			if fields := strings.SplitN(strings.TrimPrefix(line, "diff --git "), " b/", 2); len(fields) == 2 {
				file.Path = fields[1]
			}
		case file == nil:
		case strings.HasPrefix(line, "new file mode"):
			file.Status = "added"
		case strings.HasPrefix(line, "deleted file mode"):
			file.Status = "deleted"
		case strings.HasPrefix(line, "rename to "):
			file.Status, file.Path = "renamed", strings.TrimPrefix(line, "rename to ")
		case strings.HasPrefix(line, "Binary files "):
			file.Binary = true
		case strings.HasPrefix(line, "+++ "):
			if path := strings.TrimPrefix(line, "+++ "); path != "/dev/null" {
				file.Path = strings.TrimPrefix(path, "b/")
			}
		case strings.HasPrefix(line, "--- "):
		case strings.HasPrefix(line, "@@"):
			if hunk != nil {
				file.Hunks = append(file.Hunks, *hunk)
			}
			hunk = &DiffHunk{Header: line, Lines: []DiffLine{}}
			oldLine, newLine = hunkStarts(line)
		case hunk == nil:
		case strings.HasPrefix(line, "+"):
			hunk.Lines = append(hunk.Lines, DiffLine{Kind: "add", New: newLine, Text: line[1:]})
			newLine++
		case strings.HasPrefix(line, "-"):
			hunk.Lines = append(hunk.Lines, DiffLine{Kind: "del", Old: oldLine, Text: line[1:]})
			oldLine++
		case strings.HasPrefix(line, " "):
			hunk.Lines = append(hunk.Lines, DiffLine{Kind: "context", Old: oldLine, New: newLine, Text: line[1:]})
			oldLine++
			newLine++
		}
	}
	flush()
	return files
}

// hunkStarts reads "@@ -a,b +c,d @@" into a and c.
func hunkStarts(header string) (int, int) {
	fields := strings.Fields(header)
	start := func(field, sign string) int {
		value, _, _ := strings.Cut(strings.TrimPrefix(field, sign), ",")
		number, _ := strconv.Atoi(value)
		return number
	}
	if len(fields) < 3 {
		return 0, 0
	}
	return start(fields[1], "-"), start(fields[2], "+")
}

// gitOutput runs git and returns its output even when it exits non-zero.
func gitOutput(ctx context.Context, dir string, args ...string) (string, error) {
	output, err := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...).Output()
	if len(output) > 0 {
		return string(output), nil
	}
	if err != nil {
		return "", fmt.Errorf("git %s: %w", strings.Join(args[:min(2, len(args))], " "), err)
	}
	return string(output), nil
}
