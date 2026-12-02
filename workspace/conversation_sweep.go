package workspace

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/wangning19940904/AgentMux/core"
)

// A conversation worktree (<repo>.agentmux-worktrees/<slug>) belongs to one
// conversation and is never removed by anything else. The sweep removes one
// after its conversation has been quiet for a while, with the same rules as a
// Ticket's: only when nothing in it would be lost (on a branch, no work that
// is not committed), keeping the branch and leaving a restore note, so the
// conversation's next turn checks the branch out at the same path again. It
// is off unless a quiet period is configured.

// Sweep decisions.
const (
	SweepRemove  = "remove"
	SweepRemoved = "removed"
	SweepKeep    = "keep"
)

// DefaultSweepRemovals bounds the removals of one sweep.
const DefaultSweepRemovals = 10

// ConversationWorktreeSweep finds and removes quiet conversation worktrees.
type ConversationWorktreeSweep struct {
	// Conversations lists every conversation, ended ones included.
	Conversations func(ctx context.Context) ([]core.Conversation, error)
	// QuietFor is how long a worktree's conversations must have been quiet.
	QuietFor time.Duration
	// Hold runs remove while no turn of the conversations can start or run
	// in this process, or returns why the worktree must stay (a turn is
	// running, a persistent session is attached). Only the daemon has one; a
	// sweep without it only plans.
	Hold func(ctx context.Context, scope string, conversationIDs []string, remove func(context.Context) error) (kept string, err error)
	// Teardown approves the project file's teardown commands; nil runs none.
	Teardown CommandApprovals
	// MaxRemovals bounds one Run; zero means DefaultSweepRemovals.
	MaxRemovals int
	Log         *slog.Logger
	Now         func() time.Time
}

// SweepDecision is what a sweep does with one conversation worktree.
type SweepDecision struct {
	Worktree string `json:"worktree"`
	// Checkout is the repository checkout the worktree was made beside.
	Checkout      string    `json:"checkout"`
	Scope         string    `json:"scope"`
	Conversations []string  `json:"conversations"`
	QuietSince    time.Time `json:"quiet_since"`
	Action        string    `json:"action"`
	// Reason says why the worktree is kept, or what removing it did.
	Reason string `json:"reason,omitempty"`
	Branch string `json:"branch,omitempty"`
}

