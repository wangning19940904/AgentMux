package store

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
	"time"

	"github.com/wangning19940904/AgentMux/core"
)

// Approvals of the commands a repository's project file (agentmux.json) runs
// in its worktrees (workspace/project_commands.go). Each is of the exact
// command text, keyed by the repository's shared git directory and the text's
// SHA-256. They belong to the machine whose repositories they name, so the
// table is not a hub table.
//
// ApproveWorktreeCommand is the only write that grants one. It is called from
// the CLI and the administrator API only; internal/archguard fails a call from
// anywhere else, so no path an agent reaches can record an approval.

const worktreeCommandApprovalSchema = `
CREATE TABLE IF NOT EXISTS worktree_command_approvals (
	repository TEXT NOT NULL,
	command_sha256 TEXT NOT NULL,
	command TEXT NOT NULL,
	approved_by TEXT NOT NULL,
	approved_at TEXT NOT NULL,
	PRIMARY KEY(repository, command_sha256)
);
`

// WorktreeCommandApproved reports whether the command with this digest is
// approved for repository.
func (s *Store) WorktreeCommandApproved(ctx context.Context, repository, commandSHA256 string) (bool, error) {
	var count int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM worktree_command_approvals WHERE repository=? AND command_sha256=?`,
		repository, strings.ToLower(strings.TrimSpace(commandSHA256))).Scan(&count)
	return count > 0, err
}

// ApproveWorktreeCommand records an administrator's approval of command for
// repository. Only the CLI and the administrator API call it.
func (s *Store) ApproveWorktreeCommand(ctx context.Context, repository, command, approvedBy string) (core.WorktreeCommandApproval, error) {
	repository = strings.TrimSpace(repository)
	if repository == "" || strings.TrimSpace(command) == "" {
		return core.WorktreeCommandApproval{}, fmt.Errorf("an approval needs a repository and a command")
	}
	digest := sha256.Sum256([]byte(command))
	approval := core.WorktreeCommandApproval{
		Repository: repository, SHA256: hex.EncodeToString(digest[:]), Command: command,
		ApprovedBy: strings.TrimSpace(approvedBy), ApprovedAt: time.Now().UTC(),
	}
	if approval.ApprovedBy == "" {
		approval.ApprovedBy = "administrator"
	}
	_, err := s.writer.ExecContext(ctx, `INSERT INTO worktree_command_approvals(repository,command_sha256,command,approved_by,approved_at)
		VALUES(?,?,?,?,?) ON CONFLICT(repository,command_sha256) DO UPDATE SET
		command=excluded.command,approved_by=excluded.approved_by,approved_at=excluded.approved_at`,
		approval.Repository, approval.SHA256, approval.Command, approval.ApprovedBy, approval.ApprovedAt.Format(time.RFC3339Nano))
	return approval, err
}

// RevokeWorktreeCommand removes an approval. It reports whether there was one.
func (s *Store) RevokeWorktreeCommand(ctx context.Context, repository, commandSHA256 string) (bool, error) {
	result, err := s.writer.ExecContext(ctx, `DELETE FROM worktree_command_approvals WHERE repository=? AND command_sha256=?`,
		repository, strings.ToLower(strings.TrimSpace(commandSHA256)))
	if err != nil {
		return false, err
	}
	rows, err := result.RowsAffected()
	return rows > 0, err
}

// ListWorktreeCommandApprovals lists approvals, of one repository when it is
// not empty.
func (s *Store) ListWorktreeCommandApprovals(ctx context.Context, repository string) ([]core.WorktreeCommandApproval, error) {
	query := `SELECT repository,command_sha256,command,approved_by,approved_at FROM worktree_command_approvals`
	var args []any
	if repository != "" {
		query += ` WHERE repository=?`
		args = append(args, repository)
	}
	rows, err := s.db.QueryContext(ctx, query+` ORDER BY repository, approved_at`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []core.WorktreeCommandApproval{}
	for rows.Next() {
		var approval core.WorktreeCommandApproval
		var approvedAt string
		if err := rows.Scan(&approval.Repository, &approval.SHA256, &approval.Command, &approval.ApprovedBy, &approvedAt); err != nil {
			return nil, err
		}
		approval.ApprovedAt, _ = time.Parse(time.RFC3339Nano, approvedAt)
		out = append(out, approval)
	}
	return out, rows.Err()
}
