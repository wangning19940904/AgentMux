package superagent

import (
	"context"
	"net/http"

	"github.com/wangning19940904/AgentMux/core"
)

// The approval-mode ceiling. A call that asks for it (DispatchRequest.
// WithinCallerApproval, which AgentMux's own MCP server sets) may start a
// helper only on a worker whose approval mode allows no more than the
// calling Ticket's worker's: modes only narrow down a chain of work. A mode
// AgentMux cannot read, such as a remote worker's or a framework default,
// counts as the broadest for the helper and the narrowest for the caller.

// approvalRanks orders the approval modes by how much they let a worker do
// without asking, narrowest first.
var approvalRanks = map[string]int{
	core.ApprovalModePlan:     0,
	core.ApprovalModeManual:   1,
	core.ApprovalModeAutoEdit: 2,
	core.ApprovalModeAuto:     3,
	core.ApprovalModeYolo:     4,
}

// ApprovalWithin reports whether a child running in mode child allows no
// more than a caller running in mode caller.
func ApprovalWithin(caller, child string) bool {
	callerRank, ok := approvalRanks[caller]
	if !ok {
		callerRank = 0
	}
	childRank, ok := approvalRanks[child]
	if !ok {
		childRank = len(approvalRanks)
	}
	return childRank <= callerRank
}

// workerApproval is the approval mode a worker on the agent's roster runs
// in, or "" when this machine cannot tell.
func (s *Service) workerApproval(ctx context.Context, agent core.SuperAgent, workerID string) string {
	if runtimeID, _, _, ok := parseAutoWorker(workerID); ok {
		return firstNonEmpty(agent.AutoWorkerApprovalMode, defaultAutoWorkerApproval(runtimeID))
	}
	worker, err := s.rosterWorker(agent, workerID)
	if err != nil {
		return ""
	}
	return s.instanceApproval(ctx, worker)
}

// instanceApproval is the approval mode a resolved worker runs in, read from
// its Agent on this machine, or "" for a worker on another machine.
func (s *Service) instanceApproval(ctx context.Context, worker core.SuperAgentWorker) string {
	if worker.HostID != "" || worker.AgentID == "" {
		return ""
	}
	instance, err := s.store.GetAgentInstance(ctx, worker.AgentID)
	if err != nil || instance == nil {
		return ""
	}
	return instance.DefaultApprovalMode
}

// checkApprovalCeiling refuses a helper whose worker would run in a broader
// approval mode than the calling Ticket's worker.
func (s *Service) checkApprovalCeiling(ctx context.Context, agent core.SuperAgent, ticket core.SuperAgentTicket, workerID string) error {
	caller := s.instanceApproval(ctx, ticket.Worker)
	child := s.workerApproval(ctx, agent, workerID)
	if ApprovalWithin(caller, child) {
		return nil
	}
	return dispatchRefusal(http.StatusForbidden, "worker %q runs in approval mode %s, which allows more than this Ticket's worker (%s); a helper may not have a broader approval mode than its caller, so choose a worker whose mode is the same or narrower",
		workerID, modeName(child), modeName(caller))
}

func modeName(mode string) string {
	if mode == "" {
		return "unknown here"
	}
	return mode
}
