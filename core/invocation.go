package core

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"
)

// InvocationRequest is a transport-neutral request to run an Agent directly.
// AgentID selects one PostgreSQL-backed Agent. ConversationID is an opaque,
// caller-controlled key; omit it for a new conversation and reuse the returned
// value on later calls to continue the same native Agent session.
type InvocationRequest struct {
	AgentID        string            `json:"agent_id,omitempty"`
	ConversationID string            `json:"conversation_id,omitempty"`
	Input          string            `json:"input"`
	Attachments    []AgentAttachment `json:"attachments,omitempty"`
	OutputSchema   map[string]any    `json:"output_schema,omitempty"`
	// ConversationDir places a new conversation's directory, for in-process
	// callers such as Super Agents that keep each Ticket's work in one place.
	// In worktree mode the conversation's worktree is created there; otherwise
	// the conversation runs there instead of in the Agent's directory. The API
	// never reads it, so a remote caller cannot choose a directory.
	ConversationDir string `json:"-"`
	// WorktreeBaseRef, in worktree mode, is the commit a new conversation's
	// worktree starts from instead of the Agent's base ref. Like
	// ConversationDir, only in-process callers can set it.
	WorktreeBaseRef string `json:"-"`
	// KeepTurn asks for a turn that outlives this process when the Agent's
	// framework can keep one (AgentConfigKeepTurns). Its events then carry
	// EventMetadataKeptTurn, and RejoinInvocation follows it after a
	// restart. In-process callers only.
	KeepTurn bool `json:"-"`
}

// InvocationRejoin names a kept turn an earlier AgentMux process started:
// the Agent and conversation it ran for, and the session and turn ids its
// events carried.
type InvocationRejoin struct {
	AgentID        string
	ConversationID string
	Turn           AgentTurnRef
}

// InvocationRejoiner follows a kept turn after a restart, reporting its
// remaining events to sink and its outcome as Invoke would. It returns
// ErrInvocationTurnGone, before any event, when the turn is not running.
type InvocationRejoiner interface {
	RejoinInvocation(ctx context.Context, rejoin InvocationRejoin, sink InvocationEventSink) (InvocationResult, error)
}

// InvocationResult is the completed, synchronous result of an Agent turn.
type InvocationResult struct {
	ID             string     `json:"id"`
	AgentID        string     `json:"agent_id,omitempty"`
	ConversationID string     `json:"conversation_id"`
	SessionID      string     `json:"session_id,omitempty"`
	Answer         string     `json:"answer"`
	DurationMS     int64      `json:"duration_ms"`
	Usage          *TurnUsage `json:"usage,omitempty"`
}

// InvocationStreamEvent is one transport-neutral update from a streaming
// invocation. Output and thinking text are snapshots: clients should replace
// the previously displayed value instead of blindly appending it.
type InvocationStreamEvent struct {
	Type           string            `json:"type"`
	InvocationID   string            `json:"invocation_id,omitempty"`
	ConversationID string            `json:"conversation_id,omitempty"`
	SessionID      string            `json:"session_id,omitempty"`
	EventID        string            `json:"event_id,omitempty"`
	TurnID         string            `json:"turn_id,omitempty"`
	ItemID         string            `json:"item_id,omitempty"`
	Text           string            `json:"text,omitempty"`
	Status         string            `json:"status,omitempty"`
	Final          bool              `json:"final,omitempty"`
	DurationMS     int64             `json:"duration_ms,omitempty"`
	ToolName       string            `json:"tool_name,omitempty"`
	ToolCallID     string            `json:"tool_call_id,omitempty"`
	ToolInput      string            `json:"tool_input,omitempty"`
	ToolResult     string            `json:"tool_result,omitempty"`
	Interaction    *AgentInteraction `json:"interaction,omitempty"`
	Usage          *TurnUsage        `json:"usage,omitempty"`
	Metadata       map[string]string `json:"metadata,omitempty"`
	Error          string            `json:"error,omitempty"`
	Result         *InvocationResult `json:"result,omitempty"`
}

type InvocationEventSink func(InvocationStreamEvent) error

