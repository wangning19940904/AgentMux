package library

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"sync"
	"time"
)

// SyncInterval is how often a machine asks its hub for the library. A change
// on the hub reaches every linked machine within this time; Sync asks at once.
const SyncInterval = 5 * time.Minute

// syncStartDelay lets a starting machine bring its link up first.
const syncStartDelay = 20 * time.Second

// ErrNoHub is a HubSource's answer on a machine that follows no hub: the hub
// itself, or a machine linked to none.
var ErrNoHub = errors.New("this machine follows no hub")

// HubSource reaches the hub's library from a linked machine.
type HubSource interface {
	// Bundle returns the hub's library, or ErrNoHub.
	Bundle(ctx context.Context) (Bundle, error)
	// Skill returns one of the hub's shared skills, as SkillFiles gives it.
	Skill(ctx context.Context, name string) (map[string]string, error)
}

// SyncStatus is how this machine's library stands against its hub's.
type SyncStatus struct {
	SyncState
	// CheckedAt is when the hub was last asked, and Error why that failed:
	// the library then stays as it was last mirrored.
	CheckedAt time.Time `json:"checked_at,omitzero"`
	Error     string    `json:"error,omitempty"`
}

// Syncer keeps a machine's library the same as its hub's.
type Syncer struct {
	library *Library
	source  HubSource
	log     *slog.Logger
	// running lets one sync run at a time.
	running sync.Mutex
	mu      sync.Mutex
	checked time.Time
	err     string
}

// NewSyncer builds the syncer of library from source.
func NewSyncer(library *Library, source HubSource, log *slog.Logger) *Syncer {
	if log == nil {
		log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	return &Syncer{library: library, source: source, log: log}
}

// Run syncs until ctx ends.
func (s *Syncer) Run(ctx context.Context) {
	timer := time.NewTimer(syncStartDelay)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			s.Sync(ctx)
			timer.Reset(SyncInterval)
		}
	}
}

// Sync asks the hub now and mirrors what it holds. On a machine that
// follows no hub, the library becomes its own again.
func (s *Syncer) Sync(ctx context.Context) SyncStatus {
	s.running.Lock()
	defer s.running.Unlock()
	before := s.library.SyncState()
	bundle, err := s.source.Bundle(ctx)
	switch {
	case errors.Is(err, ErrNoHub):
		if before.Following {
			s.log.Info("the shared library no longer follows a hub; it is this machine's own again")
		}
		err = s.library.Unfollow()
	case err == nil:
		var after SyncState
		after, err = s.library.Mirror(ctx, bundle, s.source.Skill)
		if err == nil && (after.Digest != before.Digest || !before.Following) {
			s.log.Info("mirrored the hub's shared library", "topics", len(bundle.Topics), "skills", len(after.Skills), "mcp_servers", len(after.MCPServers), "conflicts", len(after.Conflicts))
		}
	}
	s.mu.Lock()
	s.checked, s.err = time.Now().UTC(), ""
	if err != nil {
		s.err = err.Error()
		s.log.Warn("sync the shared library from the hub", "err", err)
	}
	s.mu.Unlock()
	return s.Status()
}

// Status reports how the library stands, without asking the hub.
func (s *Syncer) Status() SyncStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	return SyncStatus{SyncState: s.library.SyncState(), CheckedAt: s.checked, Error: s.err}
}
