package server

import (
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/wangning19940904/AgentMux/core"
	"github.com/wangning19940904/AgentMux/network"
	"github.com/wangning19940904/AgentMux/store"
)

// Directories of the Agent Network (docs/architecture/agent-network.md §7).
// A server plays one or both parts:
//
//   - with network.directory on, it is a directory: its network listener
//     takes joins, cards and reports from hubs and answers search, and its
//     administrators manage invites, hubs, reports and cards here;
//   - every hub can join directories, publish its directory-visible cards to
//     them, search them and import cards it finds.

const (
	// directorySyncFirst and directorySyncEvery pace the publishing loop.
	directorySyncFirst = 30 * time.Second
	directorySyncEvery = 5 * time.Minute
)

// networkDirectories is the server's directory state: the directory role,
// nil unless this server is a directory, and the hub's client.
type networkDirectories struct {
	directory *network.Directory
	client    *network.DirectoryClient
}

// directorySelf is the server's identity and descriptor, for signing.
func (s *Server) directorySelf(ctx context.Context) (*network.Identity, core.HubDescriptor, error) {
	identity, _, err := s.NetworkIdentity(ctx)
	if err != nil {
		return nil, core.HubDescriptor{}, err
	}
	descriptor, err := s.NetworkDescriptor(ctx)
	return identity, descriptor, err
}

func (s *Server) registerNetworkDirectoryRoutes() {
	if s.st != nil {
		s.netDirectories.client = network.NewDirectoryClient(network.DirectoryClientOptions{
			Store: s.st, Self: s.directorySelf, Cards: s.NetworkCards, Log: s.log,
		})
		if s.cfg != nil && s.cfg.Network.Directory {
			s.netDirectories.directory = network.NewDirectory(network.DirectoryOptions{
				Store: s.st, Self: s.directorySelf, Log: s.log,
			})
			s.netDirectories.directory.Register(s.NetworkMux())
		}
	}
	// The hub's side.
	s.mux.HandleFunc("GET /api/v1/network/directories", s.handleNetworkDirectoriesList)
	s.mux.HandleFunc("POST /api/v1/network/directories", s.handleNetworkDirectoryJoin)
	s.mux.HandleFunc("DELETE /api/v1/network/directories/{id}", s.handleNetworkDirectoryLeave)
	s.mux.HandleFunc("POST /api/v1/network/directories/{id}/sync", s.handleNetworkDirectorySync)
	s.mux.HandleFunc("GET /api/v1/network/directory/search", s.handleNetworkDirectorySearch)
	s.mux.HandleFunc("POST /api/v1/network/directory/import", s.handleNetworkDirectoryImport)
	// The directory operator's.
	s.mux.HandleFunc("GET /api/v1/network/directory/invites", s.handleDirectoryInvitesList)
	s.mux.HandleFunc("POST /api/v1/network/directory/invites", s.handleDirectoryInviteCreate)
	s.mux.HandleFunc("DELETE /api/v1/network/directory/invites/{id}", s.handleDirectoryInviteDelete)
	s.mux.HandleFunc("GET /api/v1/network/directory/hubs", s.handleDirectoryHubsList)
	s.mux.HandleFunc("POST /api/v1/network/directory/hubs/{hub_id}/ban", s.handleDirectoryHubBan)
	s.mux.HandleFunc("DELETE /api/v1/network/directory/hubs/{hub_id}/ban", s.handleDirectoryHubUnban)
	s.mux.HandleFunc("GET /api/v1/network/directory/reports", s.handleDirectoryReportsList)
	s.mux.HandleFunc("DELETE /api/v1/network/directory/cards/{hub_id}/{handle}", s.handleDirectoryCardRemove)
	s.mux.HandleFunc("GET /api/v1/network/directory/settings", s.handleDirectorySettingsGet)
	s.mux.HandleFunc("PUT /api/v1/network/directory/settings", s.handleDirectorySettingsPut)
}

// startNetworkDirectorySync publishes the hub's cards to its directories
// now and then until ctx ends.
func (s *Server) startNetworkDirectorySync(ctx context.Context) {
	if s.netDirectories.client != nil {
		go s.netDirectories.client.Run(ctx, directorySyncFirst, directorySyncEvery)
	}
}

// networkCardsChanged has the hub's own cards published to its directories
// soon after one was created, edited or removed.
func (s *Server) networkCardsChanged() {
	if s.netDirectories.client != nil {
		s.netDirectories.client.CardsChanged()
	}
}

func (s *Server) requireDirectoryClient(w http.ResponseWriter) bool {
	if s.netDirectories.client == nil {
		serviceUnavailable(w, "network directories")
		return false
	}
	return true
}