// Invoker is the direct Agent execution surface used by the HTTP API. It is
// deliberately separate from Platform and Sender: an API caller is neither a
// chat channel nor an outbound delivery target.
type Invoker interface {
	Invoke(ctx context.Context, req InvocationRequest) (InvocationResult, error)
}

// StreamingInvoker is the optional streaming counterpart of Invoker. The
// server exposes it over SSE while keeping the synchronous endpoint stable.
type StreamingInvoker interface {
	InvokeStream(ctx context.Context, req InvocationRequest, sink InvocationEventSink) (InvocationResult, error)
}

// InvocationSteerer adds input to the turn an invocation is running, so a
// caller can change course without waiting for the turn to end.
type InvocationSteerer interface {
	SteerInvocation(ctx context.Context, agentID, conversationID, text string) error
}

var (
	// ErrInvocationIdle means there is no running turn to steer; the caller
	// sends its input with the next turn instead.
	ErrInvocationIdle = errors.New("conversation has no running turn")
	// ErrSteerUnsupported means the Agent's framework cannot take input mid-turn.
	ErrSteerUnsupported   = errors.New("agent cannot take input during a turn")
	ErrInvalidInvocation  = errors.New("invalid invocation")
	ErrInvocationNotFound = errors.New("invocation target not found")
	ErrInvocationDisabled = errors.New("invocation target is disabled")
	ErrInvocationBusy     = errors.New("conversation already has an active invocation")
	ErrInvocationRuntime  = errors.New("invocation runtime unavailable")
)

// Invoke implements Invoker for PostgreSQL-backed Agent instances. Runtimes
// are created per request and resume through the durable conversation's native
// session id.
func (c *ConnectService) Invoke(ctx context.Context, req InvocationRequest) (InvocationResult, error) {
	return c.invoke(ctx, req, nil)
}

// InvokeStream runs the same invocation while forwarding Agent lifecycle and
// output snapshots to sink. A nil sink behaves exactly like Invoke.
func (c *ConnectService) InvokeStream(ctx context.Context, req InvocationRequest, sink InvocationEventSink) (InvocationResult, error) {
	return c.invoke(ctx, req, sink)
}

func (c *ConnectService) invoke(ctx context.Context, req InvocationRequest, sink InvocationEventSink) (InvocationResult, error) {
	if c == nil || c.eng == nil {
		return InvocationResult{}, fmt.Errorf("%w: engine is unavailable", ErrInvocationRuntime)
	}
	req.AgentID = strings.TrimSpace(req.AgentID)
	if req.AgentID == "" {
		return InvocationResult{}, fmt.Errorf("%w: agent_id is required", ErrInvalidInvocation)
	}
	if err := validateInvocationInput(&req); err != nil {
		return InvocationResult{}, err
	}
	if c.store == nil {
		return InvocationResult{}, fmt.Errorf("%w: agent store is unavailable", ErrInvocationRuntime)
	}
	inst, err := c.store.GetAgentInstance(ctx, req.AgentID)
	if err != nil {
		return InvocationResult{}, fmt.Errorf("load agent %q: %w", req.AgentID, err)
	}
	if inst == nil {
		return InvocationResult{}, fmt.Errorf("%w: agent %q", ErrInvocationNotFound, req.AgentID)
	}
	if !inst.Enabled {
		return InvocationResult{}, fmt.Errorf("%w: agent %q", ErrInvocationDisabled, req.AgentID)
	}
	var extra map[string]any
	if req.KeepTurn {
		extra = map[string]any{AgentConfigKeepTurns: true}
	}
	agent, workDir, workspace := c.resolveAgentWith(ctx, req.AgentID, extra)
	if agent == nil {
		return InvocationResult{}, fmt.Errorf("%w: could not start agent %q", ErrInvocationRuntime, req.AgentID)
	}
	if dir := strings.TrimSpace(req.ConversationDir); dir != "" {
		if !filepath.IsAbs(dir) {
			return InvocationResult{}, fmt.Errorf("%w: conversation directory %q is not absolute", ErrInvalidInvocation, dir)
		}
		dir = filepath.Clean(dir)
		if strings.EqualFold(strings.TrimSpace(workspace.WorkspaceMode), "worktree") {
			workspace.WorktreePath = dir
			if ref := strings.TrimSpace(req.WorktreeBaseRef); ref != "" {
				workspace.WorktreeBaseRef = ref
			}
		} else {
			workspace.WorkDir, workDir = dir, dir
		}
	}
	runtime := &projectRuntime{
		owner:             c.eng,
		name:              req.AgentID,
		conversationScope: "api-agent:" + req.AgentID,
		agent:             agent,
		workDir:           workDir,
		workspace:         workspace,
		sessions:          map[string]AgentSession{},
	}
	defer c.eng.closeInvocationRuntime(runtime)
	return c.eng.invokeRuntime(ctx, runtime, req, "agent:"+req.AgentID, sink)
}

