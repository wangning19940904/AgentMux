package claudecode

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/google/uuid"
	"github.com/wangning19940904/AgentMux/core"
)

// relaySession runs each turn like session does (one claude process, resumed
// by native id) but in Claude Code's bidirectional stream-json mode with
// --permission-prompt-tool stdio. Claude then sends a can_use_tool control
// request whenever its permission mode would ask a person, and waits on stdin
// for the answer. Those requests become core permission events and are
// answered through ResolveInteraction, the same path Codex approvals use.
//
// AgentMux never answers on its own: the permission mode is enforced by
// Claude, and every request it forwards waits for a person, the guard, or the
// engine's decline when nobody can be asked.
//
// Newer clients also correlate priority user inputs with native results.
type relaySession struct {
	*session

	writeMu sync.Mutex // serialises stdin writes

	turnMu      sync.Mutex
	stdin       io.WriteCloser
	turnID      string
	active      bool
	interrupted bool
	seq         int
	finishing   bool
	steers      map[string]chan error
	turnDone    chan struct{}
	pending     map[string]*claudePendingRequest // by interaction id
	// Rules and directories a person allowed "for this session". Claude keeps
	// session-scoped grants only for the life of one process, so later turns
	// pass them back as --allowedTools / --add-dir, which Claude enforces.
	sessionRules []string
	sessionDirs  []string
}

type claudePendingRequest struct {
	requestID string
	request   canUseToolRequest
	highRisk  bool
}

var (
	_ core.InteractionResolver = (*relaySession)(nil)
	_ core.NativeSessioned     = (*relaySession)(nil)
)

func newRelaySession(s *session) *relaySession {
	return &relaySession{session: s, pending: map[string]*claudePendingRequest{}}
}

// relayArgs are the one-shot args with the prompt moved to stdin and the
// permission prompts routed to this process.
func (r *relaySession) relayArgs() []string {
	oneShot := r.args("")
	oneShot = oneShot[:len(oneShot)-1] // the prompt goes to stdin instead
	args := make([]string, 0, len(oneShot)+8)
	args = append(args, oneShot[0], "--input-format", "stream-json")
	args = append(args, oneShot[1:]...)
	args = append(args, "--permission-prompt-tool", "stdio")
	r.turnMu.Lock()
	rules := slices.Clone(r.sessionRules)
	dirs := slices.Clone(r.sessionDirs)
	r.turnMu.Unlock()
	if len(rules) > 0 {
		args = append(args, "--allowedTools", strings.Join(rules, ","))
	}
	for _, dir := range dirs {
		args = append(args, "--add-dir", dir)
	}
	return args
}

// Send runs one turn and streams events, relaying permission requests.
func (r *relaySession) Send(ctx context.Context, text string) (<-chan *core.Event, error) {
	r.turnMu.Lock()
	if r.active {
		r.turnMu.Unlock()
		return nil, fmt.Errorf("claude turn already running")
	}
	r.turnMu.Unlock()

	requestedModel := r.CurrentModel()
	cmd := r.command(ctx, r.relayArgs())
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	r.turnMu.Lock()
	r.seq++
	r.stdin = stdin
	r.turnID = fmt.Sprintf("%s-turn-%d", r.id, r.seq)
	r.active = true
	r.finishing = false
	r.steers = make(map[string]chan error)
	r.turnDone = make(chan struct{})
	r.interrupted = false
	r.pending = map[string]*claudePendingRequest{}
	r.turnMu.Unlock()

	if err := r.writeTurnStart(text); err != nil {
		r.endTurn()
		_ = cmd.Wait()
		return nil, err
	}

	out := make(chan *core.Event, 16)
	go func() {
		defer close(out)
		sawResult := r.pump(stdout, requestedModel, func(ev *core.Event) { out <- ev })
		r.endTurn()
		// Drain anything after the result so Claude never blocks on stdout.
		_, _ = io.Copy(io.Discard, stdout)
		err := cmd.Wait()
		r.turnMu.Lock()
		interrupted := r.interrupted
		r.turnMu.Unlock()
		if err != nil && !(sawResult && interrupted) {
			out <- &core.Event{Type: core.EventError, Err: err}
		}
	}()
	return out, nil
}

