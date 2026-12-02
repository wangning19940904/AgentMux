package acp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/wangning19940904/AgentMux/agent/internal/runner"
	"github.com/wangning19940904/AgentMux/core"
)

// session is one AgentMux conversation backed by one ACP agent process and
// one ACP session inside it.
type session struct {
	runner.Settings

	opts    options
	root    workspaceRoot
	localID string
	onClose func()

	// turnMu serializes turns: ACP allows one prompt per session at a time.
	turnMu sync.Mutex

	mu        sync.Mutex
	proc      *process
	caps      agentCapabilities
	agentInfo *implementation
	sessionID string
	turn      *turn
	closed    bool
	// notice is shown once on the next turn, e.g. that a restarted agent
	// could not continue the previous conversation.
	notice string

	permMu   sync.Mutex
	perms    map[string]*pendingPermission
	permSeq  atomic.Int64
	permList []string
}

var _ core.AgentSession = (*session)(nil)
var _ core.NativeSessioned = (*session)(nil)
var _ core.RuntimeSettingsSession = (*session)(nil)
var _ core.InteractionResolver = (*session)(nil)

func newSession(opts options, settings runner.Settings, workDir string) (*session, error) {
	if strings.TrimSpace(workDir) == "" {
		return nil, fmt.Errorf("acp: a working directory is required")
	}
	root, err := newWorkspaceRoot(workDir)
	if err != nil {
		return nil, fmt.Errorf("acp: workspace %s: %w", workDir, err)
	}
	return &session{
		Settings: settings, opts: opts, root: root,
		localID: "acp-" + runner.RandID(), perms: map[string]*pendingPermission{},
	}, nil
}

// start launches the agent, initializes the connection and opens the ACP
// session, continuing resumeID when the agent can.
func (s *session) start(ctx context.Context, resumeID string) error {
	proc, err := startProcess(s.opts, s.root.dir, s.handleRequest, s.handleNotification)
	if err != nil {
		return err
	}
	initCtx, cancel := contextWithTimeout(ctx, s.opts.initializeTimeout)
	var init initializeResult
	err = proc.conn.call(initCtx, "initialize", initializeParams{
		ProtocolVersion:    ProtocolVersion,
		ClientCapabilities: clientCapabilities{FS: fileSystemCapabilities{ReadTextFile: true, WriteTextFile: true}},
		ClientInfo:         implementation{Name: "agentmux", Title: "AgentMux", Version: clientVersion()},
	}, &init)
	cancel()
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil {
			err = fmt.Errorf("agent did not answer initialize within %s", s.opts.initializeTimeout)
		}
		proc.kill()
		return fmt.Errorf("acp: initialize: %w", withStderr(err, proc))
	}
	if init.ProtocolVersion != ProtocolVersion {
		proc.kill()
		return fmt.Errorf("acp: agent chose protocol version %d; AgentMux supports version %d", init.ProtocolVersion, ProtocolVersion)
	}

	s.mu.Lock()
	s.proc, s.caps, s.agentInfo = proc, init.AgentCapabilities, init.AgentInfo
	s.mu.Unlock()

	sessionID, notice, err := s.openSession(ctx, proc, init, resumeID)
	if err != nil {
		proc.kill()
		return err
	}
	s.mu.Lock()
	s.sessionID = sessionID
	if notice != "" {
		s.notice = notice
	}
	s.mu.Unlock()
	return nil
}

func (s *session) openSession(ctx context.Context, proc *process, init initializeResult, resumeID string) (string, string, error) {
	caps := init.AgentCapabilities
	params := sessionSetupParams{Cwd: s.root.dir, MCPServers: []any{}}
	if caps.SessionCapabilities.SystemPrompt != nil && s.opts.systemPrompt != "" {
		params.SystemPrompt = &systemPrompt{Mode: "append", Content: []contentBlock{{Type: "text", Text: s.opts.systemPrompt}}}
	}
	setup := func(method string, p sessionSetupParams, out any) error {
		setupCtx, cancel := contextWithTimeout(ctx, s.opts.setupTimeout)
		defer cancel()
		err := proc.conn.call(setupCtx, method, p, out)
		if errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil {
			err = fmt.Errorf("agent did not answer %s within %s", method, s.opts.setupTimeout)
		}
		return err
	}
	notice := ""
	if resumeID != "" {
		method := ""
		switch {
		case bool(caps.SessionCapabilities.Resume):
			method = "session/resume"
		case caps.LoadSession:
			// session/load replays the history as session/update
			// notifications; with no turn open they are dropped.
			method = "session/load"
		}
		if method != "" {
			p := params
			p.SessionID = resumeID
			err := setup(method, p, nil)
			if err == nil {
				return resumeID, "", nil
			}
			if proc.conn.isClosed() {
				return "", "", fmt.Errorf("acp: %s: %w", method, withStderr(err, proc))
			}
			notice = fmt.Sprintf("The agent could not continue the previous session (%v); this turn starts a new one.", err)
		}
	}
	var created newSessionResult
	if err := setup("session/new", params, &created); err != nil {
		var rpcErr *RPCError
		if errors.As(err, &rpcErr) && rpcErr.Code == codeAuthRequired {
			return "", "", fmt.Errorf("acp: the agent requires sign-in%s; sign in with the agent's own CLI and try again: %w", authMethodList(init.AuthMethods), err)
		}
		return "", "", fmt.Errorf("acp: session/new: %w", withStderr(err, proc))
	}
	if strings.TrimSpace(created.SessionID) == "" {
		return "", "", fmt.Errorf("acp: session/new returned no sessionId")
	}
	return created.SessionID, notice, nil
}

