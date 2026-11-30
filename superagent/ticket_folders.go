package superagent

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/wangning19940904/AgentMux/core"
	"github.com/wangning19940904/AgentMux/workspace"
)

// Ticket folders. A worker that shares its Agent's directory with other
// Tickets (needsWorkspace) is given a folder of the Ticket's own on its
// machine, and told to make its clones, worktrees, downloads and evidence
// there instead of beside the projects in the shared directory. The folder
// belongs to the Ticket, so it is removed once the Ticket has been finished
// and quiet as long as a ticket worktree would be (worktree_cleanup.go). Work
// that existed only there, commits on no remote and uncommitted changes, is
// archived on the same machine first, and the archive is kept for
// ticketFolderArchiveAge.
//
// Every machine keeps its folders in one place, whichever agent they are for:
//
//	<state>/ticket-folders/<super agent id>/<ticket id>/
//	<state>/ticket-folders/<super agent id>/archive/<ticket id>.tar.gz
//
// A remote worker's folder is made and removed by its own machine, which the
// agent's machine asks through ticketFolderPath and ticketFolderRemovePath.

const (
	ticketFoldersDir       = "ticket-folders"
	ticketFolderArchiveDir = "archive"
	ticketFolderArchiveAge = 90 * 24 * time.Hour
	ticketFolderPath       = "/api/v1/super-agents/workers/ticket-folder"
	ticketFolderRemovePath = "/api/v1/super-agents/workers/ticket-folder/remove"
	// ticketFolderRemoveWait bounds one removal: a folder can hold tens of
	// gigabytes of builds.
	ticketFolderRemoveWait = 30 * time.Minute
)

// TicketFolderRequest names a Ticket's folder on the machine asked.
type TicketFolderRequest struct {
	OwnerID  string `json:"owner_id"`
	TicketID string `json:"ticket_id"`
}

// TicketFolderAnswer is where a Ticket's folder is.
type TicketFolderAnswer struct {
	Path string `json:"path"`
}

// ticketFolderMachine reaches another machine's ticket folders. Fleet is one.
type ticketFolderMachine interface {
	TicketFolder(ctx context.Context, hostID string, request TicketFolderRequest) (string, error)
	RemoveTicketFolder(ctx context.Context, hostID string, request TicketFolderRequest) (workspace.TicketFolderRemoval, error)
}

func validTicketID(id string) bool {
	rest, ok := strings.CutPrefix(id, "tkt_")
	if !ok || rest == "" || len(id) > 64 {
		return false
	}
	for _, r := range rest {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_') {
			return false
		}
	}
	return true
}

// ticketFolderPaths are a Ticket's folder and its archive on this machine.
func (s *Service) ticketFolderPaths(request TicketFolderRequest) (folder, archive string, err error) {
	owner, ticket := strings.TrimSpace(request.OwnerID), strings.TrimSpace(request.TicketID)
	if err := validSuperAgentID(owner); err != nil || len(owner) > 128 {
		return "", "", fmt.Errorf("%w: invalid owner id", ErrInvalid)
	}
	if !validTicketID(ticket) {
		return "", "", fmt.Errorf("%w: invalid ticket id", ErrInvalid)
	}
	state, err := s.stateDir()
	if err != nil {
		return "", "", err
	}
	root := filepath.Join(state, ticketFoldersDir, owner)
	return filepath.Join(root, ticket), filepath.Join(root, ticketFolderArchiveDir, ticket+".tar.gz"), nil
}

// TicketFolder makes a Ticket's folder on this machine, for an agent here or
// on another machine, and returns its path. It is idempotent.
func (s *Service) TicketFolder(_ context.Context, request TicketFolderRequest) (string, error) {
	folder, _, err := s.ticketFolderPaths(request)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(folder, 0o755); err != nil {
		return "", fmt.Errorf("create the ticket folder: %w", err)
	}
	return folder, nil
}

// RemoveTicketFolder removes a Ticket's folder on this machine after
// archiving what existed only there, and drops archives that have been kept
// long enough. The agent's machine makes sure the Ticket is not running.
func (s *Service) RemoveTicketFolder(ctx context.Context, request TicketFolderRequest) (workspace.TicketFolderRemoval, error) {
	folder, archive, err := s.ticketFolderPaths(request)
	if err != nil {
		return workspace.TicketFolderRemoval{}, err
	}
	if err := os.MkdirAll(filepath.Dir(archive), 0o700); err != nil {
		return workspace.TicketFolderRemoval{}, err
	}
	removal, err := workspace.RemoveTicketFolder(ctx, folder, archive)
	workspace.PruneTicketFolderArchives(filepath.Dir(archive), ticketFolderArchiveAge, s.now())
	return removal, err
}