// requireDirectoryOperator lets through an administrator of a server that
// is a directory.
func (s *Server) requireDirectoryOperator(w http.ResponseWriter, r *http.Request) bool {
	if !s.requireAdmin(w, r) {
		return false
	}
	if s.netDirectories.directory == nil {
		writeErr(w, http.StatusNotFound, "this server is not a network directory (network.directory is off)")
		return false
	}
	return true
}

// writeDirectoryError maps what went wrong to a status: a refusal from the
// directory is the person's to read, an unreachable one is a bad gateway.
func writeDirectoryError(w http.ResponseWriter, err error) {
	if refusal, ok := network.IsDirectoryRefusal(err); ok {
		writeErr(w, http.StatusUnprocessableEntity, refusal.Error())
		return
	}
	switch {
	case errors.Is(err, network.ErrDirectoryNotJoined):
		writeErr(w, http.StatusNotFound, err.Error())
	case errors.Is(err, network.ErrNoCardBook):
		serviceUnavailable(w, "network cards")
	case errors.Is(err, errNetworkNeedsStore):
		serviceUnavailable(w, "the Agent Network")
	default:
		writeErr(w, http.StatusBadGateway, err.Error())
	}
}

// joinedDirectoryView is a joined directory as the Console shows it.
type joinedDirectoryView struct {
	store.JoinedDirectory
	Fingerprint string `json:"fingerprint"`
}

func directoryViews(directories []store.JoinedDirectory) []joinedDirectoryView {
	views := make([]joinedDirectoryView, 0, len(directories))
	for _, directory := range directories {
		fingerprint := ""
		if key, err := base64.StdEncoding.DecodeString(directory.SignKey); err == nil {
			fingerprint = network.Fingerprint(key)
		}
		views = append(views, joinedDirectoryView{JoinedDirectory: directory, Fingerprint: fingerprint})
	}
	return views
}

func (s *Server) handleNetworkDirectoriesList(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !s.requireDirectoryClient(w) {
		return
	}
	directories, err := s.netDirectories.client.List(r.Context())
	if err != nil {
		writeDirectoryError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"directories": directoryViews(directories),
		"serving":     s.netDirectories.directory != nil,
	})
}

func (s *Server) handleNetworkDirectoryJoin(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) || !s.requireDirectoryClient(w) {
		return
	}
	var body struct {
		URL    string `json:"url"`
		Invite string `json:"invite"`
	}
	if !decodeJSONInto(w, r, &body) {
		return
	}
	if _, err := network.DirectoryURL(body.URL); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	joined, err := s.netDirectories.client.Join(r.Context(), body.URL, body.Invite)
	if err != nil {
		writeDirectoryError(w, err)
		return
	}
	// Publishing right away is a courtesy; the loop catches up if it fails.
	result, syncErr := s.netDirectories.client.SyncDirectory(r.Context(), joined.ID)
	response := map[string]any{"directory": directoryViews([]store.JoinedDirectory{*joined})[0], "sync": result}
	if syncErr != nil {
		response["sync_error"] = syncErr.Error()
	}
	writeJSON(w, http.StatusCreated, response)
}

func (s *Server) handleNetworkDirectoryLeave(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) || !s.requireDirectoryClient(w) {
		return
	}
	if err := s.netDirectories.client.Leave(r.Context(), r.PathValue("id")); err != nil {
		writeDirectoryError(w, err)
		return
	}
	writeOK(w)
}

func (s *Server) handleNetworkDirectorySync(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) || !s.requireDirectoryClient(w) {
		return
	}
	result, err := s.netDirectories.client.SyncDirectory(r.Context(), r.PathValue("id"))
	if err != nil {
		writeDirectoryError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (s *Server) handleNetworkDirectorySearch(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !s.requireDirectoryClient(w) {
		return
	}
	values := r.URL.Query()
	limit, _ := strconv.Atoi(values.Get("limit"))
	results, err := s.netDirectories.client.Search(r.Context(), network.DirectoryQuery{
		Q: values.Get("q"), Skill: values.Get("skill"), Hub: values.Get("hub"), Limit: limit, After: values.Get("after"),
	}, strings.TrimSpace(values.Get("directory")))
	if err != nil {
		writeDirectoryError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, results)
}

func (s *Server) handleNetworkDirectoryImport(w http.ResponseWriter, r *http.Request) {
	if !s.requireDirectoryClient(w) {
		return
	}
	var body struct {
		Directory string `json:"directory"`
		HubID     string `json:"hub_id"`
		Handle    string `json:"handle"`
	}
	if !decodeJSONInto(w, r, &body) {
		return
	}
	// A member's import is theirs; an administrator's belongs to no account.
	importedBy := ""
	if principal := requestPrincipal(r); principal.IsMember() {
		importedBy = principal.Account.ID
	}
	card, err := s.netDirectories.client.Import(r.Context(), strings.TrimSpace(body.Directory),
		strings.TrimSpace(body.HubID), strings.TrimSpace(body.Handle), importedBy)
	if err != nil {
		writeDirectoryError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, card)
}

// --- The directory operator's routes ---

func (s *Server) handleDirectoryInvitesList(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !s.requireDirectoryOperator(w, r) {
		return
	}
	invites, err := s.netDirectories.directory.ListInvites(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"invites": invites})
}

