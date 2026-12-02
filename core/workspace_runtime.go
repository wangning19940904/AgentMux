package core

import (
	"context"
	"fmt"
	"os"
)

func (e *Engine) initializeWorkspace(ctx context.Context, opts WorkspaceInitOptions, fallbackWorkDir string) (string, error) {
	workDir := opts.WorkDir
	if workDir == "" {
		workDir = fallbackWorkDir
	}
	if workDir == "" {
		var err error
		workDir, err = os.Getwd()
		if err != nil {
			return "", err
		}
	}
	if e.workspace == nil {
		return workDir, nil
	}
	opts.WorkDir = workDir
	res, err := e.workspace.InitializeWorkspace(ctx, opts)
	if err != nil {
		return "", fmt.Errorf("initialize workspace: %w", err)
	}
	if res != nil && res.WorkDir != "" {
		return res.WorkDir, nil
	}
	return workDir, nil
}

// waitWorkspaceSetup waits for the background setup of a worktree the
// initializer created with DeferSetup. The binding the caller holds keeps the
// worktree in use meanwhile.
func (e *Engine) waitWorkspaceSetup(ctx context.Context, workDir string) error {
	waiter, ok := e.workspace.(WorkspaceSetupWaiter)
	if !ok {
		return nil
	}
	if err := waiter.WaitWorkspaceSetup(ctx, workDir); err != nil {
		return fmt.Errorf("wait for worktree setup: %w", err)
	}
	return nil
}
