package superagent

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/wangning19940904/AgentMux/core"
	"github.com/wangning19940904/AgentMux/workspace"
)

// sharedTicket runs one Ticket to ready on the local worker, whose Agent
// shares dir with every Ticket.
func (h *harness) sharedTicket(dir, thread string) core.SuperAgentTicket {
	h.t.Helper()
	h.setLocalAgent(core.AgentInstance{ID: "coder", Name: "coder", Enabled: true, WorkDir: dir})
	h.ingest("alice", thread, "job", true)
	h.settle()
	tickets, _ := h.store.ListSuperAgentThreadTickets(context.Background(), h.agent.ID, thread)
	if len(tickets) != 1 || tickets[0].Status != core.SuperAgentTicketReady {
		h.t.Fatalf("tickets = %+v", tickets)
	}
	return tickets[0]
}

// followUp sends the Ticket's worker one more message and runs it.
func (h *harness) followUp(ticket core.SuperAgentTicket) {
	h.t.Helper()
	h.router.answer = func(core.InvocationRequest) (string, error) {
		return "<agentmux-action>{\"action\":\"attach\",\"ticket_id\":\"" + ticket.ID + "\",\"instructions\":\"one more thing\"}</agentmux-action>", nil
	}
	h.ingest("alice", ticket.ThreadKey, "one more thing", true)
	h.settle()
}

func (h *harness) storedTicket(id string) core.SuperAgentTicket {
	h.t.Helper()
	ticket, err := h.store.GetSuperAgentTicket(context.Background(), id)
	if err != nil || ticket == nil {
		h.t.Fatalf("ticket %s: %v", id, err)
	}
	return *ticket
}

// sweepFoldersAfter moves the clock on, sweeps, and waits for the folder
// removals the sweep started.
func (h *harness) sweepFoldersAfter(duration time.Duration) {
	h.t.Helper()
	h.sweepAfter(duration)
	h.service.wg.Wait()
}

func TestASharedWorkerGetsATicketFolderThatGoesOnceTheTicketIsQuiet(t *testing.T) {
	h := newHarness(t)
	shared := t.TempDir()
	ticket := h.sharedTicket(shared, "github:o/r#1")

	state, _ := h.service.stateDir()
	want := filepath.Join(state, ticketFoldersDir, h.agent.ID, ticket.ID)
	if ticket.Folder == nil || ticket.Folder.Path != want || ticket.Folder.HostID != "" {
		t.Fatalf("folder = %+v, want %s", ticket.Folder, want)
	}
	if info, err := os.Stat(want); err != nil || !info.IsDir() {
		t.Fatalf("the folder is made: %v", err)
	}
	input := h.workers.calls[0].input
	if !strings.HasPrefix(input, "TICKET FOLDER: "+want+"\n") || !strings.Contains(input, "not in "+shared) {
		t.Fatalf("the worker is told where its files go:\n%s", input)
	}

	// The worker's own clone, with a commit that is on no remote.
	upstream := newRepo(t)
	clone := filepath.Join(want, "clone")
	runGit(t, want, "clone", "-q", upstream, clone)
	writeFile(t, filepath.Join(clone, "fix.txt"), "fix\n")
	runGit(t, clone, "add", "-A")
	runGit(t, clone, "commit", "-q", "-m", "fix")

	h.sweepFoldersAfter(quietWorktreeAge - time.Hour)
	if _, err := os.Stat(want); err != nil {
		t.Fatalf("a follow-up may still come, so the folder stays: %v", err)
	}
	h.sweepFoldersAfter(2 * time.Hour)
	if _, err := os.Lstat(want); !os.IsNotExist(err) {
		t.Fatalf("the quiet ticket's folder is removed: %v", err)
	}
	got := h.storedTicket(ticket.ID)
	archive := filepath.Join(state, ticketFoldersDir, h.agent.ID, ticketFolderArchiveDir, ticket.ID+".tar.gz")
	if got.Folder == nil || got.Folder.RemovedAt.IsZero() || got.Folder.Archive != archive {
		t.Fatalf("folder = %+v", got.Folder)
	}
	if _, err := os.Stat(archive); err != nil {
		t.Fatalf("the local-only commit is archived: %v", err)
	}
	if _, err := os.Stat(shared); err != nil {
		t.Fatalf("the shared directory stays: %v", err)
	}

	// A follow-up gets a new folder and hears where the old work went.
	h.followUp(ticket)
	again := h.storedTicket(ticket.ID)
	if again.Folder == nil || !again.Folder.RemovedAt.IsZero() {
		t.Fatalf("folder = %+v", again.Folder)
	}
	last := h.workers.calls[len(h.workers.calls)-1].input
	if !strings.HasPrefix(last, "TICKET FOLDER: "+want+"\n") || !strings.Contains(last, archive) {
		t.Fatalf("the follow-up names the archive:\n%s", last)
	}
}

func TestATicketFolderIsNamedOnlyOnce(t *testing.T) {
	h := newHarness(t)
	ticket := h.sharedTicket(t.TempDir(), "github:o/r#1")
	h.followUp(ticket)
	if h.workers.callCount() != 2 {
		t.Fatalf("calls = %d", h.workers.callCount())
	}
	if got := h.storedTicket(ticket.ID); got.Folder == nil || got.Folder.Path != ticket.Folder.Path {
		t.Fatalf("folder = %+v", got.Folder)
	}
	for _, call := range h.workers.calls[1:] {
		if strings.Contains(call.input, "TICKET FOLDER") {
			t.Fatalf("the worker already knows its folder:\n%s", call.input)
		}
	}
}

