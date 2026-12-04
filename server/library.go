package server

import (
	"errors"
	"net/http"
	"os"
	"strings"

	"github.com/wangning19940904/AgentMux/library"
)

// registerLibraryRoutes serves this machine's shared library (library/): the
// AGENTS.md and memory every agent here shares, and what the installed agent
// frameworks hold that could go into it. The handlers only decode and encode;
// the library does the work.
func (s *Server) registerLibraryRoutes() {
	s.mux.HandleFunc("GET /api/v1/library", s.handleLibrary)
	s.mux.HandleFunc("PUT /api/v1/library/instructions", s.handleLibraryInstructions)
	s.mux.HandleFunc("GET /api/v1/library/memory", s.handleLibraryTopic)
	s.mux.HandleFunc("PUT /api/v1/library/memory", s.handleLibraryTopicPut)
	s.mux.HandleFunc("DELETE /api/v1/library/memory", s.handleLibraryTopicDelete)
	s.mux.HandleFunc("GET /api/v1/library/discovery", s.handleLibraryDiscovery)
	s.mux.HandleFunc("POST /api/v1/library/import", s.handleLibraryImport)
	s.mux.HandleFunc("GET /api/v1/library/sync", s.handleLibrarySync)
	s.mux.HandleFunc("POST /api/v1/library/sync", s.handleLibrarySyncNow)
}

type libraryView struct {
	// Dir is where the library's files are on this machine.
	Dir              string          `json:"dir"`
	InstructionsPath string          `json:"instructions_path"`
	Instructions     string          `json:"instructions"`
	Memory           []library.Topic `json:"memory"`
	// Frameworks are the frameworks a discovery can read.
	Frameworks []string `json:"frameworks"`
	// Following says the library is this machine's hub's and cannot be
	// changed here; see library_sync.go.
	Following bool `json:"following"`
}

func (s *Server) libraryOr503(w http.ResponseWriter) *library.Library {
	if s.library == nil {
		serviceUnavailable(w, "shared library")
	}
	return s.library
}

func (s *Server) handleLibrary(w http.ResponseWriter, _ *http.Request) {
	lib := s.libraryOr503(w)
	if lib == nil {
		return
	}
	instructions, err := lib.Instructions()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	topics, err := lib.Topics()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, libraryView{
		Dir: lib.Dir(), InstructionsPath: lib.InstructionsPath(), Instructions: instructions,
		Memory: topics, Frameworks: library.Frameworks(), Following: lib.Following(),
	})
}

func (s *Server) handleLibraryInstructions(w http.ResponseWriter, r *http.Request) {
	lib := s.libraryOr503(w)
	if lib == nil {
		return
	}
	req, ok := decodeJSON[struct {
		Instructions string `json:"instructions"`
	}](w, r)
	if !ok {
		return
	}
	if err := lib.SetInstructions(req.Instructions); err != nil {
		writeErr(w, libraryStatus(err), err.Error())
		return
	}
	writeOK(w)
}

func (s *Server) handleLibraryTopic(w http.ResponseWriter, r *http.Request) {
	lib := s.libraryOr503(w)
	if lib == nil {
		return
	}
	file, ok := requireQuery(w, r, "file")
	if !ok {
		return
	}
	topic, err := lib.Topic(file)
	if err != nil {
		writeErr(w, libraryStatus(err), err.Error())
		return
	}
	writeJSON(w, http.StatusOK, topic)
}

func (s *Server) handleLibraryTopicPut(w http.ResponseWriter, r *http.Request) {
	lib := s.libraryOr503(w)
	if lib == nil {
		return
	}
	topic, ok := decodeJSON[library.Topic](w, r)
	if !ok {
		return
	}
	if err := lib.PutTopic(topic); err != nil {
		writeErr(w, libraryStatus(err), err.Error())
		return
	}
	writeOK(w)
}

func (s *Server) handleLibraryTopicDelete(w http.ResponseWriter, r *http.Request) {
	lib := s.libraryOr503(w)
	if lib == nil {
		return
	}
	file, ok := requireQuery(w, r, "file")
	if !ok {
		return
	}
	if err := lib.DeleteTopic(file); err != nil {
		writeErr(w, libraryStatus(err), err.Error())
		return
	}
	writeOK(w)
}

func (s *Server) handleLibraryDiscovery(w http.ResponseWriter, r *http.Request) {
	lib := s.libraryOr503(w)
	if lib == nil {
		return
	}
	var frameworks []string
	if name := strings.TrimSpace(r.URL.Query().Get("framework")); name != "" {
		frameworks = []string{name}
	}
	scan, err := lib.Discover(r.Context(), frameworks...)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, scan)
}

func (s *Server) handleLibraryImport(w http.ResponseWriter, r *http.Request) {
	lib := s.libraryOr503(w)
	if lib == nil {
		return
	}
	req, ok := decodeJSON[struct {
		IDs     []string `json:"ids"`
		Replace bool     `json:"replace"`
	}](w, r)
	if !ok {
		return
	}
	if len(req.IDs) == 0 {
		writeErr(w, http.StatusBadRequest, "ids is required")
		return
	}
	results, err := lib.Import(r.Context(), req.IDs, req.Replace)
	if errors.Is(err, library.ErrFollowing) {
		writeErr(w, http.StatusConflict, err.Error())
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"results": results})
}

func libraryStatus(err error) int {
	if errors.Is(err, os.ErrNotExist) {
		return http.StatusNotFound
	}
	if errors.Is(err, library.ErrFollowing) {
		return http.StatusConflict
	}
	return http.StatusBadRequest
}
