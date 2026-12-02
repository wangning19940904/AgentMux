package archguard

import (
	"go/ast"
	"strings"
	"testing"
)

// worktreeApprovalWriters are the only packages that may record an approval
// of a repository's agentmux.json command: the CLI and the administrator API.
// An approval lets a file in a repository run a command as the daemon's OS
// user, so no package an agent reaches (the MCP server, tools, the super
// agent's actions, chat commands) may write one; they may only read.
var worktreeApprovalWriters = []string{"cmd/amux", "server", "store"}

// TestWorktreeCommandApprovalWriters fails when a production file outside
// worktreeApprovalWriters calls ApproveWorktreeCommand.
func TestWorktreeCommandApprovalWriters(t *testing.T) {
	idx := loadSources(t)
	found := false
	for _, pkg := range idx.packages {
		for _, file := range pkg.Files {
			if strings.HasSuffix(file.Rel, "_test.go") {
				continue
			}
			ast.Inspect(file.AST, func(n ast.Node) bool {
				selector, ok := n.(*ast.SelectorExpr)
				if !ok || selector.Sel.Name != "ApproveWorktreeCommand" {
					return true
				}
				found = true
				if !underAny(pkg.Dir, worktreeApprovalWriters) {
					t.Errorf("%s: only %v may record a worktree command approval; an agent must never reach the write (docs/worktree-project-file.md)",
						idx.pos(selector), worktreeApprovalWriters)
				}
				return true
			})
		}
	}
	if !found {
		t.Fatal("no call of ApproveWorktreeCommand found: update worktree_approvals_test.go to where approvals are written now")
	}
}