// pump maps stdout until the turn's result line. It returns whether a result
// arrived.
func (r *relaySession) pump(stdout io.Reader, requestedModel string, emit func(*core.Event)) bool {
	sc := bufio.NewScanner(stdout)
	sc.Buffer(make([]byte, 0, 1024*1024), 16*1024*1024)
	m := &streamMapper{requestedModel: requestedModel}
	var previous string
	for sc.Scan() {
		line := sc.Bytes()
		var envelope struct {
			Type           string          `json:"type"`
			RequestID      string          `json:"request_id"`
			State          string          `json:"state"`
			CommandID      string          `json:"command_uuid"`
			PromptID       string          `json:"user_message_uuid"`
			PromptIDs      []string        `json:"user_message_uuids"`
			TerminalReason string          `json:"terminal_reason"`
			Subtype        string          `json:"subtype"`
			Request        json.RawMessage `json:"request"`
		}
		if json.Unmarshal(line, &envelope) != nil {
			continue
		}
		switch envelope.Type {
		case "control_request":
			if ev := r.handleControlRequest(envelope.RequestID, envelope.Request); ev != nil {
				emit(ev)
			}
			continue
		case "control_cancel_request":
			r.dropRequest(envelope.RequestID)
			continue
		case "control_response":
			continue
		}
		if sid := parseSessionID(line); sid != "" {
			r.mu.Lock()
			r.nativeID = sid
			r.resumeID = sid
			r.mu.Unlock()
		}
		if envelope.Type == "command_lifecycle" {
			if r.steerLifecycle(envelope.CommandID, envelope.State, previous != "") {
				emit(&core.Event{Type: core.EventFinal, Final: true, Text: strings.TrimSuffix(previous, "\n\n")})
				r.closeStdin()
				return true
			}
			continue
		}
		more := false
		if envelope.Type == "result" {
			ids := append(envelope.PromptIDs, envelope.PromptID)
			r.turnMu.Lock()
			aborted := envelope.TerminalReason == "aborted_streaming" || envelope.TerminalReason == "aborted_tools"
			if !aborted {
				for _, id := range ids {
					if ack, ok := r.steers[id]; ok {
						if ack != nil {
							close(ack)
						}
						delete(r.steers, id)
					}
				}
			}
			more = len(r.steers) > 0 && (aborted || (envelope.Subtype == "success" && (len(envelope.PromptIDs) > 0 || envelope.PromptID != "")))
			r.finishing = !more
			r.turnMu.Unlock()
		}
		for _, ev := range m.map_(line) {
			if ev != nil {
				if ev.Type == core.EventOutput || ev.Type == core.EventFinal {
					ev.Text = previous + ev.Text
					if more {
						ev.Type = core.EventOutput
						ev.Final = false
						if ev.Text != "" {
							previous = ev.Text + "\n\n"
						}
						m.buf = ""
					}
				}
				emit(ev)
			}
		}
		if envelope.Type == "result" && !more {
			// The input and all correlated follow-ups have settled.
			r.closeStdin()
			return true
		}
	}
	return false
}

// The relay accepts a priority follow-up at Claude's next input boundary.
type steerableRelay struct{ *relaySession }

var _ core.InteractiveAgentSession = (*steerableRelay)(nil)

func (r *steerableRelay) ActiveTurnID() string {
	r.turnMu.Lock()
	defer r.turnMu.Unlock()
	return r.turnID
}
func (r *steerableRelay) Interrupt(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return r.writeJSON(map[string]any{"type": "control_request", "request_id": uuid.NewString(), "request": map[string]string{"subtype": "interrupt"}})
}

