package acp

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/wangning19940904/AgentMux/core"
)

// pendingPermission is a session/request_permission waiting for a human.
type pendingPermission struct {
	id      string
	options []permissionOption
	reply   chan permissionOutcome
}

var cancelledOutcome = permissionOutcome{Outcome: "cancelled"}

// requestPermission answers one session/request_permission. The approval
// mode approves what it can (see decide); everything else becomes a
// core.EventPermission and waits for RespondPermission or
// ResolveInteraction, the turn's cancellation, or permissionTimeout, after
// which it is declined.
func (s *session) requestPermission(ctx context.Context, p requestPermissionParams) requestPermissionResult {
	t := s.activeTurn(p.SessionID)
	if t == nil || t.isCancelling() {
		// Not part of a running prompt, or the prompt is being cancelled:
		// the spec's answer for both is the cancelled outcome.
		return requestPermissionResult{Outcome: cancelledOutcome}
	}
	call := t.toolCall(p.ToolCall.fields())
	mode := s.CurrentRuntimeSettings().ApprovalMode
	if decide(mode, s.root, call) == dispositionAllow {
		if option, ok := autoApproveOption(p.Options); ok {
			return selected(option)
		}
	}

	pending := &pendingPermission{
		id:      fmt.Sprintf("%s-perm-%d", s.localID, s.permSeq.Add(1)),
		options: p.Options,
		reply:   make(chan permissionOutcome, 1),
	}
	s.permMu.Lock()
	s.perms[pending.id] = pending
	s.permList = append(s.permList, pending.id)
	s.permMu.Unlock()
	// The turn may have been cancelled or ended between the check above and
	// the registration, after its pending requests were answered.
	if t.isCancelling() || s.activeTurn(p.SessionID) != t {
		if s.takePermission(pending.id) == nil {
			return requestPermissionResult{Outcome: <-pending.reply}
		}
		return requestPermissionResult{Outcome: cancelledOutcome}
	}

	t.emit(permissionEvent(pending, call, s.root.dir, s.opts.permissionTimeout))

	timer := time.NewTimer(s.opts.permissionTimeout)
	defer timer.Stop()
	select {
	case outcome := <-pending.reply:
		return requestPermissionResult{Outcome: outcome}
	case <-timer.C:
		if s.takePermission(pending.id) == nil {
			// Answered at the same moment; that answer stands.
			return requestPermissionResult{Outcome: <-pending.reply}
		}
		return requestPermissionResult{Outcome: declineOutcome(pending.options)}
	case <-ctx.Done():
		// The connection ended; the answer cannot be delivered anyway.
		if s.takePermission(pending.id) == nil {
			return requestPermissionResult{Outcome: <-pending.reply}
		}
		return requestPermissionResult{Outcome: cancelledOutcome}
	}
}

// autoApproveOption picks the agent's own option for an automatic approval:
// allow_once, so nothing is remembered beyond this request; allow_always
// only when the agent offers no one-time approval.
func autoApproveOption(options []permissionOption) (permissionOption, bool) {
	if option, ok := optionOfKind(options, optionAllowOnce); ok {
		return option, true
	}
	return optionOfKind(options, optionAllowAlways)
}

func optionOfKind(options []permissionOption, kind string) (permissionOption, bool) {
	for _, option := range options {
		if option.Kind == kind && option.OptionID != "" {
			return option, true
		}
	}
	return permissionOption{}, false
}

func selected(option permissionOption) requestPermissionResult {
	return requestPermissionResult{Outcome: permissionOutcome{Outcome: "selected", OptionID: option.OptionID}}
}

// declineOutcome is the agent's reject_once option. An agent that offers no
// one-time rejection is answered with the cancelled outcome, which the spec
// tells agents never to treat as approval; reject_always is never chosen for
// the user because it would be remembered.
func declineOutcome(options []permissionOption) permissionOutcome {
	if option, ok := optionOfKind(options, optionRejectOnce); ok {
		return permissionOutcome{Outcome: "selected", OptionID: option.OptionID}
	}
	return cancelledOutcome
}

// outcomeFor translates an AgentMux decision into the agent's own option id.
// accept, acceptForSession, decline and cancel are AgentMux's decisions;
// any other value must be one of the option ids the agent offered and is
// passed through unchanged.
func outcomeFor(options []permissionOption, decision string) (permissionOutcome, error) {
	switch decision {
	case "accept":
		if option, ok := optionOfKind(options, optionAllowOnce); ok {
			return permissionOutcome{Outcome: "selected", OptionID: option.OptionID}, nil
		}
		return permissionOutcome{}, fmt.Errorf("acp: the agent offers no one-time approval for this request; choose one of its options: %s", optionSummary(options))
	case "acceptForSession":
		if option, ok := optionOfKind(options, optionAllowAlways); ok {
			return permissionOutcome{Outcome: "selected", OptionID: option.OptionID}, nil
		}
		if option, ok := optionOfKind(options, optionAllowOnce); ok {
			return permissionOutcome{Outcome: "selected", OptionID: option.OptionID}, nil
		}
		return permissionOutcome{}, fmt.Errorf("acp: the agent offers no approval option for this request")
	case "decline", "":
		return declineOutcome(options), nil
	case "cancel":
		return cancelledOutcome, nil
	}
	for _, option := range options {
		if option.OptionID == decision {
			return permissionOutcome{Outcome: "selected", OptionID: option.OptionID}, nil
		}
	}
	return permissionOutcome{}, fmt.Errorf("acp: %q is not one of the agent's options: %s", decision, optionSummary(options))
}