func validateInvocationInput(req *InvocationRequest) error {
	if req == nil {
		return fmt.Errorf("%w: request is required", ErrInvalidInvocation)
	}
	req.Input = strings.TrimSpace(req.Input)
	if req.Input == "" {
		return fmt.Errorf("%w: input is required", ErrInvalidInvocation)
	}
	req.ConversationID = strings.TrimSpace(req.ConversationID)
	if len(req.ConversationID) > 200 {
		return fmt.Errorf("%w: conversation_id must be at most 200 characters", ErrInvalidInvocation)
	}
	if strings.IndexFunc(req.ConversationID, unicode.IsControl) >= 0 {
		return fmt.Errorf("%w: conversation_id must not contain control characters", ErrInvalidInvocation)
	}
	return nil
}

func (e *Engine) invokeRuntime(ctx context.Context, runtime *projectRuntime, req InvocationRequest, targetKey string, sink InvocationEventSink) (InvocationResult, error) {
	if runtime == nil || runtime.agent == nil {
		return InvocationResult{}, fmt.Errorf("%w: target has no agent", ErrInvocationRuntime)
	}
	if req.ConversationID == "" {
		req.ConversationID = "conv_" + randomHexID(12)
	}
	invocationID := "inv_" + randomHexID(12)
	conversationKey := "api:" + req.ConversationID
	if !e.beginInvocation(targetKey, conversationKey) {
		return InvocationResult{}, fmt.Errorf("%w: %q", ErrInvocationBusy, req.ConversationID)
	}
	defer e.finishInvocation(targetKey, conversationKey)
	turnCtx, cancelTurn := context.WithCancel(ctx)
	defer cancelTurn()

	startedAt := time.Now()
	result := InvocationResult{
		ID:             invocationID,
		AgentID:        req.AgentID,
		ConversationID: req.ConversationID,
	}
	emitStream := func(event InvocationStreamEvent) error {
		if sink == nil {
			return nil
		}
		event.InvocationID = invocationID
		event.ConversationID = req.ConversationID
		if event.SessionID == "" {
			event.SessionID = result.SessionID
		}
		return sink(event)
	}
	if err := emitStream(InvocationStreamEvent{Type: "started"}); err != nil {
		result.DurationMS = time.Since(startedAt).Milliseconds()
		return result, err
	}

	msg := &Message{
		ID:              invocationID,
		ChatID:          req.ConversationID,
		ChatType:        "api",
		ConversationKey: conversationKey,
		UserID:          "agentmux-api",
		UserName:        "AgentMux API",
		Text:            req.Input,
		Timestamp:       startedAt.UTC(),
		Platform:        "api",
		Project:         "agent:" + req.AgentID,
		Origin:          OriginAPI,
	}
	data := eventData(msg)
	data["agent_id"] = req.AgentID
	data["invocation_id"] = invocationID
	e.emit(turnCtx, HookMessageReceived, data)

	sess, conversation, created, err := runtime.session(turnCtx, msg.ChatID, msg.ChatType, conversationKey)
	if err != nil {
		// Name the runtime so a failed start (a missing CLI) reaches
		// framework health.
		failed := withError(data, err)
		failed["runtime_id"] = runtime.workspace.RuntimeID
		e.emit(turnCtx, HookError, failed)
		result.DurationMS = time.Since(startedAt).Milliseconds()
		if emitErr := emitStream(InvocationStreamEvent{Type: "error", Error: err.Error(), DurationMS: result.DurationMS}); emitErr != nil {
			return result, emitErr
		}
		return result, err
	}
	result.SessionID = sessionObservationID(sess)
	defer e.holdConversation(conversation)()
	e.trackInvocationSession(targetKey, conversationKey, sess)
	defer e.trackInvocationSession(targetKey, conversationKey, nil)
	data["agent_id"] = runtime.workspace.AgentID
	data["runtime_id"] = runtime.workspace.RuntimeID
	setAccountProfile(data, runtime.workspace)
	data["memory_scope"] = runtime.workspace.MemoryScope
	data["agent_name"] = runtime.agent.Name()
	data["session_id"] = result.SessionID
	if conversation != nil {
		data["conversation_id"] = conversation.ID
	}
	if created {
		e.emit(turnCtx, HookSessionStarted, data)
	}

	turnInput, cleanupInput, inputErr := prepareInvocationTurnInput(req, invocationID)
	if inputErr != nil {
		e.emit(turnCtx, HookError, withError(data, inputErr))
		result.DurationMS = time.Since(startedAt).Milliseconds()
		if emitErr := emitStream(InvocationStreamEvent{Type: "error", Error: inputErr.Error(), DurationMS: result.DurationMS}); emitErr != nil {
			return result, emitErr
		}
		return result, inputErr
	}
	defer cleanupInput()
	events, turnErr := e.observeSendInput(turnCtx, sess, turnInput, data)
	return e.followInvocationTurn(ctx, turnCtx, cancelTurn, sess, events, turnErr, data, emitStream, result, startedAt, func() {
		e.persistConversationTurn(ctx, conversation, sess)
	})
}