// A queued frame confirms receipt only. A started frame confirms Claude
// picked up the follow-up; refusals are safe for the engine to keep queued.
func (r *relaySession) steerLifecycle(id, state string, heldResult bool) bool {
	r.turnMu.Lock()
	defer r.turnMu.Unlock()
	ack, ok := r.steers[id]
	if !ok {
		return false
	}
	switch state {
	case "started":
		if ack != nil {
			close(ack)
			r.steers[id] = nil
		}
	case "refused", "discarded", "cancelled":
		if ack != nil {
			ack <- &core.SteerRejectedError{Reason: "Claude follow-up " + state}
			close(ack)
		}
		delete(r.steers, id)
		if heldResult && len(r.steers) == 0 {
			r.finishing = true
			return true
		}
	}
	return false
}

func (r *steerableRelay) Steer(ctx context.Context, text string) error {
	r.turnMu.Lock()
	if !r.active || r.finishing || r.stdin == nil || ctx.Err() != nil {
		r.turnMu.Unlock()
		return &core.SteerRejectedError{Reason: "Claude turn is no longer accepting input"}
	}
	id := uuid.NewString()
	ack := make(chan error, 1)
	done := r.turnDone
	stdin := r.stdin
	r.steers[id] = ack
	r.turnMu.Unlock()
	data, err := json.Marshal(map[string]any{"type": "user", "session_id": "", "parent_tool_use_id": nil, "uuid": id, "priority": "next", "message": map[string]string{"role": "user", "content": text}})
	if err != nil {
		return err
	}
	r.writeMu.Lock()
	_, err = stdin.Write(append(data, '\n'))
	r.writeMu.Unlock()
	if err != nil {
		r.turnMu.Lock()
		delete(r.steers, id)
		r.turnMu.Unlock()
		return err
	}
	select {
	case err := <-ack:
		return err
	case <-done:
		select {
		case err := <-ack:
			return err
		default:
			return fmt.Errorf("Claude ended before confirming the follow-up")
		}
	case <-ctx.Done():
		return ctx.Err()
	}
}
func (r *relaySession) writeTurnStart(text string) error {
	if err := r.writeJSON(map[string]any{
		"type": "control_request", "request_id": r.id + "-init",
		"request": map[string]any{"subtype": "initialize"},
	}); err != nil {
		return err
	}
	return r.writeJSON(map[string]any{
		"type": "user", "uuid": uuid.NewString(), "session_id": "", "parent_tool_use_id": nil,
		"message": map[string]any{
			"role":    "user",
			"content": []map[string]string{{"type": "text", "text": text}},
		},
	})
}

func (r *relaySession) writeJSON(v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	r.turnMu.Lock()
	stdin := r.stdin
	r.turnMu.Unlock()
	if stdin == nil {
		return fmt.Errorf("claude turn is not active")
	}
	r.writeMu.Lock()
	defer r.writeMu.Unlock()
	_, err = stdin.Write(append(data, '\n'))
	return err
}

func (r *relaySession) closeStdin() {
	r.turnMu.Lock()
	stdin := r.stdin
	r.stdin = nil
	r.turnMu.Unlock()
	if stdin != nil {
		r.writeMu.Lock()
		_ = stdin.Close()
		r.writeMu.Unlock()
	}
}

// endTurn settles the turn's state. Requests still pending are dropped: the
// Claude process either cancelled them itself (interrupt) or is gone, so a
// later answer is refused instead of reaching a different turn.
func (r *relaySession) endTurn() {
	r.closeStdin()
	r.turnMu.Lock()
	if r.turnDone != nil {
		close(r.turnDone)
		r.turnDone = nil
	}
	r.active = false
	r.turnID = ""
	r.pending = map[string]*claudePendingRequest{}
	r.turnMu.Unlock()
}

// canUseToolRequest is the request body of a can_use_tool control request.
type canUseToolRequest struct {
	Subtype                 string           `json:"subtype"`
	ToolName                string           `json:"tool_name"`
	DisplayName             string           `json:"display_name"`
	Title                   string           `json:"title"`
	Description             string           `json:"description"`
	Input                   json.RawMessage  `json:"input"`
	PermissionSuggestions   []map[string]any `json:"permission_suggestions"`
	BlockedPath             string           `json:"blocked_path"`
	DecisionReason          string           `json:"decision_reason"`
	ToolUseID               string           `json:"tool_use_id"`
	RequiresUserInteraction bool             `json:"requires_user_interaction"`
}

