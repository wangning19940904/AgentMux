package workspace

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/wangning19940904/AgentMux/core"
	"github.com/wangning19940904/AgentMux/internal/procutil"
)

// CommandApprovals answers whether an administrator approved a project
// command for a repository. It only reads: approvals are recorded by the
// store through the CLI and the administrator API, and nothing an agent can
// reach writes them (internal/archguard keeps it that way).
type CommandApprovals interface {
	// WorktreeCommandApproved reports whether the command whose digest is
	// commandSHA256 is approved for repository, a shared git directory.
	WorktreeCommandApproved(ctx context.Context, repository, commandSHA256 string) (bool, error)
}

// CommandDigest is what an approval is of: the hex SHA-256 of the exact
// command text, so one changed character needs a new approval.
func CommandDigest(command string) string {
	digest := sha256.Sum256([]byte(command))
	return hex.EncodeToString(digest[:])
}

// Project command kinds.
const (
	ProjectSetup    = "setup"
	ProjectTeardown = "teardown"
)

// Outcomes of a project command run and of each of its steps.
const (
	// CommandsOK: every command ran and exited 0.
	CommandsOK = "ok"
	// CommandsNotApproved: a command is not approved for the repository as it
	// is written now, so none ran.
	CommandsNotApproved = "not_approved"
	// CommandsFailed: a command exited with an error or could not start;
	// the commands after it did not run.
	CommandsFailed = "failed"
	// CommandsTimedOut: a command ran out of time and was stopped with its
	// child processes; the commands after it did not run.
	CommandsTimedOut = "timed_out"
	// CommandsInvalidFile: the project file could not be read, so nothing ran.
	CommandsInvalidFile = "invalid_file"
	// CommandNotRun is a step's status when an earlier step failed or another
	// step was not approved.
	CommandNotRun = "not_run"
)

// maxCommandOutput is how much of a command's output a record keeps: the
// end of it, where errors are.
const maxCommandOutput = 64 << 10

// ProjectCommandRecord is what running a project file's setup or teardown
// did. Setup records are written to .agentmux/setup.json in the worktree,
// teardown records into the note left where the worktree was removed.
type ProjectCommandRecord struct {
	Kind string `json:"kind"`
	// Repository is the shared git directory approvals are keyed by.
	Repository string `json:"repository"`
	// ProjectFile is the file the commands were read from, in the base
	// checkout.
	ProjectFile string               `json:"project_file"`
	Worktree    string               `json:"worktree"`
	Status      string               `json:"status"`
	Note        string               `json:"note,omitempty"`
	Steps       []ProjectCommandStep `json:"steps,omitempty"`
	StartedAt   time.Time            `json:"started_at"`
	FinishedAt  time.Time            `json:"finished_at"`
}

// ProjectCommandStep is one command of a record.
type ProjectCommandStep struct {
	Command  string `json:"command"`
	SHA256   string `json:"sha256"`
	Approved bool   `json:"approved"`
	Status   string `json:"status"`
	ExitCode *int   `json:"exit_code,omitempty"`
	// Output is the end of what the command wrote to stdout and stderr.
	Output     string `json:"output,omitempty"`
	Error      string `json:"error,omitempty"`
	DurationMS int64  `json:"duration_ms,omitempty"`
}

// setupRecordPath is where the setup record of a worktree is kept. It is
// under .agentmux/, which the worktree's removal treats as AgentMux's own.
func setupRecordPath(worktree string) string {
	return filepath.Join(worktree, ".agentmux", "setup.json")
}

// ReadSetupRecord returns the record of the setup that ran when the worktree
// was created.
func ReadSetupRecord(worktree string) (ProjectCommandRecord, bool) {
	data, err := os.ReadFile(setupRecordPath(filepath.Clean(worktree)))
	if err != nil {
		return ProjectCommandRecord{}, false
	}
	var record ProjectCommandRecord
	if json.Unmarshal(data, &record) != nil || record.Kind == "" {
		return ProjectCommandRecord{}, false
	}
	return record, true
}

// projectCommandRun is one run of a project file's commands.
type projectCommandRun struct {
	kind       string
	repository string // shared git directory
	checkout   string // the base checkout the project file is read from
	worktree   string
	branch     string
	approvals  CommandApprovals
}

