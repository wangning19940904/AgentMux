package server

import (
	"net/http"
	"path/filepath"
	"strings"

	"github.com/wangning19940904/AgentMux/core"
	"github.com/wangning19940904/AgentMux/workspace"
)

// Approvals of the commands a repository's agentmux.json runs in its
// worktrees, and what those commands did. Beta, administrator only: an
// approval lets a repository's file run a command as this daemon's OS user,
// so only the administrator API and the CLI record one.
func (s *Server) registerWorktreeCommandRoutes() {
	s.mux.HandleFunc("GET /api/v1/worktree-commands", s.handleWorktreeCommands)
	s.mux.HandleFunc("POST /api/v1/worktree-commands/approve", s.handleWorktreeCommandApprove)
	s.mux.HandleFunc("DELETE /api/v1/worktree-commands", s.handleWorktreeCommandRevoke)
	s.mux.HandleFunc("GET /api/v1/worktree-commands/runs", s.handleWorktreeCommandRuns)
}

// worktreeProjectFile is a checkout's agentmux.json and the approval of each
// of its commands.
type worktreeProjectFile struct {
	Checkout   string                           `json:"checkout"`
	Repository string                           `json:"repository"`
	Found      bool                             `json:"found"`
	Error      string                           `json:"error,omitempty"`
	Commands   []workspace.ProjectCommandStatus `json:"commands"`
}

type worktreeCommandsResponse struct {
	Approvals   []core.WorktreeCommandApproval `json:"approvals"`
	ProjectFile *worktreeProjectFile           `json:"project_file,omitempty"`
}

func (s *Server) worktreeCommandsReady(w http.ResponseWriter, r *http.Request) bool {
	if !s.requireAdmin(w, r) {
		return false
	}
	if s.st == nil {
		writeErr(w, http.StatusServiceUnavailable, "the store is unavailable")
		return false
	}
	return true
}

// handleWorktreeCommands lists approvals. With ?repository=<path inside a
// checkout> it lists that repository's approvals and its project file's
// commands, each with whether it is approved as written now.
func (s *Server) handleWorktreeCommands(w http.ResponseWriter, r *http.Request) {
	if !s.worktreeCommandsReady(w, r) {
		return
	}
	response := worktreeCommandsResponse{}
	repository := ""
	if path := strings.TrimSpace(r.URL.Query().Get("repository")); path != "" {
		key, checkout, err := workspace.RepositoryOf(r.Context(), path)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		repository = key
		file := &worktreeProjectFile{Checkout: checkout, Repository: key, Commands: []workspace.ProjectCommandStatus{}}
		commands, found, err := workspace.ProjectCommandsOf(r.Context(), s.st, key, checkout)
		file.Found = found
		if err != nil {
			file.Error = err.Error()
		} else if commands != nil {
			file.Commands = commands
		}
		response.ProjectFile = file
	}
	approvals, err := s.st.ListWorktreeCommandApprovals(r.Context(), repository)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	response.Approvals = approvals
	writeJSON(w, http.StatusOK, response)
}

// handleWorktreeCommandApprove approves exact command texts for the
// repository of a path. A command that could never run (SplitCommand refuses
// it) is not approved.
func (s *Server) handleWorktreeCommandApprove(w http.ResponseWriter, r *http.Request) {
	if !s.worktreeCommandsReady(w, r) {
		return
	}
	body, ok := decodeJSON[struct {
		Repository string   `json:"repository"`
		Commands   []string `json:"commands"`
	}](w, r)
	if !ok {
		return
	}
	if len(body.Commands) == 0 {
		writeErr(w, http.StatusBadRequest, "name the commands to approve, exactly as agentmux.json writes them")
		return
	}
	repository, _, err := workspace.RepositoryOf(r.Context(), body.Repository)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	for _, command := range body.Commands {
		if strings.TrimSpace(command) != command {
			writeErr(w, http.StatusBadRequest, "a command is approved as agentmux.json writes it, without surrounding spaces")
			return
		}
		if _, err := workspace.SplitCommand(command); err != nil {
			writeErr(w, http.StatusBadRequest, "command "+command+": "+err.Error())
			return
		}
	}
	by := "bridge token"
	if principal := requestPrincipal(r); principal.Account != nil {
		by = firstNonEmptyString(principal.Account.Login, principal.Account.DisplayName)
	}
	approved := make([]core.WorktreeCommandApproval, 0, len(body.Commands))
	for _, command := range body.Commands {
		approval, err := s.st.ApproveWorktreeCommand(r.Context(), repository, command, by)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		approved = append(approved, approval)
	}
	writeJSON(w, http.StatusOK, map[string]any{"approvals": approved})
}

// handleWorktreeCommandRevoke forgets one approval:
// ?repository=<path>&sha256=<digest>.
func (s *Server) handleWorktreeCommandRevoke(w http.ResponseWriter, r *http.Request) {
	if !s.worktreeCommandsReady(w, r) {
		return
	}
	query := r.URL.Query()
	repository, _, err := workspace.RepositoryOf(r.Context(), query.Get("repository"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	digest := strings.TrimSpace(query.Get("sha256"))
	if digest == "" {
		writeErr(w, http.StatusBadRequest, "sha256 is required")
		return
	}
	revoked, err := s.st.RevokeWorktreeCommand(r.Context(), repository, digest)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !revoked {
		writeErr(w, http.StatusNotFound, "no such approval")
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// handleWorktreeCommandRuns returns what the project file's commands did in
// one worktree: its setup record, and the note with the teardown record when
// the worktree was removed.
func (s *Server) handleWorktreeCommandRuns(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	worktree := strings.TrimSpace(r.URL.Query().Get("worktree"))
	if !filepath.IsAbs(worktree) {
		writeErr(w, http.StatusBadRequest, "worktree must be an absolute path")
		return
	}
	response := map[string]any{"worktree": worktree}
	if record, ok := workspace.ReadSetupRecord(worktree); ok {
		response["setup"] = record
	}
	if note, ok := workspace.ReadRemovedWorktree(worktree); ok {
		response["removed"] = note
	}
	writeJSON(w, http.StatusOK, response)
}