func (r *relaySession) handleControlRequest(requestID string, raw json.RawMessage) *core.Event {
	var req canUseToolRequest
	if requestID == "" || json.Unmarshal(raw, &req) != nil || req.Subtype != "can_use_tool" {
		// Hooks, SDK MCP servers and other host callbacks are never
		// registered by AgentMux; answer so Claude is not left waiting.
		_ = r.writeJSON(map[string]any{
			"type": "control_response",
			"response": map[string]any{
				"subtype": "error", "request_id": requestID,
				"error": fmt.Sprintf("AgentMux does not handle control request %q", req.Subtype),
			},
		})
		return nil
	}
	interaction := r.interactionFor(requestID, req)
	r.turnMu.Lock()
	if !r.active {
		r.turnMu.Unlock()
		return nil
	}
	r.pending[interaction.ID] = &claudePendingRequest{requestID: requestID, request: req, highRisk: interaction.HighRisk}
	r.turnMu.Unlock()
	return &core.Event{
		Type:        core.EventPermission,
		TurnID:      interaction.TurnID,
		ItemID:      interaction.ItemID,
		ToolCallID:  req.ToolUseID,
		ToolName:    req.ToolName,
		Interaction: interaction,
		Metadata:    claudeEventMetadata("permission"),
	}
}

func (r *relaySession) dropRequest(requestID string) {
	r.turnMu.Lock()
	defer r.turnMu.Unlock()
	for id, pending := range r.pending {
		if pending.requestID == requestID {
			delete(r.pending, id)
		}
	}
}

func (r *relaySession) interactionID(requestID string) string {
	return "claude-" + r.id + "-" + requestID
}

func (r *relaySession) interactionFor(requestID string, req canUseToolRequest) *core.AgentInteraction {
	r.turnMu.Lock()
	turnID := r.turnID
	r.turnMu.Unlock()
	interaction := &core.AgentInteraction{
		ID:       r.interactionID(requestID),
		ThreadID: r.NativeSessionID(),
		TurnID:   turnID,
		ItemID:   req.ToolUseID,
		Cwd:      r.workDir,
	}
	var input map[string]any
	_ = json.Unmarshal(req.Input, &input)
	switch {
	case req.ToolName == "AskUserQuestion":
		interaction.Kind = core.AgentInteractionUserInput
		interaction.Title = "需要补充信息"
		interaction.Cwd = ""
		interaction.Questions = askUserQuestions(input)
		return interaction
	case req.ToolName == "Bash":
		interaction.Kind = core.AgentInteractionCommandApproval
		interaction.Title = "命令执行审批"
		interaction.Command, _ = input["command"].(string)
		interaction.Reason = firstNonEmpty(req.DecisionReason, req.Description)
	case isClaudeFileTool(req.ToolName):
		interaction.Kind = core.AgentInteractionFileChangeApproval
		interaction.Title = "文件修改审批"
		path, _ := input["file_path"].(string)
		if path == "" {
			path, _ = input["notebook_path"].(string)
		}
		interaction.Reason = firstNonEmpty(req.DecisionReason, req.Description, path)
		interaction.Description = req.ToolName + " " + path
	default:
		interaction.Kind = core.AgentInteractionPermissionApproval
		interaction.Title = "工具调用审批"
		name := firstNonEmpty(req.Title, req.DisplayName, req.ToolName)
		interaction.Description = strings.TrimSpace(name + " " + summarizeToolInput(req.Input))
		interaction.Reason = firstNonEmpty(req.DecisionReason, req.Description)
	}
	if req.BlockedPath != "" && !strings.Contains(interaction.Reason, req.BlockedPath) {
		interaction.Reason = strings.TrimSpace(interaction.Reason + "\n" + req.BlockedPath)
	}
	interaction.HighRisk = claudeHighRisk(req, interaction.Command, r.workDir)
	return interaction
}

