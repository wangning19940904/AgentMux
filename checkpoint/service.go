// Package checkpoint snapshots a conversation's working tree after every
// turn as a hidden git ref, refs/agentmux/checkpoints/<conversation>/<n>,
// so each turn's change can be read and the files put back. A snapshot is
// built through a private index and stored as a commit object only: the
// branch, index, stash and `git status` of the checkout stay as they were.
// The refs are the store; see docs/architecture/turn-checkpoints.md.
package checkpoint

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/wangning19940904/AgentMux/core"
)

var (
	ErrNotFound      = errors.New("checkpoint not found")
	ErrNotRepository = errors.New("the conversation's directory is not a git checkout")
	ErrWorkDirGone   = errors.New("the conversation's directory no longer exists")
	// Restore refusals.
	ErrFilesOnly      = errors.New("a restore puts back files only and cannot rewind the agent's conversation history; confirm with files_only")
	ErrNotWorktree    = errors.New("restore is only for conversations in worktree mode (workspace_mode=worktree)")
	ErrTurnRunning    = errors.New("a turn of this conversation is running; restore after it finishes")
	ErrSharedWorktree = errors.New("another open conversation works in the same directory")
	ErrOtherWorktree  = errors.New("the checkpoint was taken in another checkout")
	ErrUnsavedFiles   = errors.New("the restore would overwrite files that are ignored or too large to save first; move them away and retry")
	ErrRemoteWorker   = errors.New("the Ticket's worker runs on another machine, whose files this machine cannot read")
)

// Conversations finds conversations; store.Store implements it.
type Conversations interface {
	ListConversations(ctx context.Context, scope string, includeEnded bool) ([]core.Conversation, error)
}

// Settings keeps the id that marks this AgentMux's checkpoints.
type Settings interface {
	GetSetting(ctx context.Context, key string) (string, bool, error)
	SetSetting(ctx context.Context, key, value string) error
}

// Tickets finds a Super Agent Ticket, to reach its worker's conversation.
type Tickets interface {
	GetSuperAgentTicket(ctx context.Context, id string) (*core.SuperAgentTicket, error)
}

// Options configure a Service. Zero limits take the defaults.
type Options struct {
	Conversations Conversations
	Settings      Settings
	Tickets       Tickets
	// Busy reports whether a turn of the conversation is running.
	Busy func(conversationID string) bool
	Log  *slog.Logger
	// RegistryPath is a file listing the repositories that hold
	// checkpoints, so the sweep finds them after their worktree is gone.
	// Empty keeps the list in memory only.
	RegistryPath string

	MaxPerConversation int
	MaxFileBytes       int64
	MaxUntrackedFiles  int
	MaxPatchFileBytes  int64
	MaxPatchBytes      int
	// EndedGrace is how long the checkpoints of an ended conversation stay.
	EndedGrace time.Duration
	Now        func() time.Time
}

const (
	defaultMaxPerConversation = 50
	defaultEndedGrace         = 7 * 24 * time.Hour
	captureTimeout            = 2 * time.Minute
	sweepInterval             = 6 * time.Hour
	storeIDSetting            = "checkpoints.store_id"
	maxConcurrentCaptures     = 2
)

// Service takes, reads, restores and prunes checkpoints.
type Service struct {
	conversations      Conversations
	settings           Settings
	tickets            Tickets
	busy               func(string) bool
	log                *slog.Logger
	now                func() time.Time
	maxPerConversation int
	maxFileBytes       int64
	maxUntrackedFiles  int
	maxPatchFileBytes  int64
	maxPatchBytes      int
	endedGrace         time.Duration

	registry *registry

	mu      sync.Mutex
	base    context.Context
	locks   map[string]*sync.Mutex
	pending map[string]*pendingCapture
	store   string
	slots   chan struct{}
	wg      sync.WaitGroup
}

type pendingCapture struct {
	dir   string
	again bool
}