func optionSummary(options []permissionOption) string {
	parts := make([]string, 0, len(options))
	for _, option := range options {
		parts = append(parts, option.OptionID+" ("+option.Kind+")")
	}
	return strings.Join(parts, ", ")
}

// RespondPermission answers the oldest pending permission request: allow
// with the agent's one-time approval, deny with its one-time rejection (or
// the cancelled outcome when it offers none).
func (s *session) RespondPermission(_ context.Context, allow bool) error {
	s.permMu.Lock()
	var pending *pendingPermission
	if len(s.permList) > 0 {
		pending = s.perms[s.permList[0]]
	}
	s.permMu.Unlock()
	if pending == nil {
		return fmt.Errorf("acp: no permission request is pending")
	}
	decision := "decline"
	if allow {
		decision = "accept"
	}
	return s.ResolveInteraction(context.Background(), pending.id, core.AgentInteractionResponse{Decision: decision})
}

// ResolveInteraction answers the permission request interactionID with an
// AgentMux decision or one of the agent's option ids.
func (s *session) ResolveInteraction(_ context.Context, interactionID string, response core.AgentInteractionResponse) error {
	s.permMu.Lock()
	pending := s.perms[interactionID]
	s.permMu.Unlock()
	if pending == nil {
		return fmt.Errorf("acp: permission request %s is not pending", interactionID)
	}
	outcome, err := outcomeFor(pending.options, strings.TrimSpace(response.Decision))
	if err != nil {
		return err
	}
	if s.takePermission(interactionID) == nil {
		return fmt.Errorf("acp: permission request %s is not pending", interactionID)
	}
	pending.reply <- outcome
	return nil
}

// takePermission removes a pending request; it returns nil when another
// path already answered it.
func (s *session) takePermission(id string) *pendingPermission {
	s.permMu.Lock()
	defer s.permMu.Unlock()
	pending := s.perms[id]
	if pending == nil {
		return nil
	}
	delete(s.perms, id)
	for i, candidate := range s.permList {
		if candidate == id {
			s.permList = append(s.permList[:i], s.permList[i+1:]...)
			break
		}
	}
	return pending
}

// cancelPermissions answers every pending request with the cancelled
// outcome, as the spec requires when a turn is cancelled.
func (s *session) cancelPermissions() {
	s.permMu.Lock()
	pending := s.perms
	s.perms = map[string]*pendingPermission{}
	s.permList = nil
	s.permMu.Unlock()
	for _, p := range pending {
		p.reply <- cancelledOutcome
	}
}

func permissionEvent(p *pendingPermission, call toolCallFields, cwd string, timeout time.Duration) *core.Event {
	kind := deref(call.Kind)
	name, input := toolDisplay(call)
	interaction := &core.AgentInteraction{
		ID:               p.id,
		Kind:             core.AgentInteractionPermissionApproval,
		ItemID:           call.ToolCallID,
		Title:            firstNonEmpty(deref(call.Title), name),
		Description:      "Agent options: " + optionNames(p.options),
		Cwd:              cwd,
		AutoResolutionMs: timeout.Milliseconds(),
	}
	switch kind {
	case "execute":
		interaction.Kind = core.AgentInteractionCommandApproval
		interaction.Command = input
	case "edit", "delete", "move":
		interaction.Kind = core.AgentInteractionFileChangeApproval
		paths, _ := changedPaths(call)
		interaction.Reason = strings.Join(paths, "\n")
	default:
		interaction.Reason = input
	}
	options, _ := json.Marshal(p.options)
	interaction.RawParams = map[string]any{"options": p.options, "toolCall": call}
	return &core.Event{
		Type: core.EventPermission, ItemID: call.ToolCallID, ToolCallID: call.ToolCallID,
		ToolName: name, ToolInput: input, Text: interaction.Title, Interaction: interaction,
		Metadata: map[string]string{
			"acp_permission_options": string(options),
			"acp_tool_kind":          kind,
			"acp_timeout_ms":         strconv.FormatInt(timeout.Milliseconds(), 10),
		},
	}
}

func optionNames(options []permissionOption) string {
	names := make([]string, 0, len(options))
	for _, option := range options {
		names = append(names, firstNonEmpty(option.Name, option.OptionID))
	}
	return strings.Join(names, " / ")
}