func isClaudeFileTool(name string) bool {
	switch name {
	case "Edit", "MultiEdit", "Write", "NotebookEdit":
		return true
	}
	return false
}

// claudeHighRisk marks requests that may only be allowed once. Without a
// permission suggestion Claude offers nothing to scope a session grant to.
func claudeHighRisk(req canUseToolRequest, command, workDir string) bool {
	if len(sessionScopedSuggestions(req.PermissionSuggestions)) == 0 {
		return true
	}
	if req.BlockedPath != "" && workDir != "" && !pathWithin(workDir, req.BlockedPath) {
		return true
	}
	command = strings.ToLower(strings.TrimSpace(command))
	for _, marker := range []string{
		"git commit", "git push", "gh pr create", "deploy", "publish", "release",
		"rm ", "rmdir ", "git clean", "git reset --hard", "sudo ", "curl ", "wget ", "ssh ", "scp ", "mail ", "send ",
	} {
		if strings.Contains(command, marker) {
			return true
		}
	}
	return false
}

// pathWithin reports whether path is inside dir. Claude reports resolved
// paths (/private/var on macOS), so symlinks in dir are resolved too.
func pathWithin(dir, path string) bool {
	within := func(dir string) bool {
		rel, err := filepath.Rel(dir, path)
		return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
	}
	if within(dir) {
		return true
	}
	resolved, err := filepath.EvalSymlinks(dir)
	return err == nil && within(resolved)
}

// askUserQuestions maps AskUserQuestion input to core questions. Claude keys
// answers by question text, so the id is the question's position.
func askUserQuestions(input map[string]any) []core.InteractionQuestion {
	raw, _ := input["questions"].([]any)
	out := make([]core.InteractionQuestion, 0, len(raw))
	for i, value := range raw {
		q, _ := value.(map[string]any)
		text, _ := q["question"].(string)
		if strings.TrimSpace(text) == "" {
			continue
		}
		header, _ := q["header"].(string)
		item := core.InteractionQuestion{ID: fmt.Sprintf("q%d", i+1), Header: header, Question: text, Other: true}
		options, _ := q["options"].([]any)
		for _, rawOption := range options {
			option, _ := rawOption.(map[string]any)
			label, _ := option["label"].(string)
			if label == "" {
				continue
			}
			description, _ := option["description"].(string)
			item.Options = append(item.Options, core.InteractionOption{Label: label, Description: description})
		}
		out = append(out, item)
	}
	return out
}

// sessionScopedSuggestions returns Claude's own permission suggestions moved
// to the "session" destination, so allowing for the session never writes a
// settings file.
func sessionScopedSuggestions(suggestions []map[string]any) []map[string]any {
	var out []map[string]any
	for _, suggestion := range suggestions {
		switch suggestion["type"] {
		case "addRules":
			if behavior, _ := suggestion["behavior"].(string); behavior != "allow" {
				continue
			}
		case "addDirectories":
		default:
			continue
		}
		scoped := make(map[string]any, len(suggestion))
		for k, v := range suggestion {
			scoped[k] = v
		}
		scoped["destination"] = "session"
		out = append(out, scoped)
	}
	return out
}

// RespondPermission answers a pending request (Claude asks one at a time in
// practice); the engine prefers ResolveInteraction for resolvers.
func (r *relaySession) RespondPermission(ctx context.Context, allow bool) error {
	r.turnMu.Lock()
	var id string
	for candidate := range r.pending {
		if id == "" || candidate < id {
			id = candidate
		}
	}
	r.turnMu.Unlock()
	if id == "" {
		return fmt.Errorf("no pending Claude permission request")
	}
	decision := "decline"
	if allow {
		decision = "accept"
	}
	return r.ResolveInteraction(ctx, id, core.AgentInteractionResponse{Decision: decision})
}