// New makes a Service.
func New(opts Options) *Service {
	s := &Service{
		conversations: opts.Conversations, settings: opts.Settings, tickets: opts.Tickets, busy: opts.Busy,
		log: opts.Log, now: opts.Now,
		maxPerConversation: opts.MaxPerConversation, maxFileBytes: opts.MaxFileBytes,
		maxUntrackedFiles: opts.MaxUntrackedFiles, maxPatchFileBytes: opts.MaxPatchFileBytes,
		maxPatchBytes: opts.MaxPatchBytes, endedGrace: opts.EndedGrace,
		registry: &registry{path: opts.RegistryPath},
		base:     context.Background(),
		locks:    map[string]*sync.Mutex{}, pending: map[string]*pendingCapture{},
		slots: make(chan struct{}, maxConcurrentCaptures),
	}
	if s.log == nil {
		s.log = slog.Default()
	}
	if s.now == nil {
		s.now = time.Now
	}
	if s.busy == nil {
		s.busy = func(string) bool { return false }
	}
	setDefault(&s.maxPerConversation, defaultMaxPerConversation)
	setDefault(&s.maxFileBytes, defaultMaxFileBytes)
	setDefault(&s.maxUntrackedFiles, defaultMaxUntrackedFiles)
	setDefault(&s.maxPatchFileBytes, defaultMaxPatchFileBytes)
	setDefault(&s.maxPatchBytes, defaultMaxPatchBytes)
	setDefault(&s.endedGrace, defaultEndedGrace)
	return s
}

func setDefault[T int | int64 | time.Duration](value *T, fallback T) {
	if *value <= 0 {
		*value = fallback
	}
}

// Start ties background captures to ctx and sweeps stale checkpoints now
// and then.
func (s *Service) Start(ctx context.Context) {
	s.mu.Lock()
	s.base = ctx
	s.mu.Unlock()
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		timer := time.NewTimer(time.Minute)
		defer timer.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-timer.C:
				if result, err := s.Sweep(ctx); err != nil {
					s.log.Warn("sweep checkpoints", "err", err)
				} else if result.Deleted > 0 {
					s.log.Info("swept checkpoints", "deleted", result.Deleted, "repositories", result.Repositories)
				}
				timer.Reset(sweepInterval)
			}
		}
	}()
}

// Wait blocks until background work has finished.
func (s *Service) Wait() { s.wg.Wait() }

// TurnCompleted implements core.TurnCheckpointer: it snapshots the
// conversation's directory in the background and returns at once. A capture
// asked for while one of the same conversation runs is taken once more
// after it, not queued per turn.
func (s *Service) TurnCompleted(conversationID, workDir string) {
	if conversationID == "" || workDir == "" {
		return
	}
	s.mu.Lock()
	if pending := s.pending[conversationID]; pending != nil {
		pending.dir, pending.again = workDir, true
		s.mu.Unlock()
		return
	}
	pending := &pendingCapture{dir: workDir}
	s.pending[conversationID] = pending
	base := s.base
	s.mu.Unlock()
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		defer func() {
			// A snapshot is follow-up work: it must never take the daemon down.
			if recovered := recover(); recovered != nil {
				s.log.Error("checkpoint after turn panicked", "conversation", conversationID, "panic", recovered)
				s.mu.Lock()
				delete(s.pending, conversationID)
				s.mu.Unlock()
			}
		}()
		for {
			s.mu.Lock()
			dir := pending.dir
			pending.again = false
			s.mu.Unlock()
			s.captureInBackground(base, conversationID, dir)
			s.mu.Lock()
			if !pending.again {
				delete(s.pending, conversationID)
				s.mu.Unlock()
				return
			}
			s.mu.Unlock()
		}
	}()
}

func (s *Service) captureInBackground(base context.Context, conversationID, dir string) {
	select {
	case s.slots <- struct{}{}:
		defer func() { <-s.slots }()
	case <-base.Done():
		return
	}
	ctx, cancel := context.WithTimeout(base, captureTimeout)
	defer cancel()
	c, created, err := s.Capture(ctx, conversationID, dir)
	switch {
	case errors.Is(err, ErrNotRepository) || errors.Is(err, ErrWorkDirGone):
	case err != nil:
		s.log.Warn("checkpoint after turn", "conversation", conversationID, "dir", dir, "err", err)
	case created:
		s.log.Debug("checkpoint after turn", "conversation", conversationID, "number", c.Number, "commit", c.Commit)
	}
}

// Capture snapshots dir as the conversation's next checkpoint. created is
// false when nothing changed since the latest one, which is returned.
func (s *Service) Capture(ctx context.Context, conversationID, dir string) (Checkpoint, bool, error) {
	r, err := openRepo(ctx, dir)
	if err != nil {
		return Checkpoint{}, false, err
	}
	unlock := s.lock(r)
	defer unlock()
	return s.capture(ctx, r, conversationID, KindTurn, 0)
}

