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
	// relay is the directory's relay, nil unless network.relay is on;
	// relayClient is the hub's side, which receives through a directory's
	// relay when it is told to (design §5.5).
	relay       *network.Relay
	relayClient *network.RelayClient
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
			if s.cfg.Network.Relay {
				s.netDirectories.relay = network.NewRelay(s.netDirectories.directory)
				s.netDirectories.relay.Register(s.NetworkMux())
			}
		}
		s.netDirectories.relayClient = network.NewRelayClient(network.RelayClientOptions{
			Store: s.st, Self: s.directorySelf, Handler: func() http.Handler { return s.NetworkMux() },
			Log: s.log, OnEndpoint: s.networkCardsChanged,
		})
	}
	// The hub's side.
	s.mux.HandleFunc("GET /api/v1/network/directories", s.handleNetworkDirectoriesList)
	s.mux.HandleFunc("POST /api/v1/network/directories", s.handleNetworkDirectoryJoin)
	s.mux.HandleFunc("DELETE /api/v1/network/directories/{id}", s.handleNetworkDirectoryLeave)
	s.mux.HandleFunc("POST /api/v1/network/directories/{id}/sync", s.handleNetworkDirectorySync)
	s.mux.HandleFunc("PUT /api/v1/network/directories/{id}/relay", s.handleNetworkDirectoryRelay)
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
	if s.netDirectories.relayClient != nil {
		go s.netDirectories.relayClient.Run(ctx)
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

// joinedDirectoryView is a joined directory as the Console shows it. Relay
// is set on the directory whose relay this hub receives through.
type joinedDirectoryView struct {
	store.JoinedDirectory
	Fingerprint string               `json:"fingerprint"`
	Relay       *network.RelayStatus `json:"relay,omitempty"`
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

// withRelay marks the directory whose relay this hub uses.
func (s *Server) withRelay(ctx context.Context, views []joinedDirectoryView) []joinedDirectoryView {
	client := s.netDirectories.relayClient
	if client == nil {
		return views
	}
	using, err := client.Using(ctx)
	if err != nil || using == "" {
		return views
	}
	status := client.Status()
	if status.DirectoryID != using {
		status = network.RelayStatus{DirectoryID: using}
	}
	if identity, _, err := s.NetworkIdentity(ctx); err == nil {
		status.Endpoint = client.Endpoint(ctx, identity.HubID)
	}
	for i := range views {
		if views[i].ID == using {
			views[i].Relay = &status
		}
	}
	return views
}

// handleNetworkDirectoryRelay turns receiving through a joined directory's
// relay on or off. A hub uses one relay at a time, so turning one on turns
// any other off.
func (s *Server) handleNetworkDirectoryRelay(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) || !s.requireDirectoryClient(w) {
		return
	}
	var body struct {
		Enabled bool `json:"enabled"`
	}
	if !decodeJSONInto(w, r, &body) {
		return
	}
	client := s.netDirectories.relayClient
	id := r.PathValue("id")
	using, err := client.Using(r.Context())
	if err != nil {
		writeDirectoryError(w, err)
		return
	}
	switch {
	case body.Enabled:
		err = client.Use(r.Context(), id)
	case using == id:
		err = client.Use(r.Context(), "")
	}
	if err != nil {
		writeNetworkError(w, err)
		return
	}
	directory, err := s.st.GetJoinedDirectory(r.Context(), id)
	if err != nil || directory == nil {
		writeDirectoryError(w, network.ErrDirectoryNotJoined)
		return
	}
	writeJSON(w, http.StatusOK, s.withRelay(r.Context(), directoryViews([]store.JoinedDirectory{*directory}))[0])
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
		"directories": s.withRelay(r.Context(), directoryViews(directories)),
		"serving":     s.netDirectories.directory != nil,
		"relaying":    s.netDirectories.relay != nil,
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
	id := r.PathValue("id")
	if err := s.netDirectories.client.Leave(r.Context(), id); err != nil {
		writeDirectoryError(w, err)
		return
	}
	if client := s.netDirectories.relayClient; client != nil {
		if using, err := client.Using(r.Context()); err == nil && using == id {
			if err := client.Use(r.Context(), ""); err != nil {
				s.log.Warn("stop using the relay of a directory this hub left", "directory", id, "err", err)
			}
		}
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
	response := map[string]any{"hubs": hubs}
	if s.netDirectories.relay != nil {
		response["relayed"] = s.netDirectories.relay.Connected()
	}
	writeJSON(w, http.StatusOK, response)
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
	if banned && s.netDirectories.relay != nil {
		s.netDirectories.relay.Disconnect(r.PathValue("hub_id"))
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