// ensureTicketFolder gives a Ticket whose worker shares its directory a
// folder of its own, and returns a note telling the worker about it, empty
// when the worker already knows. A machine that cannot make one leaves the
// worker as it was.
func (s *Service) ensureTicketFolder(ctx context.Context, ticket core.SuperAgentTicket) string {
	if !needsWorkspace(ticket) || (ticket.Folder != nil && ticket.Folder.RemovedAt.IsZero()) {
		return ""
	}
	request := TicketFolderRequest{OwnerID: ticket.SuperAgentID, TicketID: ticket.ID}
	var path string
	var err error
	if ticket.Worker.HostID == "" {
		path, err = s.TicketFolder(ctx, request)
	} else if machine, ok := s.workers.(ticketFolderMachine); ok {
		callCtx, cancel := context.WithTimeout(ctx, machineCallWait)
		path, err = machine.TicketFolder(callCtx, ticket.Worker.HostID, request)
		cancel()
	} else {
		return ""
	}
	if err != nil {
		if !errors.Is(err, ErrMachineOutdated) && ctx.Err() == nil {
			s.log.Warn("make a ticket folder", "ticket", ticket.ID, "err", err)
		}
		return ""
	}
	previous := ticket.Folder
	folder := &core.SuperAgentTicketFolder{HostID: ticket.Worker.HostID, Path: path, CreatedAt: s.now().UTC()}
	if err := s.mutateTicket(ctx, ticket.ID, func(current *core.SuperAgentTicket) error {
		current.Folder = folder
		return nil
	}); err != nil {
		s.log.Warn("record a ticket folder", "ticket", ticket.ID, "err", err)
		return ""
	}
	return ticketFolderNote(*folder, previous, ticket.Workspace)
}

// ticketFolderNote tells a worker where its Ticket's files go.
func ticketFolderNote(folder core.SuperAgentTicketFolder, previous *core.SuperAgentTicketFolder, shared *core.SuperAgentTicketWorkspace) string {
	var note strings.Builder
	fmt.Fprintf(&note, "TICKET FOLDER: %s\n", folder.Path)
	note.WriteString("This folder belongs to this ticket alone. Make every new clone, git worktree, download, build, log and evidence file for this ticket inside it")
	if shared != nil && shared.Dir != "" && shared.Dir != hostedDefaultDir {
		fmt.Fprintf(&note, ", not in %s or elsewhere", shared.Dir)
	}
	note.WriteString(". Read and run existing projects where they are, but add a worktree or clone here instead of beside them. ")
	note.WriteString("AgentMux deletes this folder some days after the ticket is finished; commits on no remote and uncommitted changes to tracked files are archived first, but nothing else is kept, so push or report what must last.\n")
	if previous != nil && !previous.RemovedAt.IsZero() {
		fmt.Fprintf(&note, "This ticket's earlier folder was removed on %s.", previous.RemovedAt.Format("2006-01-02"))
		if previous.Archive != "" {
			fmt.Fprintf(&note, " The work that existed only there is in %s (git bundles and patches; see MANIFEST.json inside).", previous.Archive)
		}
		note.WriteString("\n")
	}
	return note.String()
}

// removableFolder reports whether a Ticket's folder is due for removal: the
// Ticket is finished, quiet for as long as its worktree would be, and not
// running.
func (s *Service) removableFolder(ticket core.SuperAgentTicket, now time.Time) bool {
	if ticket.Folder == nil || ticket.Folder.Path == "" || !ticket.Folder.RemovedAt.IsZero() || ticket.FinishedAt.IsZero() {
		return false
	}
	age := quietWorktreeAge
	if ticket.Status == core.SuperAgentTicketStopped {
		age = stoppedWorktreeAge
	}
	quietSince := ticket.FinishedAt
	if ticket.UpdatedAt.After(quietSince) {
		quietSince = ticket.UpdatedAt
	}
	if now.Sub(quietSince) < age {
		return false
	}
	s.mu.Lock()
	_, running := s.running[ticket.SuperAgentID+"|"+ticket.ID]
	s.mu.Unlock()
	return !running
}