// followInvocationTurn consumes a turn's events, forwarding them to the
// stream, and reports its outcome. turnErr is a failure to start the turn.
// persist, when set, saves the conversation once the turn ends.
func (e *Engine) followInvocationTurn(ctx, turnCtx context.Context, cancelTurn context.CancelFunc, sess AgentSession, events <-chan *Event, turnErr error, data map[string]string, emitStream func(InvocationStreamEvent) error, result InvocationResult, startedAt time.Time, persist func()) (InvocationResult, error) {
	var answer string
	var sinkErr error
	streamedError := false
	if turnErr != nil {
		e.emit(turnCtx, HookError, withError(data, turnErr))
		streamedError = true
		if err := emitStream(InvocationStreamEvent{Type: "error", Error: turnErr.Error()}); err != nil {
			sinkErr = err
			cancelTurn()
		}
	} else {
		for event := range events {
			if event == nil {
				continue
			}
			e.updateRemoteTaskFromEvent(data, event)
			if event.Type == EventPermission {
				resolved := e.resolveGuardInteraction(turnCtx, sess, event, data)
				if !resolved && !e.dispatchAgentInteraction(turnCtx, event, data) {
					e.declineAgentInteraction(turnCtx, sess, event)
				}
			}
			if (event.Type == EventFinal || event.Type == EventOutput) && event.Text != "" && event.Text != "NO_REPLY" {
				answer = event.Text
			}
			if event.Type == EventError {
				streamedError = true
				e.emit(turnCtx, HookError, withError(data, event.Err))
				if turnErr == nil {
					turnErr = fmt.Errorf("%s", errString(event.Err))
				}
			}
			if event.Usage != nil {
				usage := *event.Usage
				result.Usage = &usage
			}
			if sinkErr == nil {
				streamEvent := invocationStreamEventFromAgent(event)
				if err := emitStream(streamEvent); err != nil {
					sinkErr = err
					cancelTurn()
				}
			}
		}
	}
	if turnErr == nil && turnCtx.Err() != nil {
		turnErr = turnCtx.Err()
	}
	result.Answer = answer
	result.SessionID = sessionObservationID(sess)
	data["session_id"] = result.SessionID
	result.DurationMS = time.Since(startedAt).Milliseconds()
	if persist != nil {
		persist()
	}
	e.emit(ctx, HookMessageSent, data)
	if sinkErr != nil {
		return result, sinkErr
	}
	if turnErr != nil {
		if !streamedError {
			if emitErr := emitStream(InvocationStreamEvent{Type: "error", Error: turnErr.Error(), DurationMS: result.DurationMS}); emitErr != nil {
				return result, emitErr
			}
		}
		return result, turnErr
	}
	completed := result
	if err := emitStream(InvocationStreamEvent{Type: "completed", Final: true, DurationMS: result.DurationMS, Result: &completed}); err != nil {
		return result, err
	}
	return result, nil
}