// run reads the project file from the base checkout and runs the commands of
// its kind in the worktree. found is false when the file names no command of
// that kind, and nothing is recorded then. A command runs only when every
// command of the kind is approved as written; the first that fails or runs
// out of time stops the rest. None of it is an error: the record says what
// happened, and the caller carries on.
func (r projectCommandRun) run(ctx context.Context) (record ProjectCommandRecord, found bool) {
	record = ProjectCommandRecord{
		Kind: r.kind, Repository: r.repository, Worktree: r.worktree,
		ProjectFile: filepath.Join(r.checkout, ProjectFileName), StartedAt: time.Now().UTC(),
	}
	finish := func(status, note string) (ProjectCommandRecord, bool) {
		record.Status, record.Note, record.FinishedAt = status, note, time.Now().UTC()
		return record, true
	}
	file, exists, err := ReadProjectFile(r.checkout)
	if !exists {
		return ProjectCommandRecord{}, false
	}
	if err != nil {
		return finish(CommandsInvalidFile, err.Error())
	}
	commands := file.Setup
	if r.kind == ProjectTeardown {
		commands = file.Teardown
	}
	if len(commands) == 0 {
		return ProjectCommandRecord{}, false
	}
	var unapproved []string
	for _, command := range commands {
		step := ProjectCommandStep{Command: command, SHA256: CommandDigest(command), Status: CommandNotRun}
		if r.approvals != nil {
			approved, err := r.approvals.WorktreeCommandApproved(ctx, r.repository, step.SHA256)
			// An approval that cannot be read is not one.
			step.Approved = err == nil && approved
			if err != nil {
				step.Error = "could not read approvals: " + err.Error()
			}
		}
		if !step.Approved {
			step.Status = CommandsNotApproved
			unapproved = append(unapproved, command)
		}
		record.Steps = append(record.Steps, step)
	}
	if len(unapproved) > 0 {
		return finish(CommandsNotApproved, fmt.Sprintf(
			"%s: %d of %d %s commands are not approved for this repository as written, so none ran; an administrator can review and approve them with: amux worktrees approve %s",
			record.ProjectFile, len(unapproved), len(commands), r.kind, r.checkout))
	}
	env := append(os.Environ(),
		"AGENTMUX_PROJECT_COMMAND="+r.kind,
		"AGENTMUX_WORKTREE="+r.worktree,
		"AGENTMUX_WORKTREE_BRANCH="+r.branch,
		"AGENTMUX_REPOSITORY="+r.checkout,
	)
	for index := range record.Steps {
		step := &record.Steps[index]
		status := runProjectCommand(ctx, step, r.worktree, env, file.Timeout)
		if status != CommandsOK {
			return finish(status, fmt.Sprintf("%s command %d of %d %s", r.kind, index+1, len(commands), describeCommandStatus(status, file.Timeout)))
		}
	}
	return finish(CommandsOK, "")
}

func describeCommandStatus(status string, timeout time.Duration) string {
	if status == CommandsTimedOut {
		return fmt.Sprintf("ran out of its %s and was stopped; the rest did not run", timeout)
	}
	return "failed; the rest did not run"
}