func (s *Server) handleDirectoryInviteCreate(w http.ResponseWriter, r *http.Request) {
	if !s.requireDirectoryOperator(w, r) {
		return
	}
	var body struct {
		Note           string `json:"note"`
		ExpiresInHours int    `json:"expires_in_hours"`
	}
	if !decodeJSONInto(w, r, &body) {
		return
	}
	if body.ExpiresInHours < 0 {
		writeErr(w, http.StatusBadRequest, "expires_in_hours cannot be negative")
		return
	}
	invite, code, err := s.netDirectories.directory.CreateInvite(r.Context(), body.Note,
		time.Duration(body.ExpiresInHours)*time.Hour)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	// The code is shown this once; the directory keeps only its hash.
	writeJSON(w, http.StatusCreated, map[string]any{"invite": invite, "code": code})
}

func (s *Server) handleDirectoryInviteDelete(w http.ResponseWriter, r *http.Request) {
	if !s.requireDirectoryOperator(w, r) {
		return
	}
	found, err := s.netDirectories.directory.DeleteInvite(r.Context(), r.PathValue("id"))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !found {
		writeErr(w, http.StatusNotFound, "no such invite")
		return
	}
	writeOK(w)
}

func (s *Server) handleDirectoryHubsList(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !s.requireDirectoryOperator(w, r) {
		return
	}
	hubs, err := s.netDirectories.directory.ListHubs(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"hubs": hubs})
}

func (s *Server) handleDirectoryHubBan(w http.ResponseWriter, r *http.Request) {
	if !s.requireDirectoryOperator(w, r) {
		return
	}
	var body struct {
		Reason string `json:"reason"`
	}
	if r.ContentLength != 0 && !decodeJSONInto(w, r, &body) {
		return
	}
	s.setDirectoryBan(w, r, true, body.Reason)
}

func (s *Server) handleDirectoryHubUnban(w http.ResponseWriter, r *http.Request) {
	if !s.requireDirectoryOperator(w, r) {
		return
	}
	s.setDirectoryBan(w, r, false, "")
}

func (s *Server) setDirectoryBan(w http.ResponseWriter, r *http.Request, banned bool, reason string) {
	found, err := s.netDirectories.directory.SetBan(r.Context(), r.PathValue("hub_id"), banned, reason)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !found {
		writeErr(w, http.StatusNotFound, "no such hub joined this directory")
		return
	}
	writeOK(w)
}

func (s *Server) handleDirectoryReportsList(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !s.requireDirectoryOperator(w, r) {
		return
	}
	reports, err := s.netDirectories.directory.ListReports(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"reports": reports})
}

func (s *Server) handleDirectoryCardRemove(w http.ResponseWriter, r *http.Request) {
	if !s.requireDirectoryOperator(w, r) {
		return
	}
	found, err := s.netDirectories.directory.RemoveCard(r.Context(), r.PathValue("hub_id"), r.PathValue("handle"))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !found {
		writeErr(w, http.StatusNotFound, "the directory does not list that card")
		return
	}
	writeOK(w)
}

type directorySettings struct {
	// OpenSearch lets anyone search, not only hubs that joined.
	OpenSearch bool `json:"open_search"`
}

func (s *Server) handleDirectorySettingsGet(w http.ResponseWriter, r *http.Request) {
	if !s.requireDirectoryOperator(w, r) {
		return
	}
	open, err := s.netDirectories.directory.OpenSearch(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, directorySettings{OpenSearch: open})
}

func (s *Server) handleDirectorySettingsPut(w http.ResponseWriter, r *http.Request) {
	if !s.requireDirectoryOperator(w, r) {
		return
	}
	settings, ok := decodeJSON[directorySettings](w, r)
	if !ok {
		return
	}
	if err := s.netDirectories.directory.SetOpenSearch(r.Context(), settings.OpenSearch); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, settings)
}