// ResolveInteraction answers one can_use_tool request. Decisions follow the
// Codex vocabulary: accept, acceptForSession, decline, cancel (decline and
// stop the turn). Questions take Answers keyed by question id.
func (r *relaySession) ResolveInteraction(_ context.Context, interactionID string, response core.AgentInteractionResponse) error {
	r.turnMu.Lock()
	pending, ok := r.pending[interactionID]
	if ok {
		delete(r.pending, interactionID)
	}
	r.turnMu.Unlock()
	if !ok {
		return fmt.Errorf("Claude interaction %q is not pending", interactionID)
	}
	result, err := r.permissionResult(pending, response)
	if err != nil {
		r.turnMu.Lock()
		if r.active {
			r.pending[interactionID] = pending
		}
		r.turnMu.Unlock()
		return err
	}
	if result["interrupt"] == true {
		// Claude ends the turn with a result and then exits with status 1.
		r.turnMu.Lock()
		r.interrupted = true
		r.turnMu.Unlock()
	}
	return r.writeJSON(map[string]any{
		"type": "control_response",
		"response": map[string]any{
			"subtype": "success", "request_id": pending.requestID, "response": result,
		},
	})
}

func (r *relaySession) permissionResult(pending *claudePendingRequest, response core.AgentInteractionResponse) (map[string]any, error) {
	req := pending.request
	decision := strings.TrimSpace(response.Decision)
	input := map[string]any{}
	_ = json.Unmarshal(req.Input, &input)
	deny := func(message string, interrupt bool) map[string]any {
		out := map[string]any{"behavior": "deny", "message": message}
		if interrupt {
			out["interrupt"] = true
		}
		return out
	}
	if req.ToolName == "AskUserQuestion" {
		if decision == "decline" || decision == "cancel" {
			return deny("The user declined to answer.", decision == "cancel"), nil
		}
		answers := map[string]any{}
		for _, question := range askUserQuestions(input) {
			values := make([]string, 0, len(response.Answers[question.ID]))
			for _, value := range response.Answers[question.ID] {
				if value = strings.TrimSpace(value); value != "" {
					values = append(values, value)
				}
			}
			if len(values) > 0 {
				answers[question.Question] = strings.Join(values, ", ")
			}
		}
		if len(answers) == 0 {
			return deny("The user did not answer.", false), nil
		}
		input["answers"] = answers
		return map[string]any{"behavior": "allow", "updatedInput": input}, nil
	}
	switch decision {
	case "accept":
		return map[string]any{"behavior": "allow", "updatedInput": input}, nil
	case "acceptForSession":
		if pending.highRisk {
			return nil, fmt.Errorf("high-risk actions cannot be approved for the session")
		}
		updates := sessionScopedSuggestions(req.PermissionSuggestions)
		r.rememberSessionGrants(updates)
		return map[string]any{"behavior": "allow", "updatedInput": input, "updatedPermissions": updates}, nil
	case "decline", "":
		return deny("The user declined this action.", false), nil
	case "cancel":
		return deny("The user declined this action and stopped the turn.", true), nil
	default:
		return nil, fmt.Errorf("unsupported Claude approval decision %q", decision)
	}
}

// rememberSessionGrants keeps allow rules and directories for later turns.
func (r *relaySession) rememberSessionGrants(updates []map[string]any) {
	r.turnMu.Lock()
	defer r.turnMu.Unlock()
	for _, update := range updates {
		switch update["type"] {
		case "addRules":
			rules, _ := update["rules"].([]any)
			for _, raw := range rules {
				rule, _ := raw.(map[string]any)
				tool, _ := rule["toolName"].(string)
				if tool == "" {
					continue
				}
				spec := tool
				if content, _ := rule["ruleContent"].(string); content != "" {
					spec += "(" + content + ")"
				}
				if !slices.Contains(r.sessionRules, spec) {
					r.sessionRules = append(r.sessionRules, spec)
				}
			}
		case "addDirectories":
			dirs, _ := update["directories"].([]any)
			for _, raw := range dirs {
				if dir, _ := raw.(string); dir != "" && !slices.Contains(r.sessionDirs, dir) {
					r.sessionDirs = append(r.sessionDirs, dir)
				}
			}
		}
	}
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}