func authMethodList(methods []authMethod) string {
	names := make([]string, 0, len(methods))
	for _, method := range methods {
		if method.Name != "" {
			names = append(names, method.Name)
		} else if method.ID != "" {
			names = append(names, method.ID)
		}
	}
	if len(names) == 0 {
		return ""
	}
	return " (" + strings.Join(names, ", ") + ")"
}

// resumable reports whether the agent advertised a way to continue a
// session in a new process.
func (s *session) resumable() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.caps.LoadSession || bool(s.caps.SessionCapabilities.Resume)
}

// ID returns the ACP session id, or a local id before one exists.
func (s *session) ID() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.sessionID != "" {
		return s.sessionID
	}
	return s.localID
}

// NativeSessionID is the resume handle. It is empty when the agent
// advertises neither session/resume nor session/load, so the Engine never
// stores a handle it cannot use.
func (s *session) NativeSessionID() string {
	if !s.resumable() {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sessionID
}

// Send runs one prompt turn.
func (s *session) Send(ctx context.Context, text string) (<-chan *core.Event, error) {
	if !s.turnMu.TryLock() {
		return nil, fmt.Errorf("acp: a turn is already running in this session")
	}
	proc, err := s.ensureProcess(ctx)
	if err != nil {
		s.turnMu.Unlock()
		return nil, err
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		s.turnMu.Unlock()
		return nil, fmt.Errorf("acp: session is closed")
	}
	runCtx, cancel := context.WithCancel(ctx)
	t := newTurn(cancel)
	s.turn = t
	notice := s.notice
	s.notice = ""
	sessionID := s.sessionID
	s.mu.Unlock()

	if notice != "" {
		t.emit(&core.Event{Type: core.EventThinking, TurnID: t.id, Text: notice, Metadata: map[string]string{"acp_notice": "session_reset"}})
	}
	go s.run(runCtx, proc, t, sessionID, text)
	return t.events, nil
}

// ensureProcess returns the running agent, restarting it (and continuing
// the session where the agent allows) when it exited since the last turn.
func (s *session) ensureProcess(ctx context.Context) (*process, error) {
	s.mu.Lock()
	proc, closed, sessionID := s.proc, s.closed, s.sessionID
	s.mu.Unlock()
	if closed {
		return nil, fmt.Errorf("acp: session is closed")
	}
	if proc != nil && proc.alive() {
		return proc, nil
	}
	resumeID := ""
	if s.resumable() {
		resumeID = sessionID
	}
	if err := s.start(ctx, resumeID); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.sessionID != sessionID && s.notice == "" {
		s.notice = "The agent process had stopped and could not continue the previous session; this turn starts a new one."
	}
	return s.proc, nil
}

func (s *session) run(ctx context.Context, proc *process, t *turn, sessionID, text string) {
	defer s.turnMu.Unlock()
	type outcome struct {
		result promptResult
		err    error
	}
	done := make(chan outcome, 1)
	go func() {
		var res promptResult
		err := proc.conn.call(context.Background(), "session/prompt", promptParams{
			SessionID: sessionID,
			Prompt:    []contentBlock{{Type: "text", Text: text}},
		}, &res)
		done <- outcome{res, err}
	}()

	var out outcome
	cancelled := false
	select {
	case out = <-done:
	case <-ctx.Done():
		cancelled = true
		// Spec: send session/cancel, answer every pending permission request
		// with the cancelled outcome, mark unfinished tool calls cancelled,
		// then wait for the prompt to end with the cancelled stop reason.
		sendCancel := func() { _ = proc.conn.notify("session/cancel", sessionIDParams{SessionID: sessionID}) }
		t.markCancelling(sendCancel)
		sendCancel()
		s.cancelPermissions()
		t.settleTools("cancelled", "cancelled", nil)
		select {
		case out = <-done:
		case <-time.After(s.opts.cancelGrace):
			proc.kill()
			out = <-done
		}
	}

	s.mu.Lock()
	if s.turn == t {
		s.turn = nil
	}
	s.mu.Unlock()
	// The prompt is over, so nothing can still answer an open request.
	s.cancelPermissions()

	switch {
	case out.err != nil && cancelled:
		t.settleTools("cancelled", "cancelled", nil)
		t.finishError(fmt.Errorf("acp: turn cancelled: %w", context.Canceled), "cancelled")
	case out.err != nil:
		err := withStderr(out.err, proc)
		t.settleTools("failed", "", err)
		t.finishError(fmt.Errorf("acp: session/prompt: %w", err), "failed")
	case out.result.StopReason == "cancelled" || cancelled:
		t.settleTools("cancelled", "cancelled", nil)
		t.finishError(fmt.Errorf("acp: turn cancelled: %w", context.Canceled), "cancelled")
	default:
		t.settleTools("interrupted", "the agent ended the turn without reporting a result", nil)
		t.finish(out.result.StopReason)
	}
}

// Interrupt cancels the running turn with session/cancel. ACP defines
// cancellation for every agent, so this needs no capability. The session
// implements core.InteractionResolver but not core.InteractiveAgentSession:
// ACP v1 has no way to steer a running turn, and offering Steer would show a
// control that always fails.
func (s *session) Interrupt(context.Context) error {
	s.mu.Lock()
	t := s.turn
	s.mu.Unlock()
	if t == nil {
		return fmt.Errorf("acp: no turn is running")
	}
	t.cancel()
	return nil
}

// ActiveTurnID returns the running turn's id, or "".
func (s *session) ActiveTurnID() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.turn == nil {
		return ""
	}
	return s.turn.id
}