// runProjectCommand runs one approved command in dir and fills in step.
func runProjectCommand(ctx context.Context, step *ProjectCommandStep, dir string, env []string, timeout time.Duration) string {
	argv, err := SplitCommand(step.Command)
	if err != nil {
		step.Status, step.Error = CommandsFailed, err.Error()
		return step.Status
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	// A bare program name is looked up on the daemon's PATH; one with a
	// slash is relative to the worktree.
	cmd := exec.CommandContext(runCtx, argv[0], argv[1:]...)
	cmd.Dir, cmd.Env = dir, env
	output := &tailBuffer{limit: maxCommandOutput}
	cmd.Stdout, cmd.Stderr = output, output
	procutil.Prepare(cmd)
	started := time.Now()
	err = cmd.Run()
	step.DurationMS = time.Since(started).Milliseconds()
	step.Output = output.String()
	if state := cmd.ProcessState; state != nil {
		code := state.ExitCode()
		step.ExitCode = &code
	}
	switch {
	case err == nil:
		step.Status = CommandsOK
	case errors.Is(runCtx.Err(), context.DeadlineExceeded) && ctx.Err() == nil:
		step.Status, step.Error = CommandsTimedOut, fmt.Sprintf("stopped after %s", timeout)
	default:
		step.Status, step.Error = CommandsFailed, err.Error()
		if ctx.Err() != nil {
			step.Error = "stopped: " + ctx.Err().Error()
		}
	}
	return step.Status
}

// tailBuffer keeps the last limit bytes written to it.
type tailBuffer struct {
	mu      sync.Mutex
	limit   int
	data    []byte
	dropped int
}

func (b *tailBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.data = append(b.data, p...)
	if over := len(b.data) - b.limit; over > 0 {
		b.dropped += over
		b.data = append(b.data[:0], b.data[over:]...)
	}
	return len(p), nil
}

func (b *tailBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.dropped > 0 {
		return fmt.Sprintf("[%d earlier bytes not kept]\n%s", b.dropped, b.data)
	}
	return string(b.data)
}

// RepositoryOf returns the shared git directory approvals are keyed by and
// the top of the checkout path is in.
func RepositoryOf(ctx context.Context, path string) (repository, checkout string, err error) {
	abs, err := normalizeWorkDir(path)
	if err != nil {
		return "", "", err
	}
	checkout, err = gitRepositoryRoot(ctx, abs)
	if err != nil {
		return "", "", err
	}
	repository, err = gitCommonDir(ctx, checkout)
	if err != nil {
		return "", "", err
	}
	return repository, checkout, nil
}

// ProjectCommandStatus is one command of a checkout's project file and
// whether it is approved.
type ProjectCommandStatus struct {
	Kind     string `json:"kind"`
	Command  string `json:"command"`
	SHA256   string `json:"sha256"`
	Approved bool   `json:"approved"`
}

// ProjectCommandsOf lists the commands of the project file in checkout with
// their approval for repository. It reports an unreadable file as an error.
func ProjectCommandsOf(ctx context.Context, approvals CommandApprovals, repository, checkout string) ([]ProjectCommandStatus, bool, error) {
	file, found, err := ReadProjectFile(checkout)
	if err != nil || !found {
		return nil, found, err
	}
	var out []ProjectCommandStatus
	for _, kind := range []string{ProjectSetup, ProjectTeardown} {
		commands := file.Setup
		if kind == ProjectTeardown {
			commands = file.Teardown
		}
		for _, command := range commands {
			status := ProjectCommandStatus{Kind: kind, Command: command, SHA256: CommandDigest(command)}
			if approvals != nil {
				approved, err := approvals.WorktreeCommandApproved(ctx, repository, status.SHA256)
				if err != nil {
					return nil, true, err
				}
				status.Approved = approved
			}
			out = append(out, status)
		}
	}
	return out, true, nil
}

// baseCheckoutOf finds the checkout a worktree's project file is read from
// when it is removed: for a conversation worktree the repository it was made
// beside (<repo>.agentmux-worktrees/<slug>), otherwise the repository's main
// checkout. Nothing recorded inside the worktree is trusted for this, since
// an agent may have changed it.
func baseCheckoutOf(ctx context.Context, worktree, repository string) string {
	parent := filepath.Dir(worktree)
	if root, ok := strings.CutSuffix(parent, conversationWorktreeRootSuffix); ok && root != "" {
		if common, err := gitCommonDir(ctx, root); err == nil && samePath(common, repository) && isGitWorktree(ctx, root) {
			return root
		}
	}
	output, err := gitOutput(ctx, repository, "worktree", "list", "--porcelain")
	if err != nil {
		return ""
	}
	first, _, _ := strings.Cut(output, "\n\n")
	path := ""
	for _, line := range strings.Split(first, "\n") {
		if value, ok := strings.CutPrefix(line, "worktree "); ok {
			path = value
		}
		if line == "bare" {
			return ""
		}
	}
	if path == "" || samePath(path, worktree) {
		return ""
	}
	return path
}

// startSetup runs setup in the background, for a caller that prepares the
// work directory under a lock (core.WorkspaceInitOptions.DeferSetup). The
// turn waits for it through WaitWorkspaceSetup once the lock is released, so
// other conversations do not wait for this one's setup. It runs to its own
// timeout even if the turn that started it ends.
func (i *Initializer) startSetup(ctx context.Context, worktree conversationWorktree) {
	done := make(chan struct{})
	i.setupMu.Lock()
	if i.setups == nil {
		i.setups = map[string]chan struct{}{}
	}
	i.setups[worktree.workDir] = done
	i.setupMu.Unlock()
	ctx = context.WithoutCancel(ctx)
	go func() {
		defer func() {
			i.setupMu.Lock()
			if i.setups[worktree.workDir] == done {
				delete(i.setups, worktree.workDir)
			}
			i.setupMu.Unlock()
			close(done)
		}()
		i.runSetup(ctx, worktree, &core.WorkspaceInitResult{})
	}()
}

// WaitWorkspaceSetup returns once the background setup of workDir, if one
// is running, is done, or when ctx ends.
func (i *Initializer) WaitWorkspaceSetup(ctx context.Context, workDir string) error {
	i.setupMu.Lock()
	done := i.setups[workDir]
	i.setupMu.Unlock()
	if done == nil {
		return nil
	}
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// runSetup runs the base checkout's setup commands in a worktree that was
// just created and records what happened in .agentmux/setup.json. A setup
// that is not approved, fails or runs out of time becomes a warning; the
// turn goes on in the worktree as it is.
func (i *Initializer) runSetup(ctx context.Context, worktree conversationWorktree, res *core.WorkspaceInitResult) {
	repository, err := gitCommonDir(ctx, worktree.checkout)
	if err != nil {
		res.Warnings = append(res.Warnings, "worktree setup skipped: "+err.Error())
		return
	}
	record, found := projectCommandRun{
		kind: ProjectSetup, repository: repository, checkout: worktree.checkout,
		worktree: worktree.top, branch: worktree.branch, approvals: i.Approvals,
	}.run(ctx)
	if !found {
		return
	}
	data, err := json.MarshalIndent(record, "", "  ")
	if err == nil {
		err = atomicWriteFile(setupRecordPath(worktree.top), append(data, '\n'), 0o600)
	}
	if err != nil {
		res.Warnings = append(res.Warnings, "record worktree setup: "+err.Error())
	} else {
		res.Updated = append(res.Updated, setupRecordPath(worktree.top))
	}
	if record.Status != CommandsOK {
		res.Warnings = append(res.Warnings, "worktree setup "+record.Status+": "+record.Note)
	}
	if i.Log != nil {
		level := slog.LevelInfo
		if record.Status != CommandsOK {
			level = slog.LevelWarn
		}
		i.Log.Log(ctx, level, "worktree setup", "worktree", worktree.top, "status", record.Status, "note", record.Note,
			"record", setupRecordPath(worktree.top))
	}
}
