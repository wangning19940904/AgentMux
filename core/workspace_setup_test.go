package core

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// setupInitializer gives each conversation a work directory of its own and
// holds the setup of "chat:slow" until release is closed.
type setupInitializer struct {
	mu       sync.Mutex
	deferred []bool
	waiting  chan struct{}
	release  chan struct{}
}

func (i *setupInitializer) InitializeWorkspace(_ context.Context, opts WorkspaceInitOptions) (*WorkspaceInitResult, error) {
	i.mu.Lock()
	i.deferred = append(i.deferred, opts.DeferSetup)
	i.mu.Unlock()
	return &WorkspaceInitResult{WorkDir: filepath.Join(opts.WorkDir, opts.ConversationKey)}, nil
}

func (i *setupInitializer) WaitWorkspaceSetup(ctx context.Context, workDir string) error {
	if filepath.Base(workDir) != "chat:slow" {
		return nil
	}
	i.waiting <- struct{}{}
	select {
	case <-i.release:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func setupRuntime(t *testing.T) (*channelRuntime, *setupInitializer) {
	t.Helper()
	engine := NewEngine(nil, NewHookRunner(nil, nil))
	initializer := &setupInitializer{waiting: make(chan struct{}, 1), release: make(chan struct{})}
	engine.SetWorkspaceInitializer(initializer)
	rt := &channelRuntime{
		owner: engine, channel: Channel{ID: "setup"}, agent: &fakeAgent{}, workDir: t.TempDir(),
		sessions: map[string]*channelSessionBinding{}, controlTasks: map[string]*channelControlState{},
		directTurns: map[string]*directChannelTurn{},
	}
	return rt, initializer
}

func TestChannelTurnWaitsForWorktreeSetupWithoutTheChannelLock(t *testing.T) {
	rt, initializer := setupRuntime(t)
	ctx := context.Background()
	slowDone := make(chan error, 1)
	go func() {
		_, _, _, _, release, err := rt.session(ctx, &Message{ChatID: "slow", ConversationKey: "chat:slow"})
		if release != nil {
			release()
		}
		slowDone <- err
	}()
	select {
	case <-initializer.waiting:
	case <-time.After(10 * time.Second):
		t.Fatal("the turn never waited for its setup")
	}
	if !rt.mu.TryLock() {
		t.Fatal("the turn waits for its worktree setup holding the channel's session lock")
	}
	rt.mu.Unlock()

	// Another conversation of the channel starts meanwhile.
	fast := make(chan error, 1)
	go func() {
		_, _, _, _, release, err := rt.session(ctx, &Message{ChatID: "fast", ConversationKey: "chat:fast"})
		if release != nil {
			release()
		}
		fast <- err
	}()
	select {
	case err := <-fast:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("another conversation waited for this one's setup")
	}
	select {
	case <-slowDone:
		t.Fatal("the turn went on before its setup finished")
	default:
	}
	close(initializer.release)
	if err := <-slowDone; err != nil {
		t.Fatal(err)
	}
	for _, deferred := range initializer.deferred {
		if !deferred {
			t.Fatal("a channel turn asked for its setup under the lock")
		}
	}
}

func TestChannelTurnGivesUpWaitingForSetupWhenCancelled(t *testing.T) {
	rt, initializer := setupRuntime(t)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, _, _, _, _, err := rt.session(ctx, &Message{ChatID: "slow", ConversationKey: "chat:slow"})
		done <- err
	}()
	<-initializer.waiting
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if binding := rt.sessions["chat:slow"]; binding == nil || binding.active != 0 {
		t.Fatalf("the cancelled turn still holds its session: %+v", binding)
	}
}