// lock serializes work on one repository's checkpoints in this process.
func (s *Service) lock(r repo) func() {
	s.mu.Lock()
	mu := s.locks[r.common]
	if mu == nil {
		mu = &sync.Mutex{}
		s.locks[r.common] = mu
	}
	s.mu.Unlock()
	mu.Lock()
	return mu.Unlock
}

// storeID is the random id marking checkpoints written by this AgentMux's
// database, so a sweep never prunes checkpoints of conversations another
// database (a test run, another install) knows about.
func (s *Service) storeID(ctx context.Context) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.store != "" || s.settings == nil {
		return s.store
	}
	if value, ok, err := s.settings.GetSetting(ctx, storeIDSetting); err == nil && ok && value != "" {
		s.store = value
		return value
	} else if err != nil {
		return ""
	}
	buf := make([]byte, 12)
	_, _ = rand.Read(buf)
	value := hex.EncodeToString(buf)
	if err := s.settings.SetSetting(ctx, storeIDSetting, value); err != nil {
		return ""
	}
	s.store = value
	return value
}

// Target names a conversation directly or through a Ticket's worker.
type Target struct {
	ConversationID string `json:"conversation_id,omitempty"`
	TicketID       string `json:"ticket_id,omitempty"`
}

// conversation finds the target's conversation.
func (s *Service) conversation(ctx context.Context, target Target) (core.Conversation, error) {
	if s.conversations == nil {
		return core.Conversation{}, ErrNotFound
	}
	id := strings.TrimSpace(target.ConversationID)
	scope, chatID := "", ""
	if id == "" {
		ticketID := strings.TrimSpace(target.TicketID)
		if ticketID == "" || s.tickets == nil {
			return core.Conversation{}, fmt.Errorf("%w: give a conversation or a Ticket", ErrNotFound)
		}
		ticket, err := s.tickets.GetSuperAgentTicket(ctx, ticketID)
		if err != nil {
			return core.Conversation{}, err
		}
		if ticket == nil {
			return core.Conversation{}, fmt.Errorf("%w: no Ticket %q", ErrNotFound, ticketID)
		}
		if ticket.Worker.HostID != "" {
			return core.Conversation{}, ErrRemoteWorker
		}
		// A worker's turns are API invocations of its Agent.
		scope, chatID = "api-agent:"+ticket.Worker.AgentID, ticket.ConversationID
	}
	list, err := s.conversations.ListConversations(ctx, scope, true)
	if err != nil {
		return core.Conversation{}, err
	}
	var found *core.Conversation
	for i := range list {
		c := &list[i]
		if (id != "" && c.ID == id) || (id == "" && c.ChatID == chatID) {
			// Most recently active first: the first open one wins.
			if found == nil || (!found.EndedAt.IsZero() && c.EndedAt.IsZero()) {
				found = c
			}
		}
	}
	if found == nil {
		return core.Conversation{}, fmt.Errorf("%w: no such conversation", ErrNotFound)
	}
	return *found, nil
}

// Listing is a conversation's checkpoints, oldest first.
type Listing struct {
	ConversationID string       `json:"conversation_id"`
	WorkDir        string       `json:"work_dir"`
	Checkpoints    []Checkpoint `json:"checkpoints"`
	// Restorable says whether the conversation is in worktree mode, the
	// only one a restore is allowed in.
	Restorable bool `json:"restorable"`
}

// List reads a conversation's checkpoints.
func (s *Service) List(ctx context.Context, target Target) (Listing, error) {
	conv, err := s.conversation(ctx, target)
	if err != nil {
		return Listing{}, err
	}
	out := Listing{ConversationID: conv.ID, WorkDir: conv.WorkDir, Checkpoints: []Checkpoint{}, Restorable: worktreeMode(conv.WorkDir)}
	r, err := openRepo(ctx, conv.WorkDir)
	if err != nil {
		return out, err
	}
	list, err := r.conversationRefs(ctx, conv.ID)
	if err != nil {
		return out, err
	}
	out.Checkpoints = append(out.Checkpoints, list...)
	return out, nil
}