// RejoinInvocation implements InvocationRejoiner for Agents whose framework
// keeps turns (TurnRejoiningAgent).
func (c *ConnectService) RejoinInvocation(ctx context.Context, rejoin InvocationRejoin, sink InvocationEventSink) (InvocationResult, error) {
	if c == nil || c.eng == nil {
		return InvocationResult{}, fmt.Errorf("%w: engine is unavailable", ErrInvocationRuntime)
	}
	rejoin.AgentID = strings.TrimSpace(rejoin.AgentID)
	rejoin.ConversationID = strings.TrimSpace(rejoin.ConversationID)
	if rejoin.AgentID == "" || rejoin.ConversationID == "" {
		return InvocationResult{}, fmt.Errorf("%w: agent_id and conversation_id are required", ErrInvalidInvocation)
	}
	if c.store == nil {
		return InvocationResult{}, fmt.Errorf("%w: agent store is unavailable", ErrInvocationRuntime)
	}
	inst, err := c.store.GetAgentInstance(ctx, rejoin.AgentID)
	if err != nil {
		return InvocationResult{}, fmt.Errorf("load agent %q: %w", rejoin.AgentID, err)
	}
	if inst == nil {
		return InvocationResult{}, fmt.Errorf("%w: agent %q", ErrInvocationNotFound, rejoin.AgentID)
	}
	if !inst.Enabled {
		return InvocationResult{}, fmt.Errorf("%w: agent %q", ErrInvocationDisabled, rejoin.AgentID)
	}
	agent, workDir, workspace := c.resolveAgentWith(ctx, rejoin.AgentID, map[string]any{AgentConfigKeepTurns: true})
	if agent == nil {
		return InvocationResult{}, fmt.Errorf("%w: could not start agent %q", ErrInvocationRuntime, rejoin.AgentID)
	}
	runtime := &projectRuntime{
		owner: c.eng, name: rejoin.AgentID, conversationScope: "api-agent:" + rejoin.AgentID,
		agent: agent, workDir: workDir, workspace: workspace, sessions: map[string]AgentSession{},
	}
	defer c.eng.closeInvocationRuntime(runtime)
	return c.eng.rejoinRuntime(ctx, runtime, rejoin, sink)
}

func (e *Engine) rejoinRuntime(ctx context.Context, runtime *projectRuntime, rejoin InvocationRejoin, sink InvocationEventSink) (InvocationResult, error) {
	rejoiner, ok := runtime.agent.(TurnRejoiningAgent)
	if !ok {
		return InvocationResult{}, fmt.Errorf("%w: %s does not keep turns", ErrInvocationTurnGone, runtime.agent.Name())
	}
	targetKey, conversationKey := "agent:"+rejoin.AgentID, "api:"+rejoin.ConversationID
	if !e.beginInvocation(targetKey, conversationKey) {
		return InvocationResult{}, fmt.Errorf("%w: %q", ErrInvocationBusy, rejoin.ConversationID)
	}
	defer e.finishInvocation(targetKey, conversationKey)
	turnCtx, cancelTurn := context.WithCancel(ctx)
	defer cancelTurn()
	invocationID := "inv_" + randomHexID(12)
	startedAt := time.Now()
	result := InvocationResult{ID: invocationID, AgentID: rejoin.AgentID, ConversationID: rejoin.ConversationID, SessionID: rejoin.Turn.SessionID}
	sess, events, err := rejoiner.RejoinTurn(turnCtx, runtime.workDir, rejoin.Turn)
	if err != nil {
		return result, err
	}
	runtime.mu.Lock()
	runtime.sessions[conversationKey] = sess
	runtime.mu.Unlock()
	emitStream := func(event InvocationStreamEvent) error {
		if sink == nil {
			return nil
		}
		event.InvocationID = invocationID
		event.ConversationID = rejoin.ConversationID
		if event.SessionID == "" {
			event.SessionID = result.SessionID
		}
		return sink(event)
	}
	if err := emitStream(InvocationStreamEvent{Type: "started"}); err != nil {
		cancelTurn()
		for range events {
		}
		return result, err
	}
	e.trackInvocationSession(targetKey, conversationKey, sess)
	defer e.trackInvocationSession(targetKey, conversationKey, nil)
	data := eventData(&Message{
		ID: invocationID, ChatID: rejoin.ConversationID, ChatType: "api", ConversationKey: conversationKey,
		UserID: "agentmux-api", UserName: "AgentMux API", Platform: "api", Project: "agent:" + rejoin.AgentID, Origin: OriginAPI,
	})
	data["agent_id"] = runtime.workspace.AgentID
	data["runtime_id"] = runtime.workspace.RuntimeID
	data["memory_scope"] = runtime.workspace.MemoryScope
	data["agent_name"] = runtime.agent.Name()
	data["invocation_id"] = invocationID
	data["session_id"] = result.SessionID
	data["rejoined"] = "true"
	return e.followInvocationTurn(ctx, turnCtx, cancelTurn, sess, events, nil, data, emitStream, result, startedAt, nil)
}