func (s *ConversationWorktreeSweep) now() time.Time {
	if s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

// Plan decides what a sweep would do with each conversation worktree that
// exists, and changes nothing. A worktree it would remove may still be kept
// by Run when the daemon finds a turn running in it.
func (s *ConversationWorktreeSweep) Plan(ctx context.Context) ([]SweepDecision, error) {
	if s.QuietFor <= 0 {
		return nil, fmt.Errorf("the conversation worktree sweep needs a quiet period")
	}
	conversations, err := s.Conversations(ctx)
	if err != nil {
		return nil, fmt.Errorf("list conversations: %w", err)
	}
	now := s.now()
	groups := map[string]*SweepDecision{}
	for _, conversation := range conversations {
		top, checkout, ok := conversationWorktreeOf(conversation.WorkDir)
		if !ok {
			continue
		}
		decision := groups[top]
		if decision == nil {
			decision = &SweepDecision{Worktree: top, Checkout: checkout, Scope: conversation.Scope}
			groups[top] = decision
		}
		if decision.Scope != conversation.Scope {
			// One worktree, two scopes: its slug was not made by this
			// AgentMux, so leave it alone.
			decision.Action, decision.Reason = SweepKeep, "conversations of more than one scope use it"
		}
		decision.Conversations = append(decision.Conversations, conversation.ID)
		for _, at := range []time.Time{conversation.LastActiveAt, conversation.UpdatedAt, conversation.CreatedAt} {
			if at.After(decision.QuietSince) {
				decision.QuietSince = at.UTC()
			}
		}
	}
	decisions := make([]SweepDecision, 0, len(groups))
	for _, decision := range groups {
		if info, err := os.Lstat(decision.Worktree); err != nil || !info.IsDir() {
			continue // removed already, or never made
		}
		// Every turn writes workspace.json, also turns that keep no
		// conversation record.
		if info, err := os.Stat(filepath.Join(decision.Worktree, ".agentmux", "workspace.json")); err == nil && info.ModTime().After(decision.QuietSince) {
			decision.QuietSince = info.ModTime().UTC()
		}
		sort.Strings(decision.Conversations)
		if decision.Action == "" {
			s.decide(ctx, decision, now)
		}
		decisions = append(decisions, *decision)
	}
	sort.Slice(decisions, func(i, j int) bool { return decisions[i].Worktree < decisions[j].Worktree })
	return decisions, ctx.Err()
}

func (s *ConversationWorktreeSweep) decide(ctx context.Context, decision *SweepDecision, now time.Time) {
	if quiet := now.Sub(decision.QuietSince); quiet < s.QuietFor {
		decision.Action = SweepKeep
		decision.Reason = fmt.Sprintf("last active %s ago; removed after %s quiet", roundDuration(quiet), roundDuration(s.QuietFor))
		return
	}
	kept, err := CheckCleanWorktree(ctx, decision.Worktree)
	switch {
	case err != nil:
		decision.Action, decision.Reason = SweepKeep, "could not inspect it: "+err.Error()
	case kept != "":
		decision.Action, decision.Reason = SweepKeep, kept
	default:
		decision.Action = SweepRemove
		decision.Reason = fmt.Sprintf("quiet for %s, clean, its branch stays", roundDuration(now.Sub(decision.QuietSince)))
	}
}

// Run removes the worktrees Plan would remove, at most MaxRemovals, each
// while Hold keeps turns of its conversations from starting. It returns every
// decision with what happened.
func (s *ConversationWorktreeSweep) Run(ctx context.Context) ([]SweepDecision, error) {
	if s.Hold == nil {
		return nil, fmt.Errorf("the conversation worktree sweep runs only in the daemon")
	}
	decisions, err := s.Plan(ctx)
	if err != nil {
		return decisions, err
	}
	limit := s.MaxRemovals
	if limit <= 0 {
		limit = DefaultSweepRemovals
	}
	removed := 0
	for index := range decisions {
		decision := &decisions[index]
		if decision.Action != SweepRemove {
			continue
		}
		if removed >= limit || ctx.Err() != nil {
			decision.Action, decision.Reason = SweepKeep, "this sweep removed enough; the next one looks again"
			continue
		}
		var removal WorktreeRemoval
		var removeErr error
		kept, err := s.Hold(ctx, decision.Scope, decision.Conversations, func(ctx context.Context) error {
			removal, removeErr = RemoveCleanWorktreeWith(ctx, decision.Worktree, s.now(), RemovalOptions{Teardown: s.Teardown})
			return nil
		})
		switch {
		case err != nil:
			decision.Action, decision.Reason = SweepKeep, err.Error()
		case kept != "":
			decision.Action, decision.Reason = SweepKeep, kept
		case removal.Removed:
			removed++
			decision.Action, decision.Branch = SweepRemoved, removal.Note.Branch
			decision.Reason = "removed; the restore note is " + decision.Worktree + removedWorktreeSuffix
			if removal.Note.Teardown != nil && removal.Note.Teardown.Status != CommandsOK {
				decision.Reason += "; teardown " + removal.Note.Teardown.Status + ": " + removal.Note.Teardown.Note
			}
			if removeErr != nil {
				decision.Reason += "; " + removeErr.Error()
			}
		case removeErr != nil:
			decision.Action, decision.Reason = SweepKeep, removeErr.Error()
		default:
			decision.Action, decision.Reason = SweepKeep, removal.Kept
		}
		s.logDecision(*decision)
	}
	return decisions, nil
}

func (s *ConversationWorktreeSweep) logDecision(decision SweepDecision) {
	if s.Log == nil {
		return
	}
	if decision.Action == SweepRemoved {
		s.Log.Info("removed a quiet conversation's worktree", "dir", decision.Worktree, "branch", decision.Branch, "note", decision.Reason)
		return
	}
	s.Log.Debug("kept a quiet conversation's worktree", "dir", decision.Worktree, "why", decision.Reason)
}

// Start runs the sweep every interval until ctx ends, the first time one
// interval after it starts.
func (s *ConversationWorktreeSweep) Start(ctx context.Context, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if _, err := s.Run(ctx); err != nil && ctx.Err() == nil && s.Log != nil {
				s.Log.Warn("sweep quiet conversation worktrees", "err", err)
			}
		}
	}
}

// conversationWorktreeOf returns the top of the conversation worktree a work
// directory is in, <repo>.agentmux-worktrees/<slug>, and <repo>. ok is false
// for any other directory, Ticket worktrees included.
func conversationWorktreeOf(workDir string) (top, checkout string, ok bool) {
	workDir = filepath.Clean(strings.TrimSpace(workDir))
	if workDir == "." || !filepath.IsAbs(workDir) {
		return "", "", false
	}
	for dir := workDir; ; {
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", "", false
		}
		if root, found := strings.CutSuffix(parent, conversationWorktreeRootSuffix); found && root != "" && !strings.HasSuffix(root, string(filepath.Separator)) {
			return dir, root, true
		}
		dir = parent
	}
}

func roundDuration(d time.Duration) string {
	switch {
	case d >= 48*time.Hour:
		return fmt.Sprintf("%dd", int(d/(24*time.Hour)))
	case d >= time.Hour:
		return fmt.Sprintf("%dh", int(d.Round(time.Hour)/time.Hour))
	default:
		return fmt.Sprintf("%dm", int(d.Round(time.Minute)/time.Minute))
	}
}