// sweepTicketFolders removes the folders of finished Tickets in the
// background, since one can take minutes, and records each removal. At most
// one sweep runs at a time.
func (s *Service) sweepTicketFolders(ctx context.Context, tickets []core.SuperAgentTicket, now time.Time) {
	var due []core.SuperAgentTicket
	for _, ticket := range tickets {
		if s.removableFolder(ticket, now) {
			due = append(due, ticket)
		}
		if len(due) == maxWorktreeRemovals {
			break
		}
	}
	if len(due) == 0 {
		return
	}
	s.mu.Lock()
	if s.foldersSweeping {
		s.mu.Unlock()
		return
	}
	s.foldersSweeping = true
	s.mu.Unlock()
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		defer func() {
			s.mu.Lock()
			s.foldersSweeping = false
			s.mu.Unlock()
		}()
		for _, ticket := range due {
			if ctx.Err() != nil {
				return
			}
			s.removeFolder(ctx, ticket)
		}
	}()
}

// removeFolder removes one Ticket's folder where it is and records that.
func (s *Service) removeFolder(ctx context.Context, ticket core.SuperAgentTicket) {
	// A follow-up may have reopened the Ticket since the sweep listed it.
	fresh, err := s.store.GetSuperAgentTicket(ctx, ticket.ID)
	if err != nil || fresh == nil || !s.removableFolder(*fresh, s.now().UTC()) {
		return
	}
	ticket = *fresh
	request := TicketFolderRequest{OwnerID: ticket.SuperAgentID, TicketID: ticket.ID}
	callCtx, cancel := context.WithTimeout(ctx, ticketFolderRemoveWait)
	defer cancel()
	var removal workspace.TicketFolderRemoval
	if ticket.Folder.HostID == "" {
		removal, err = s.RemoveTicketFolder(callCtx, request)
	} else if machine, ok := s.workers.(ticketFolderMachine); ok {
		removal, err = machine.RemoveTicketFolder(callCtx, ticket.Folder.HostID, request)
	} else {
		return
	}
	if err != nil || !removal.Removed {
		if ctx.Err() == nil && !errors.Is(err, ErrMachineOutdated) {
			s.log.Warn("remove a finished ticket's folder", "ticket", ticket.ID, "dir", ticket.Folder.Path, "err", err)
		}
		return
	}
	s.log.Info("removed a finished ticket's folder", "ticket", ticket.ID, "dir", ticket.Folder.Path,
		"archive", removal.Archive, "commits", removal.Commits, "patches", removal.Patches)
	path := ticket.Folder.Path
	err = s.mutateTicket(ctx, ticket.ID, func(current *core.SuperAgentTicket) error {
		// A follow-up may have given the Ticket a new folder meanwhile.
		if current.Folder != nil && current.Folder.Path == path && current.Folder.RemovedAt.IsZero() {
			current.Folder.RemovedAt = s.now().UTC()
			current.Folder.Archive = removal.Archive
		}
		return nil
	})
	if err != nil && ctx.Err() == nil {
		s.log.Warn("record a removed ticket folder", "ticket", ticket.ID, "err", err)
	}
}

// --- the Fleet's side: another machine's ticket folders ---

func (f *Fleet) TicketFolder(ctx context.Context, hostID string, request TicketFolderRequest) (string, error) {
	var answer TicketFolderAnswer
	status, err := f.remoteJSON(ctx, hostID, http.MethodPost, ticketFolderPath, request, &answer)
	if status == http.StatusNotFound || status == http.StatusMethodNotAllowed || (err == nil && answer.Path == "") {
		return "", f.outdated(hostID)
	}
	return answer.Path, err
}

func (f *Fleet) RemoveTicketFolder(ctx context.Context, hostID string, request TicketFolderRequest) (workspace.TicketFolderRemoval, error) {
	var removal workspace.TicketFolderRemoval
	status, err := f.remoteJSON(ctx, hostID, http.MethodPost, ticketFolderRemovePath, request, &removal)
	if status == http.StatusNotFound || status == http.StatusMethodNotAllowed {
		return removal, f.outdated(hostID)
	}
	return removal, err
}

func (f *Fleet) outdated(hostID string) error {
	name, _ := f.MachineName(hostID)
	return fmt.Errorf("%s: %w", firstNonEmpty(name, hostID), ErrMachineOutdated)
}
