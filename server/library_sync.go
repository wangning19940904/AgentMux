package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/wangning19940904/AgentMux/library"
	linkpkg "github.com/wangning19940904/AgentMux/link"
)

// The shared library of a fleet is its hub's (library/bundle.go). The hub
// answers a linked machine that asks for it, and every other machine mirrors
// the answer (library/mirror.go). This file is the transport on both sides.

const (
	libraryUplinkPath       = "/uplink/v1/library"
	libraryUplinkSkillsPath = "/uplink/v1/library/skills/"
	libraryFetchWait        = 60 * time.Second
	maxLibraryBundleBytes   = 96 << 20
)

// registerLibraryUplink serves the hub's library up the node link.
func (s *Server) registerLibraryUplink(mux *http.ServeMux) {
	mux.HandleFunc("GET /uplink/v1/library", s.handleUplinkLibrary)
	mux.HandleFunc("GET /uplink/v1/library/skills/{name}", s.handleUplinkLibrarySkill)
}

// librarySource checks that a request for the hub's library came up the
// link of an administrator's machine. The library is what the hub's
// administrators keep for their own agents, so a member's machine, which
// other routes let see only its owner's things, is refused.
func (s *Server) librarySource(w http.ResponseWriter, r *http.Request) bool {
	source, ok := s.relaySource(w, r)
	if !ok {
		return false
	}
	if s.library == nil {
		serviceUnavailable(w, "shared library")
		return false
	}
	// A machine paired without an account was paired by the hub's own
	// administrator, on the hub or with its token.
	if source.OwnerAccountID == "" {
		return true
	}
	account, err := s.st.GetAccount(r.Context(), source.OwnerAccountID)
	if err != nil || !account.IsAdmin() {
		writeErr(w, http.StatusForbidden, "the hub shares its library only with its administrators' machines")
		return false
	}
	return true
}

func (s *Server) handleUplinkLibrary(w http.ResponseWriter, r *http.Request) {
	if !s.librarySource(w, r) {
		return
	}
	bundle, err := s.library.Export(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, bundle)
}

func (s *Server) handleUplinkLibrarySkill(w http.ResponseWriter, r *http.Request) {
	if !s.librarySource(w, r) {
		return
	}
	files, err := s.library.SkillFiles(r.Context(), r.PathValue("name"))
	if err != nil {
		writeErr(w, libraryStatus(err), err.Error())
		return
	}
	writeJSON(w, http.StatusOK, files)
}

// hubLibrary reaches the hub's library from this machine, for the syncer.
type hubLibrary struct{ s *Server }

// uplink is this machine's way to its hub. It is library.ErrNoHub on the hub
// itself and on a machine joined to none; a machine that is joined and whose
// link is not up gets another error, so its library stays the hub's.
func (h hubLibrary) uplink(ctx context.Context) (http.RoundTripper, error) {
	if h.s.isPrimaryHub(ctx) {
		return nil, library.ErrNoHub
	}
	if uplink := h.s.HubRelay().Uplink(); uplink != nil {
		return uplink, nil
	}
	if h.s.joinedHub() {
		return nil, errors.New("the link to the hub is not up")
	}
	return nil, library.ErrNoHub
}

// joinedHub reports whether this machine is a member of a hub, connected or not.
func (s *Server) joinedHub() bool {
	if s.node == nil {
		return false
	}
	path, err := s.node.statePath()
	if err != nil {
		return false
	}
	state, ok, err := linkpkg.LoadState(path)
	return err == nil && ok && state.DeviceID != ""
}

func (h hubLibrary) get(ctx context.Context, path string, into any) error {
	uplink, err := h.uplink(ctx)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, libraryFetchWait)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://hub"+path, nil)
	if err != nil {
		return err
	}
	response, err := uplink.RoundTrip(request)
	if err != nil {
		return fmt.Errorf("the hub did not answer: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusNotFound && path == libraryUplinkPath {
		return errors.New("the hub runs a version of AgentMux that does not share its library yet")
	}
	if response.StatusCode != http.StatusOK {
		var failure struct {
			Error string `json:"error"`
		}
		body, _ := io.ReadAll(io.LimitReader(response.Body, 2048))
		if json.Unmarshal(body, &failure) == nil && failure.Error != "" {
			return errors.New(failure.Error)
		}
		return fmt.Errorf("the hub answered HTTP %d: %s", response.StatusCode, strings.TrimSpace(string(body)))
	}
	return json.NewDecoder(io.LimitReader(response.Body, maxLibraryBundleBytes)).Decode(into)
}

func (h hubLibrary) Bundle(ctx context.Context) (library.Bundle, error) {
	var bundle library.Bundle
	err := h.get(ctx, libraryUplinkPath, &bundle)
	return bundle, err
}

func (h hubLibrary) Skill(ctx context.Context, name string) (map[string]string, error) {
	files := map[string]string{}
	err := h.get(ctx, libraryUplinkSkillsPath+url.PathEscape(name), &files)
	return files, err
}

// LibrarySyncer keeps this machine's library the same as its hub's; nil
// without a library. The daemon runs it.
func (s *Server) LibrarySyncer() *library.Syncer { return s.librarySync }

// librarySyncView answers GET and POST /api/v1/library/sync.
type librarySyncView struct {
	// Role is "hub" on the machine whose library the fleet mirrors, "node"
	// on a machine that mirrors it, and "standalone" on one joined to none.
	Role string `json:"role"`
	library.SyncStatus
	// Shares is, on the hub, what linked machines get; WithoutShare what it
	// holds and does not share, and why.
	WithoutShare []string `json:"without_share,omitempty"`
	Interval     string   `json:"interval"`
}

func (s *Server) librarySyncStatus(ctx context.Context, status library.SyncStatus) librarySyncView {
	view := librarySyncView{Role: "standalone", SyncStatus: status, Interval: library.SyncInterval.String()}
	switch _, err := (hubLibrary{s}).uplink(ctx); {
	case err == nil || !errors.Is(err, library.ErrNoHub):
		view.Role = "node"
	case s.isPrimaryHub(ctx) || s.hasLinkedMachines(ctx):
		view.Role = "hub"
		if bundle, err := s.library.Export(ctx); err == nil {
			view.WithoutShare = bundle.Skipped
		}
	}
	return view
}

// hasLinkedMachines reports whether other machines are paired with this one,
// which makes it their hub whether or not it has a standby.
func (s *Server) hasLinkedMachines(ctx context.Context) bool {
	if s.st == nil {
		return false
	}
	devices, err := s.st.ListDevices(ctx)
	if err != nil {
		return false
	}
	self := s.ownDeviceIDs()
	for _, device := range devices {
		if !self[device.ID] {
			return true
		}
	}
	return false
}

func (s *Server) handleLibrarySync(w http.ResponseWriter, r *http.Request) {
	if s.libraryOr503(w) == nil {
		return
	}
	writeJSON(w, http.StatusOK, s.librarySyncStatus(r.Context(), s.librarySync.Status()))
}

func (s *Server) handleLibrarySyncNow(w http.ResponseWriter, r *http.Request) {
	if s.libraryOr503(w) == nil {
		return
	}
	writeJSON(w, http.StatusOK, s.librarySyncStatus(r.Context(), s.librarySync.Sync(r.Context())))
}
