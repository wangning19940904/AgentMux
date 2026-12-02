package superagent

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/wangning19940904/AgentMux/core"
)

func TestApprovalModesOnlyNarrow(t *testing.T) {
	order := []string{core.ApprovalModePlan, core.ApprovalModeManual, core.ApprovalModeAutoEdit, core.ApprovalModeAuto, core.ApprovalModeYolo}
	for callerRank, caller := range order {
		for childRank, child := range order {
			if got, want := ApprovalWithin(caller, child), childRank <= callerRank; got != want {
				t.Errorf("ApprovalWithin(%s, %s) = %v, want %v", caller, child, got, want)
			}
		}
		// A child whose mode this machine cannot read counts as the broadest.
		if ApprovalWithin(caller, "") || ApprovalWithin(caller, "bypass") {
			t.Errorf("a %s caller may start a child of unknown mode", caller)
		}
	}
	// A caller whose mode this machine cannot read counts as the narrowest.
	if !ApprovalWithin("", core.ApprovalModePlan) || ApprovalWithin("", core.ApprovalModeManual) {
		t.Error("a caller of unknown mode is not held to plan")
	}
}

// withModes gives the harness's agent a roster with workers in known
// approval modes, all on this machine.
func (h *harness) withModes() {
	h.t.Helper()
	h.store.mu.Lock()
	h.store.local["planner"] = core.AgentInstance{ID: "planner", Name: "planner", Enabled: true, DefaultApprovalMode: core.ApprovalModePlan}
	h.store.local["editor"] = core.AgentInstance{ID: "editor", Name: "editor", Enabled: true, DefaultApprovalMode: core.ApprovalModeAutoEdit}
	h.store.mu.Unlock()
	h.agent.Workers = append(h.agent.Workers,
		core.SuperAgentWorker{ID: "editor", AgentID: "editor"},
		core.SuperAgentWorker{ID: "planner", AgentID: "planner"},
		core.SuperAgentWorker{ID: "yolo", AgentID: "yolo"},
	)
	h.agent.AutoWorkers, h.agent.WorkerRuntimes, h.agent.AutoWorkerApprovalMode = true, []string{"codex"}, core.ApprovalModeAuto
	if err := h.store.UpsertSuperAgent(context.Background(), h.agent); err != nil {
		h.t.Fatal(err)
	}
}

func TestDispatchStartHeldToTheCallerApprovalMode(t *testing.T) {
	h := newHarness(t)
	gates := h.withDispatch()
	h.withModes()
	h.router.answer = func(core.InvocationRequest) (string, error) { return acceptAnswer("editor"), nil }
	h.ingest("alice", "github:o/r#1", "fix it", true)
	ticket := h.waitRunning()
	token := h.ticketToken(ticket)
	start := func(worker string, ceiling bool) error {
		_, err := h.service.DispatchStart(context.Background(), DispatchRequest{
			Token: token, Worker: worker, Instructions: "check the config", WithinCallerApproval: ceiling,
		})
		return err
	}
	// The caller runs in auto_edit: the same or narrower is allowed.
	for _, worker := range []string{"editor", "planner"} {
		if err := start(worker, true); err != nil {
			t.Fatalf("helper on %s: %v", worker, err)
		}
	}
	// Broader modes are refused, and so is a mode this machine cannot read.
	for worker, mode := range map[string]string{"yolo": "yolo", "auto:codex": "auto", "remote": "unknown here", "local": "unknown here"} {
		err := start(worker, true)
		if dispatchStatus(err) != http.StatusForbidden || !strings.Contains(err.Error(), "approval mode "+mode) {
			t.Fatalf("helper on %s: %v", worker, err)
		}
	}
	// A call without the ceiling, as the worker CLIs make, is unchanged.
	if err := start("yolo", false); err != nil {
		t.Fatalf("a CLI start changed: %v", err)
	}
	gates.open(gates.helper)
	gates.open(gates.parent)
	h.settle()
}