// Close cancels any running turn, closes the ACP session when the agent
// supports session/close, and stops the process.
func (s *session) Close(ctx context.Context) error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	proc, t, sessionID, canClose := s.proc, s.turn, s.sessionID, bool(s.caps.SessionCapabilities.Close)
	s.mu.Unlock()
	if t != nil {
		t.cancel()
		select {
		case <-t.done:
		case <-time.After(s.opts.cancelGrace + time.Second):
		}
	}
	if proc != nil && proc.alive() {
		if canClose && sessionID != "" {
			closeCtx, cancel := contextWithTimeout(ctx, 5*time.Second)
			_ = proc.conn.call(closeCtx, "session/close", sessionIDParams{SessionID: sessionID}, nil)
			cancel()
		}
		proc.stop(3 * time.Second)
	}
	if s.onClose != nil {
		s.onClose()
	}
	return nil
}

func (s *session) activeTurn(sessionID string) *turn {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.turn == nil || sessionID != s.sessionID {
		return nil
	}
	return s.turn
}

// handleNotification applies notifications in the order the agent sent
// them. Updates outside a turn (session/load history replay, commands
// advertised after session/new) are not part of any turn and are dropped.
func (s *session) handleNotification(method string, params json.RawMessage) {
	switch method {
	case "session/update":
		var n sessionNotification
		if err := json.Unmarshal(params, &n); err != nil {
			return
		}
		t := s.activeTurn(n.SessionID)
		if t == nil {
			return
		}
		var update sessionUpdate
		if err := json.Unmarshal(n.Update, &update); err != nil {
			return
		}
		t.apply(update)
	case "$/agentmux/invalid_line":
		s.mu.Lock()
		proc := s.proc
		s.mu.Unlock()
		if proc != nil {
			var line struct{ Line string }
			_ = json.Unmarshal(params, &line)
			_, _ = proc.stderr.Write([]byte("[non-ACP stdout] " + line.Line + "\n"))
		}
	}
}

// handleRequest answers the client methods this adapter implements. Every
// other method, including terminal/* and elicitation/create which it does
// not advertise, gets method-not-found.
func (s *session) handleRequest(ctx context.Context, method string, params json.RawMessage) (any, error) {
	switch method {
	case "session/request_permission":
		var p requestPermissionParams
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, &RPCError{Code: codeInvalidParams, Message: err.Error()}
		}
		return s.requestPermission(ctx, p), nil
	case "fs/read_text_file":
		var p readTextFileParams
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, &RPCError{Code: codeInvalidParams, Message: err.Error()}
		}
		if err := s.checkSession(p.SessionID); err != nil {
			return nil, err
		}
		content, err := readTextFile(s.root, p)
		if err != nil {
			return nil, err
		}
		return map[string]string{"content": content}, nil
	case "fs/write_text_file":
		var p writeTextFileParams
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, &RPCError{Code: codeInvalidParams, Message: err.Error()}
		}
		if err := s.checkSession(p.SessionID); err != nil {
			return nil, err
		}
		allowProtected := s.CurrentRuntimeSettings().ApprovalMode == core.ApprovalModeYolo
		if err := writeTextFile(s.root, p, allowProtected); err != nil {
			return nil, err
		}
		return struct{}{}, nil
	default:
		return nil, &RPCError{Code: codeMethodNotFound, Message: "method not found: " + method}
	}
}

func (s *session) checkSession(sessionID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if sessionID == "" || sessionID != s.sessionID {
		return &RPCError{Code: codeResourceNotFound, Message: "unknown session: " + sessionID}
	}
	return nil
}

func (c *conn) isClosed() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.closed
}