func prepareInvocationTurnInput(req InvocationRequest, invocationID string) (AgentTurnInput, func(), error) {
	input := AgentTurnInput{Text: req.Input, OutputSchema: req.OutputSchema}
	if len(req.Attachments) == 0 {
		return input, func() {}, nil
	}
	if len(req.Attachments) > 16 {
		return AgentTurnInput{}, func() {}, fmt.Errorf("%w: at most 16 attachments are allowed", ErrInvalidInvocation)
	}
	tempDir := ""
	cleanup := func() {
		if tempDir != "" {
			_ = os.RemoveAll(tempDir)
		}
	}
	input.Attachments = make([]AgentAttachment, 0, len(req.Attachments))
	for index, attachment := range req.Attachments {
		prepared := attachment
		prepared.Kind = strings.ToLower(strings.TrimSpace(prepared.Kind))
		if prepared.Kind != "image" && prepared.Kind != "file" {
			cleanup()
			return AgentTurnInput{}, func() {}, fmt.Errorf("%w: attachment %d has invalid kind %q", ErrInvalidInvocation, index, attachment.Kind)
		}
		if len(prepared.Data) > 25<<20 {
			cleanup()
			return AgentTurnInput{}, func() {}, fmt.Errorf("%w: attachment %d exceeds 25 MiB", ErrInvalidInvocation, index)
		}
		if len(prepared.Data) > 0 {
			if tempDir == "" {
				var err error
				tempDir, err = os.MkdirTemp("", "agentmux-"+safeInvocationFilename(invocationID)+"-")
				if err != nil {
					return AgentTurnInput{}, func() {}, fmt.Errorf("%w: create attachment directory: %v", ErrInvocationRuntime, err)
				}
			}
			name := safeInvocationFilename(prepared.Name)
			if name == "" {
				name = fmt.Sprintf("attachment-%d", index+1)
			}
			path := filepath.Join(tempDir, fmt.Sprintf("%02d-%s", index+1, name))
			if err := os.WriteFile(path, prepared.Data, 0o600); err != nil {
				cleanup()
				return AgentTurnInput{}, func() {}, fmt.Errorf("%w: write attachment: %v", ErrInvocationRuntime, err)
			}
			prepared.Path = path
			prepared.Data = nil
		}
		input.Attachments = append(input.Attachments, prepared)
	}
	return input, cleanup, nil
}

func safeInvocationFilename(value string) string {
	value = filepath.Base(strings.TrimSpace(value))
	var out strings.Builder
	for _, char := range value {
		switch {
		case char >= 'a' && char <= 'z', char >= 'A' && char <= 'Z', char >= '0' && char <= '9', char == '.', char == '-', char == '_':
			out.WriteRune(char)
		default:
			out.WriteByte('_')
		}
	}
	return strings.Trim(out.String(), "._-")
}