func TestAWorktreeWorkerGetsNoTicketFolder(t *testing.T) {
	h := newHarness(t)
	ticket, _ := h.worktreeTicket(newRepo(t), "github:o/r#1")
	if ticket.Folder != nil {
		t.Fatalf("a worker with its own worktree needs no folder: %+v", ticket.Folder)
	}
}

// folderMachines is a fleet whose remote machines keep ticket folders, or,
// when outdated, do not know of them.
type folderMachines struct {
	*workerStub
	outdated bool
	mu       sync.Mutex
	made     []TicketFolderRequest
	removed  []TicketFolderRequest
}

func (f *folderMachines) Describe(_ context.Context, worker core.SuperAgentWorker) (*core.AgentInstance, error) {
	return &core.AgentInstance{ID: worker.AgentID, WorkDir: "/home/tiger/bytedance"}, nil
}

func (f *folderMachines) TicketFolder(_ context.Context, hostID string, request TicketFolderRequest) (string, error) {
	if f.outdated {
		return "", ErrMachineOutdated
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.made = append(f.made, request)
	return "/home/tiger/.agentmux/ticket-folders/" + request.OwnerID + "/" + request.TicketID, nil
}

func (f *folderMachines) RemoveTicketFolder(_ context.Context, hostID string, request TicketFolderRequest) (workspace.TicketFolderRemoval, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.removed = append(f.removed, request)
	return workspace.TicketFolderRemoval{Removed: true}, nil
}

func remoteFolderHarness(t *testing.T, outdated bool) (*harness, *folderMachines) {
	h := newHarness(t)
	machines := &folderMachines{workerStub: h.workers, outdated: outdated}
	h.service.workers = machines
	h.router.answer = func(core.InvocationRequest) (string, error) { return acceptAnswer("remote"), nil }
	return h, machines
}

func TestARemoteSharedWorkersFolderIsMadeAndRemovedOnItsMachine(t *testing.T) {
	h, machines := remoteFolderHarness(t, false)
	h.ingest("alice", "github:o/r#1", "job", true)
	h.settle()
	tickets, _ := h.store.ListSuperAgentThreadTickets(context.Background(), h.agent.ID, "github:o/r#1")
	if len(tickets) != 1 || tickets[0].Status != core.SuperAgentTicketReady {
		t.Fatalf("tickets = %+v", tickets)
	}
	ticket := tickets[0]
	want := TicketFolderRequest{OwnerID: h.agent.ID, TicketID: ticket.ID}
	if len(machines.made) != 1 || machines.made[0] != want {
		t.Fatalf("made = %+v", machines.made)
	}
	if ticket.Folder == nil || ticket.Folder.HostID != "host-1" || !strings.HasSuffix(ticket.Folder.Path, ticket.ID) {
		t.Fatalf("folder = %+v", ticket.Folder)
	}
	if input := h.workers.calls[0].input; !strings.HasPrefix(input, "TICKET FOLDER: "+ticket.Folder.Path) || !strings.Contains(input, "not in /home/tiger/bytedance") {
		t.Fatalf("input:\n%s", input)
	}

	h.sweepFoldersAfter(quietWorktreeAge + time.Hour)
	if len(machines.removed) != 1 || machines.removed[0] != want {
		t.Fatalf("removed = %+v", machines.removed)
	}
	if got := h.storedTicket(ticket.ID); got.Folder == nil || got.Folder.RemovedAt.IsZero() {
		t.Fatalf("folder = %+v", got.Folder)
	}
	// It is removed once.
	h.sweepFoldersAfter(worktreeSweepInterval + time.Minute)
	if len(machines.removed) != 1 {
		t.Fatalf("removed = %+v", machines.removed)
	}
}

func TestAnOutdatedMachineKeepsWorkingWithoutATicketFolder(t *testing.T) {
	h, machines := remoteFolderHarness(t, true)
	h.ingest("alice", "github:o/r#1", "job", true)
	h.settle()
	tickets, _ := h.store.ListSuperAgentThreadTickets(context.Background(), h.agent.ID, "github:o/r#1")
	if len(tickets) != 1 || tickets[0].Status != core.SuperAgentTicketReady || tickets[0].Folder != nil {
		t.Fatalf("tickets = %+v", tickets)
	}
	if strings.Contains(h.workers.calls[0].input, "TICKET FOLDER") || len(machines.made) != 0 {
		t.Fatalf("no folder to name:\n%s", h.workers.calls[0].input)
	}
}

func TestTicketFolderRequestsAreChecked(t *testing.T) {
	h := newHarness(t)
	for _, request := range []TicketFolderRequest{
		{OwnerID: h.agent.ID, TicketID: "../../etc"},
		{OwnerID: h.agent.ID, TicketID: "tkt_../x"},
		{OwnerID: h.agent.ID, TicketID: "notaticket"},
		{OwnerID: "../x", TicketID: "tkt_1"},
	} {
		if _, err := h.service.TicketFolder(context.Background(), request); err == nil {
			t.Fatalf("%+v was accepted", request)
		}
		if _, err := h.service.RemoveTicketFolder(context.Background(), request); err == nil {
			t.Fatalf("removing %+v was accepted", request)
		}
	}
}
