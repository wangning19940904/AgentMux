package acp

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime/debug"
	"strings"
	"sync"
	"time"

	"github.com/wangning19940904/AgentMux/agent/internal/runner"
)

// stderrTailBytes is how much of the agent's stderr is kept for error
// reports.
const stderrTailBytes = 8 << 10

// tailBuffer keeps the last stderrTailBytes written to it.
type tailBuffer struct {
	mu  sync.Mutex
	buf []byte
}

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.buf = append(t.buf, p...)
	if over := len(t.buf) - stderrTailBytes; over > 0 {
		t.buf = append([]byte(nil), t.buf[over:]...)
	}
	return len(p), nil
}

// tail returns the last lines of what was written, trimmed.
func (t *tailBuffer) tail() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	text := strings.TrimSpace(string(bytes.ToValidUTF8(t.buf, []byte("?"))))
	lines := strings.Split(text, "\n")
	if len(lines) > 20 {
		lines = lines[len(lines)-20:]
	}
	return strings.Join(lines, "\n")
}

// process is one running agent and its JSON-RPC connection.
type process struct {
	cmd    *exec.Cmd
	conn   *conn
	stdin  io.WriteCloser
	stderr *tailBuffer

	exited  chan struct{}
	exitErr error
}

// startProcess launches the agent command with literal arguments (no shell)
// in dir and connects to its stdio.
func startProcess(opts options, dir string, onRequest requestHandler, onNotification notificationHandler) (*process, error) {
	cmd := exec.Command(opts.command, opts.args...)
	cmd.Dir = dir
	cmd.Env = runner.BuildEnv(opts.env)
	setProcessGroup(cmd)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	// stdout is a pipe of our own so reading it never races cmd.Wait, and
	// a helper that inherited it cannot keep a crash from being noticed.
	stdoutR, stdoutW, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	cmd.Stdout = stdoutW
	p := &process{cmd: cmd, stdin: stdin, stderr: &tailBuffer{}, exited: make(chan struct{})}
	cmd.Stderr = p.stderr
	cmd.WaitDelay = 2 * time.Second
	if err := cmd.Start(); err != nil {
		_ = stdoutR.Close()
		_ = stdoutW.Close()
		return nil, fmt.Errorf("acp: start %s: %w", opts.command, err)
	}
	_ = stdoutW.Close()
	p.conn = newConn(stdin, onRequest, onNotification)
	readerDone := make(chan struct{})
	go func() {
		_ = p.conn.serve(stdoutR)
		close(readerDone)
		// An agent that closes stdout but keeps running can no longer be
		// talked to; stop it so the exit path below settles everything.
		select {
		case <-p.exited:
		case <-time.After(2 * time.Second):
			killProcessGroup(cmd)
		}
	}()
	go func() {
		err := cmd.Wait()
		// Let the reader drain what the agent wrote before it exited.
		select {
		case <-readerDone:
		case <-time.After(500 * time.Millisecond):
		}
		_ = stdoutR.Close()
		p.exitErr = &exitError{err: err, stderr: p.stderr.tail()}
		p.conn.shutdown(p.exitErr)
		close(p.exited)
	}()
	return p, nil
}

func (p *process) alive() bool {
	select {
	case <-p.exited:
		return false
	default:
		return true
	}
}

// stop closes stdin, which the spec uses to end the agent, and kills the
// process group if it has not exited within grace.
func (p *process) stop(grace time.Duration) {
	_ = p.stdin.Close()
	select {
	case <-p.exited:
	case <-time.After(grace):
		killProcessGroup(p.cmd)
		<-p.exited
	}
	// Helpers left in the group after the agent itself exited.
	killProcessGroup(p.cmd)
}

func (p *process) kill() {
	killProcessGroup(p.cmd)
	<-p.exited
}

// exitError reports that the agent process ended, with its stderr tail.
type exitError struct {
	err    error
	stderr string
}

func (e *exitError) Error() string {
	msg := "agent process exited"
	if e.err != nil {
		msg += ": " + e.err.Error()
	}
	if e.stderr != "" {
		msg += "\nstderr:\n" + e.stderr
	}
	return msg
}

func (e *exitError) Unwrap() error { return e.err }

// withStderr appends the agent's stderr tail to err unless err already
// carries it.
func withStderr(err error, p *process) error {
	if err == nil || p == nil {
		return err
	}
	var exit *exitError
	if errors.As(err, &exit) {
		return err
	}
	if tail := p.stderr.tail(); tail != "" {
		return fmt.Errorf("%w\nstderr:\n%s", err, tail)
	}
	return err
}

func clientVersion() string {
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" && info.Main.Version != "(devel)" {
		return info.Main.Version
	}
	return "dev"
}

func contextWithTimeout(parent context.Context, d time.Duration) (context.Context, context.CancelFunc) {
	if parent == nil {
		parent = context.Background()
	}
	return context.WithTimeout(parent, d)
}