func invocationStreamEventFromAgent(event *Event) InvocationStreamEvent {
	text := event.Text
	if text == "NO_REPLY" {
		text = ""
	}
	stream := InvocationStreamEvent{
		Type: eventTypeName(event), Text: text, Status: event.Status,
		Final: event.Final || event.Type == EventFinal, DurationMS: event.DurationMs,
		EventID: event.EventID, TurnID: event.TurnID, ItemID: event.ItemID,
		ToolName: event.ToolName, ToolCallID: event.ToolCallID,
		ToolInput: event.ToolInput, ToolResult: event.ToolResult,
		Interaction: event.Interaction, Usage: event.Usage, Metadata: event.Metadata,
	}
	if event.Type == EventError {
		stream.Error = errString(event.Err)
	}
	return stream
}

func eventTypeName(event *Event) string {
	if event == nil || event.Type == "" {
		return "event"
	}
	return string(event.Type)
}

func (e *Engine) beginInvocation(targetKey, conversationKey string) bool {
	key := targetKey + "\x00" + conversationKey
	e.invocationMu.Lock()
	defer e.invocationMu.Unlock()
	if e.activeInvocations == nil {
		e.activeInvocations = map[string]struct{}{}
	}
	if _, exists := e.activeInvocations[key]; exists {
		return false
	}
	e.activeInvocations[key] = struct{}{}
	return true
}

// trackInvocationSession records the session a running invocation uses, so
// SteerInvocation can reach it; a nil session forgets it.
func (e *Engine) trackInvocationSession(targetKey, conversationKey string, sess AgentSession) {
	key := targetKey + "\x00" + conversationKey
	e.invocationMu.Lock()
	defer e.invocationMu.Unlock()
	if sess == nil {
		delete(e.invocationSessions, key)
		return
	}
	if e.invocationSessions == nil {
		e.invocationSessions = map[string]AgentSession{}
	}
	e.invocationSessions[key] = sess
}

// SteerInvocation adds text to the turn a conversation started with Invoke is
// running, when the Agent's framework can take input mid-turn.
func (c *ConnectService) SteerInvocation(ctx context.Context, agentID, conversationID, text string) error {
	if c == nil || c.eng == nil {
		return fmt.Errorf("%w: engine is unavailable", ErrInvocationRuntime)
	}
	if strings.TrimSpace(text) == "" {
		return fmt.Errorf("%w: input is required", ErrInvalidInvocation)
	}
	key := "agent:" + strings.TrimSpace(agentID) + "\x00" + "api:" + strings.TrimSpace(conversationID)
	c.eng.invocationMu.Lock()
	sess := c.eng.invocationSessions[key]
	c.eng.invocationMu.Unlock()
	if sess == nil {
		return ErrInvocationIdle
	}
	interactive, ok := sess.(InteractiveAgentSession)
	if !ok {
		return ErrSteerUnsupported
	}
	if interactive.ActiveTurnID() == "" {
		return ErrInvocationIdle
	}
	return interactive.Steer(ctx, text)
}

func (e *Engine) finishInvocation(targetKey, conversationKey string) {
	key := targetKey + "\x00" + conversationKey
	e.invocationMu.Lock()
	delete(e.activeInvocations, key)
	e.invocationMu.Unlock()
}

func (e *Engine) closeInvocationRuntime(runtime *projectRuntime) {
	if runtime == nil {
		return
	}
	closeCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	runtime.mu.Lock()
	sessions := runtime.sessions
	runtime.sessions = map[string]AgentSession{}
	runtime.mu.Unlock()
	for cacheKey, session := range sessions {
		data := map[string]string{
			"agent_id": runtime.workspace.AgentID, "runtime_id": runtime.workspace.RuntimeID,
			"session_id": sessionObservationID(session), "conversation_id": cacheKey,
		}
		if runtime.agent != nil {
			data["agent_name"] = runtime.agent.Name()
		}
		e.emit(closeCtx, HookSessionEnded, data)
		if detachable, ok := session.(DetachableAgentSession); ok {
			_ = detachable.Detach(closeCtx)
		} else {
			_ = session.Close(closeCtx)
		}
	}
	if runtime.agent != nil {
		_ = runtime.agent.Stop(closeCtx)
	}
}
