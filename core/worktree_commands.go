package core

import "time"

// WorktreeCommandApproval is an administrator's approval of one command a
// repository's project file (agentmux.json) asks to run in its worktrees.
// It approves the exact text: the digest is of the command as written, so a
// changed character needs a new approval.
type WorktreeCommandApproval struct {
	// Repository is the repository's shared git directory, the same for its
	// checkout and every worktree of it.
	Repository string `json:"repository"`
	// SHA256 is the hex SHA-256 of Command.
	SHA256  string `json:"sha256"`
	Command string `json:"command"`
	// ApprovedBy says who approved it: an account, "bridge token" or the
	// operating-system user of the CLI.
	ApprovedBy string    `json:"approved_by"`
	ApprovedAt time.Time `json:"approved_at"`
}
