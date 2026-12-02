package checkpoint

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// gitConfig keeps every git call from running the repository's hooks,
// starting an fsmonitor daemon or packing objects behind our back.
var gitConfig = []string{
	"-c", "core.hooksPath=" + os.DevNull,
	"-c", "core.fsmonitor=false",
	"-c", "core.quotepath=off",
	"-c", "core.splitIndex=false",
	"-c", "splitIndex.sharedIndexExpire=never",
	"-c", "gc.auto=0",
	"-c", "maintenance.auto=false",
	"-c", "commit.gpgSign=false",
}

// gitEnvDrop are inherited variables that would point git at another
// repository, index or object store than the one asked for.
var gitEnvDrop = map[string]bool{
	"GIT_DIR": true, "GIT_WORK_TREE": true, "GIT_INDEX_FILE": true, "GIT_OBJECT_DIRECTORY": true,
	"GIT_ALTERNATE_OBJECT_DIRECTORIES": true, "GIT_COMMON_DIR": true, "GIT_NAMESPACE": true,
	"GIT_PREFIX": true, "GIT_LITERAL_PATHSPECS": true, "GIT_GLOB_PATHSPECS": true,
	"GIT_NOGLOB_PATHSPECS": true, "GIT_ICASE_PATHSPECS": true, "GIT_CEILING_DIRECTORIES": true,
}

// gitCmd is one git invocation in a directory.
type gitCmd struct {
	dir   string
	env   []string
	stdin []byte
	// limit caps the output kept, in bytes; 0 keeps all of it. Output past
	// the cap is read and dropped, and cut says so.
	limit int
}

type gitResult struct {
	out string
	cut bool
}

func (g gitCmd) run(ctx context.Context, args ...string) (gitResult, error) {
	cmd := exec.CommandContext(ctx, "git", append(append([]string{"-C", g.dir}, gitConfig...), args...)...)
	env := make([]string, 0, len(os.Environ())+len(g.env)+1)
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		if !gitEnvDrop[name] {
			env = append(env, kv)
		}
	}
	cmd.Env = append(append(env, "GIT_OPTIONAL_LOCKS=0", "GIT_TERMINAL_PROMPT=0"), g.env...)
	if g.stdin != nil {
		cmd.Stdin = bytes.NewReader(g.stdin)
	}
	out := &cappedBuffer{limit: g.limit}
	var stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = out, &stderr
	if err := cmd.Run(); err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return gitResult{out: out.String(), cut: out.cut}, &gitError{args: args, code: exit.ExitCode(), stderr: strings.TrimSpace(stderr.String())}
		}
		return gitResult{}, fmt.Errorf("git %s: %w", gitVerb(args), err)
	}
	return gitResult{out: out.String(), cut: out.cut}, nil
}

// output runs git and returns its trimmed output.
func (g gitCmd) output(ctx context.Context, args ...string) (string, error) {
	res, err := g.run(ctx, args...)
	return strings.TrimSpace(res.out), err
}

type gitError struct {
	args   []string
	code   int
	stderr string
}

func (e *gitError) Error() string {
	if e.stderr == "" {
		return fmt.Sprintf("git %s: exit status %d", gitVerb(e.args), e.code)
	}
	return fmt.Sprintf("git %s: %s", gitVerb(e.args), e.stderr)
}

func gitVerb(args []string) string {
	for _, arg := range args {
		if !strings.HasPrefix(arg, "-") {
			return arg
		}
	}
	return strings.Join(args, " ")
}

func exitCode(err error) int {
	var gerr *gitError
	if errors.As(err, &gerr) {
		return gerr.code
	}
	return -1
}

type cappedBuffer struct {
	buf   bytes.Buffer
	limit int
	cut   bool
}

func (c *cappedBuffer) Write(p []byte) (int, error) {
	if c.limit > 0 && c.buf.Len()+len(p) > c.limit {
		c.buf.Write(p[:max(0, c.limit-c.buf.Len())])
		c.cut = true
		return len(p), nil
	}
	return c.buf.Write(p)
}

func (c *cappedBuffer) String() string { return c.buf.String() }

var _ io.Writer = (*cappedBuffer)(nil)

// repo is the git checkout a conversation works in.
type repo struct {
	// top is the checkout's root as git reports it: the physical path, with
	// symlinks such as macOS /tmp resolved.
	top string
	// common is the repository's shared git directory. Refs outside
	// refs/worktree live there, so every linked worktree sees the same
	// checkpoints.
	common string
	// index is this checkout's own index file.
	index string
}

func (r repo) git() gitCmd { return gitCmd{dir: r.top} }

// openRepo finds the checkout dir belongs to.
func openRepo(ctx context.Context, dir string) (repo, error) {
	if dir == "" {
		return repo{}, ErrNotRepository
	}
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		return repo{}, ErrWorkDirGone
	}
	out, err := gitCmd{dir: dir}.output(ctx, "rev-parse", "--path-format=absolute", "--show-toplevel", "--git-common-dir", "--git-path", "index")
	if err != nil {
		if exitCode(err) > 0 {
			return repo{}, ErrNotRepository
		}
		return repo{}, err
	}
	lines := strings.Split(out, "\n")
	if len(lines) != 3 || lines[0] == "" {
		return repo{}, ErrNotRepository
	}
	return repo{top: filepath.Clean(lines[0]), common: filepath.Clean(lines[1]), index: filepath.Clean(lines[2])}, nil
}

// emptyTree is the id of the tree with nothing in it, in the repository's
// hash.
func (r repo) emptyTree(ctx context.Context) (string, error) {
	return gitCmd{dir: r.top, stdin: []byte{}}.output(ctx, "hash-object", "-t", "tree", "--stdin")
}

// headCommit is the commit checked out, or "" when the branch has none yet.
func (r repo) headCommit(ctx context.Context) string {
	head, err := r.git().output(ctx, "rev-parse", "--verify", "-q", "HEAD^{commit}")
	if err != nil {
		return ""
	}
	return head
}

// tempIndex makes a private index file for one operation; cleanup removes it.
func tempIndex() (string, func(), error) {
	dir, err := os.MkdirTemp("", "agentmux-checkpoint-")
	if err != nil {
		return "", nil, err
	}
	return filepath.Join(dir, "index"), func() { _ = os.RemoveAll(dir) }, nil
}