// Diff reads what checkpoint number changed against the one before it;
// number 0 is the latest.
func (s *Service) Diff(ctx context.Context, target Target, number int) (Diff, error) {
	conv, err := s.conversation(ctx, target)
	if err != nil {
		return Diff{}, err
	}
	r, err := openRepo(ctx, conv.WorkDir)
	if err != nil {
		return Diff{}, err
	}
	list, err := r.conversationRefs(ctx, conv.ID)
	if err != nil {
		return Diff{}, err
	}
	at := find(list, number)
	if at < 0 {
		return Diff{}, ErrNotFound
	}
	c := list[at]
	out := Diff{
		ConversationID: conv.ID, Number: c.Number, Commit: c.Commit, Files: []File{},
		NotCaptured: c.Skipped, NotCapturedMore: c.SkippedMore,
	}
	base := ""
	switch {
	case at > 0:
		out.Base, out.BaseNumber, out.BaseCommit, base = "checkpoint", list[at-1].Number, list[at-1].Commit, list[at-1].Tree
	case c.Head != "":
		out.Base, out.BaseCommit, base = "head", c.Head, c.Head+"^{tree}"
	default:
		out.Base = "empty"
		if base, err = r.emptyTree(ctx); err != nil {
			return out, err
		}
	}
	out.Files, out.Patch, out.Truncated, err = s.diffTrees(ctx, r, base, c.Tree)
	if out.Files == nil {
		out.Files = []File{}
	}
	return out, err
}

func find(list []Checkpoint, number int) int {
	if number <= 0 {
		return len(list) - 1
	}
	for i, c := range list {
		if c.Number == number {
			return i
		}
	}
	return -1
}

// RestoreRequest asks to put a conversation's files back as they were at a
// checkpoint. FilesOnly must be set: it acknowledges that the agent's own
// conversation history is not rewound.
type RestoreRequest struct {
	Target
	Number    int  `json:"number"`
	FilesOnly bool `json:"files_only"`
}

// Restore puts the working tree of a worktree-mode conversation back as it
// was at a checkpoint, after checkpointing the files as they are so the
// restore can be undone. HEAD, the branch and the index are left as they
// are, so `git status` then shows the restored files as changes.
func (s *Service) Restore(ctx context.Context, req RestoreRequest) (RestoreResult, error) {
	if !req.FilesOnly {
		return RestoreResult{}, ErrFilesOnly
	}
	if req.Number <= 0 {
		return RestoreResult{}, fmt.Errorf("%w: name the checkpoint to restore", ErrNotFound)
	}
	conv, err := s.conversation(ctx, req.Target)
	if err != nil {
		return RestoreResult{}, err
	}
	if !worktreeMode(conv.WorkDir) {
		return RestoreResult{}, ErrNotWorktree
	}
	if s.busy(conv.ID) {
		return RestoreResult{}, ErrTurnRunning
	}
	if err := s.refuseShared(ctx, conv); err != nil {
		return RestoreResult{}, err
	}
	r, err := openRepo(ctx, conv.WorkDir)
	if err != nil {
		return RestoreResult{}, err
	}
	unlock := s.lock(r)
	defer unlock()
	list, err := r.conversationRefs(ctx, conv.ID)
	if err != nil {
		return RestoreResult{}, err
	}
	at := find(list, req.Number)
	if at < 0 {
		return RestoreResult{}, ErrNotFound
	}
	target := list[at]
	if target.Worktree != r.top {
		return RestoreResult{}, fmt.Errorf("%w: %s", ErrOtherWorktree, target.Worktree)
	}
	// A turn may have started while this waited for the lock.
	if s.busy(conv.ID) {
		return RestoreResult{}, ErrTurnRunning
	}
	undo, _, err := s.capture(ctx, r, conv.ID, KindBeforeRestore, target.Number)
	if err != nil {
		return RestoreResult{}, fmt.Errorf("checkpoint the files before restoring: %w", err)
	}
	result, err := s.restoreTree(ctx, r, undo, target.Tree)
	result.ConversationID, result.Restored, result.Undo, result.Notice = conv.ID, target.Number, undo.Number, FilesOnlyNotice
	if err != nil {
		if !errors.Is(err, ErrUnsavedFiles) {
			err = fmt.Errorf("restore stopped part way; checkpoint %d holds the files as they were: %w", undo.Number, err)
		}
		return result, err
	}
	return result, nil
}

// refuseShared refuses when another open conversation has the same
// directory: its work would be rewound too.
func (s *Service) refuseShared(ctx context.Context, conv core.Conversation) error {
	list, err := s.conversations.ListConversations(ctx, "", false)
	if err != nil {
		return err
	}
	mine := physical(conv.WorkDir)
	for _, other := range list {
		if other.ID != conv.ID && other.WorkDir != "" && physical(other.WorkDir) == mine {
			return fmt.Errorf("%w: %s", ErrSharedWorktree, other.ID)
		}
	}
	return nil
}

func physical(path string) string {
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		return resolved
	}
	return filepath.Clean(path)
}
