package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/user"
	"path/filepath"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"
	"github.com/wangning19940904/AgentMux/core"
	"github.com/wangning19940904/AgentMux/store"
	"github.com/wangning19940904/AgentMux/workspace"
)

// The worktrees command group is the administrator's side of a repository's
// agentmux.json: approving the exact commands it runs in worktrees, seeing
// what they did, and previewing the conversation worktree sweep. It works on
// the database directly, like amux accounts.

func worktreesCmd() *cobra.Command {
	command := &cobra.Command{
		Use:   "worktrees",
		Short: "Approve agentmux.json worktree commands and preview worktree cleanup",
		Long: `A repository can commit an agentmux.json at its root naming a setup command
to run in each new conversation or Ticket worktree, and a teardown to run
before one is removed. They run as this machine's AgentMux user, so each runs
only after an administrator approved its exact text for that repository;
changing the text needs a new approval. See docs/worktree-project-file.md.`,
	}
	command.AddCommand(worktreesApproveCmd())
	command.AddCommand(worktreesApprovalsCmd())
	command.AddCommand(worktreesRevokeCmd())
	command.AddCommand(worktreesLogCmd())
	command.AddCommand(worktreesSweepCmd())
	return command
}

func worktreesApproveCmd() *cobra.Command {
	var commands []string
	var yes bool
	command := &cobra.Command{
		Use:   "approve <checkout>",
		Short: "Approve the commands of a checkout's agentmux.json, exactly as written",
		Long: `Approve the commands of the agentmux.json at the root of <checkout> for its
repository. Without --command every command in the file that is not approved
yet is shown and approved after you confirm (or with --yes). With --command
only that exact text is approved, whether or not the file holds it now.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			repository, checkout, err := workspace.RepositoryOf(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			return withAccountStore(cmd, func(st *store.Store) error {
				out := cmd.OutOrStdout()
				pending := commands
				if len(pending) == 0 {
					statuses, found, err := workspace.ProjectCommandsOf(cmd.Context(), st, repository, checkout)
					if err != nil {
						return err
					}
					if !found {
						return fmt.Errorf("%s has no %s", checkout, workspace.ProjectFileName)
					}
					for _, status := range statuses {
						if !status.Approved {
							pending = append(pending, status.Command)
						}
					}
					if len(pending) == 0 {
						fmt.Fprintf(out, "Every command of %s is approved.\n", filepath.Join(checkout, workspace.ProjectFileName))
						return nil
					}
				}
				for _, text := range pending {
					if _, err := workspace.SplitCommand(text); err != nil {
						return fmt.Errorf("command %q: %w", text, err)
					}
				}
				fmt.Fprintf(out, "Repository %s (%s).\nThese commands will run in its worktrees as %s:\n", checkout, repository, currentUserName())
				for _, text := range pending {
					fmt.Fprintf(out, "  %s\n", text)
				}
				if !yes && !confirm(cmd.InOrStdin(), out, "Approve them? Type yes: ") {
					fmt.Fprintln(out, "Nothing approved.")
					return nil
				}
				by := "cli:" + currentUserName()
				for _, text := range pending {
					if _, err := st.ApproveWorktreeCommand(cmd.Context(), repository, text, by); err != nil {
						return err
					}
				}
				fmt.Fprintf(out, "Approved %d command(s).\n", len(pending))
				return nil
			})
		},
	}
	command.Flags().StringArrayVar(&commands, "command", nil, "approve this exact command text; repeat for several")
	command.Flags().BoolVar(&yes, "yes", false, "approve without asking")
	return command
}

func worktreesApprovalsCmd() *cobra.Command {
	var asJSON bool
	command := &cobra.Command{
		Use:   "approvals [checkout]",
		Short: "List approved commands, or a checkout's agentmux.json and what of it is approved",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return withAccountStore(cmd, func(st *store.Store) error {
				out := cmd.OutOrStdout()
				repository, checkout := "", ""
				if len(args) == 1 {
					var err error
					if repository, checkout, err = workspace.RepositoryOf(cmd.Context(), args[0]); err != nil {
						return err
					}
				}
				approvals, err := st.ListWorktreeCommandApprovals(cmd.Context(), repository)
				if err != nil {
					return err
				}
				var statuses []workspace.ProjectCommandStatus
				found := false
				var fileErr error
				if checkout != "" {
					statuses, found, fileErr = workspace.ProjectCommandsOf(cmd.Context(), st, repository, checkout)
				}
				if asJSON {
					payload := map[string]any{"approvals": approvals}
					if checkout != "" {
						file := map[string]any{"checkout": checkout, "repository": repository, "found": found, "commands": statuses}
						if fileErr != nil {
							file["error"] = fileErr.Error()
						}
						payload["project_file"] = file
					}
					return writeIndentedJSON(out, payload)
				}
				if checkout != "" {
					printProjectFile(out, checkout, statuses, found, fileErr)
				}
				printApprovals(out, approvals)
				return nil
			})
		},
	}
	command.Flags().BoolVar(&asJSON, "json", false, "print JSON")
	return command
}

func printProjectFile(out io.Writer, checkout string, statuses []workspace.ProjectCommandStatus, found bool, err error) {
	path := filepath.Join(checkout, workspace.ProjectFileName)
	switch {
	case err != nil:
		fmt.Fprintf(out, "%s cannot be read: %v\n\n", path, err)
	case !found:
		fmt.Fprintf(out, "%s does not exist.\n\n", path)
	default:
		fmt.Fprintf(out, "%s:\n", path)
		writer := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
		fmt.Fprintln(writer, "KIND\tAPPROVED\tCOMMAND")
		for _, status := range statuses {
			fmt.Fprintf(writer, "%s\t%s\t%s\n", status.Kind, yesNo(status.Approved), status.Command)
		}
		writer.Flush()
		fmt.Fprintln(out)
	}
}

func printApprovals(out io.Writer, approvals []core.WorktreeCommandApproval) {
	if len(approvals) == 0 {
		fmt.Fprintln(out, "No approved commands.")
		return
	}
	writer := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(writer, "REPOSITORY\tSHA256\tAPPROVED BY\tAPPROVED AT\tCOMMAND")
	for _, approval := range approvals {
		fmt.Fprintf(writer, "%s\t%s\t%s\t%s\t%s\n", approval.Repository, approval.SHA256[:12], approval.ApprovedBy,
			approval.ApprovedAt.Local().Format("2006-01-02 15:04"), approval.Command)
	}
	writer.Flush()
}

func worktreesRevokeCmd() *cobra.Command {
	var command, digest string
	cobraCommand := &cobra.Command{
		Use:   "revoke <checkout>",
		Short: "Forget an approved command (--command TEXT or --sha256 DIGEST)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if (command == "") == (digest == "") {
				return fmt.Errorf("give exactly one of --command or --sha256")
			}
			if command != "" {
				digest = workspace.CommandDigest(command)
			}
			repository, _, err := workspace.RepositoryOf(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			return withAccountStore(cmd, func(st *store.Store) error {
				revoked, err := st.RevokeWorktreeCommand(cmd.Context(), repository, digest)
				if err != nil {
					return err
				}
				if !revoked {
					return fmt.Errorf("no approval of %s for %s", digest, repository)
				}
				fmt.Fprintln(cmd.OutOrStdout(), "Revoked.")
				return nil
			})
		},
	}
	cobraCommand.Flags().StringVar(&command, "command", "", "the exact approved command text")
	cobraCommand.Flags().StringVar(&digest, "sha256", "", "the approval's digest, as amux worktrees approvals prints it in full with --json")
	return cobraCommand
}

func worktreesLogCmd() *cobra.Command {
	var asJSON bool
	command := &cobra.Command{
		Use:   "log <worktree>",
		Short: "Show what a worktree's setup and teardown commands did, with their output",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			worktree, err := filepath.Abs(args[0])
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			setup, hasSetup := workspace.ReadSetupRecord(worktree)
			removed, hasRemoved := workspace.ReadRemovedWorktree(worktree)
			if asJSON {
				payload := map[string]any{"worktree": worktree}
				if hasSetup {
					payload["setup"] = setup
				}
				if hasRemoved {
					payload["removed"] = removed
				}
				return writeIndentedJSON(out, payload)
			}
			if !hasSetup && !hasRemoved {
				fmt.Fprintf(out, "No setup or teardown was recorded for %s.\n", worktree)
				return nil
			}
			if hasSetup {
				printCommandRecord(out, setup)
			}
			if hasRemoved {
				fmt.Fprintf(out, "Removed %s; branch %s at %s is kept in %s.\n",
					removed.RemovedAt.Local().Format(time.RFC3339), removed.Branch, shortCommit(removed.Commit), removed.Repository)
				if removed.Teardown != nil {
					printCommandRecord(out, *removed.Teardown)
				}
			}
			return nil
		},
	}
	command.Flags().BoolVar(&asJSON, "json", false, "print JSON")
	return command
}

func printCommandRecord(out io.Writer, record workspace.ProjectCommandRecord) {
	fmt.Fprintf(out, "%s %s at %s (from %s)\n", record.Kind, record.Status, record.StartedAt.Local().Format(time.RFC3339), record.ProjectFile)
	if record.Note != "" {
		fmt.Fprintf(out, "  %s\n", record.Note)
	}
	for _, step := range record.Steps {
		line := fmt.Sprintf("  [%s] %s", step.Status, step.Command)
		if step.ExitCode != nil {
			line += fmt.Sprintf(" (exit %d, %s)", *step.ExitCode, time.Duration(step.DurationMS)*time.Millisecond)
		}
		fmt.Fprintln(out, line)
		if step.Error != "" {
			fmt.Fprintf(out, "    %s\n", step.Error)
		}
		if output := strings.TrimRight(step.Output, "\n"); output != "" {
			for _, text := range strings.Split(output, "\n") {
				fmt.Fprintf(out, "    | %s\n", text)
			}
		}
	}
	fmt.Fprintln(out)
}

func worktreesSweepCmd() *cobra.Command {
	var dryRun, asJSON bool
	var quietDays int
	command := &cobra.Command{
		Use:   "sweep --dry-run",
		Short: "Preview which conversation worktrees the cleanup would remove, and why the rest stay",
		Long: `List every conversation worktree (<repo>.agentmux-worktrees/<slug>) with what the
daemon's sweep would do with it. Nothing is changed: the sweep itself runs in
the daemon, hourly, when [worktrees] conversation_quiet_days is set. The daemon
also keeps a worktree whose conversation has a turn running or a persistent
terminal session attached, which this preview cannot see.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if !dryRun {
				return fmt.Errorf("only --dry-run is supported; the daemon removes worktrees when [worktrees] conversation_quiet_days is set")
			}
			cfg, _, err := loadConfig(false)
			if err != nil {
				return err
			}
			configured := cfg.Worktrees.ConversationQuietDays
			days := quietDays
			if days <= 0 {
				days = configured
			}
			if days <= 0 {
				days = 14
			}
			return withAccountStore(cmd, func(st *store.Store) error {
				sweep := &workspace.ConversationWorktreeSweep{
					Conversations: func(ctx context.Context) ([]core.Conversation, error) {
						return st.ListConversations(ctx, "", true)
					},
					QuietFor: time.Duration(days) * 24 * time.Hour,
				}
				decisions, err := sweep.Plan(cmd.Context())
				if err != nil {
					return err
				}
				out := cmd.OutOrStdout()
				if asJSON {
					return writeIndentedJSON(out, map[string]any{
						"quiet_days": days, "configured_quiet_days": configured, "worktrees": decisions,
					})
				}
				if configured <= 0 {
					fmt.Fprintf(out, "The daemon's sweep is off ([worktrees] conversation_quiet_days is 0). With %d quiet days it would:\n\n", days)
				} else {
					fmt.Fprintf(out, "With %d quiet days the daemon's sweep would:\n\n", days)
				}
				if len(decisions) == 0 {
					fmt.Fprintln(out, "No conversation worktrees.")
					return nil
				}
				writer := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
				fmt.Fprintln(writer, "ACTION\tWORKTREE\tQUIET SINCE\tWHY")
				for _, decision := range decisions {
					fmt.Fprintf(writer, "%s\t%s\t%s\t%s\n", decision.Action, decision.Worktree,
						decision.QuietSince.Local().Format("2006-01-02 15:04"), decision.Reason)
				}
				return writer.Flush()
			})
		},
	}
	command.Flags().BoolVar(&dryRun, "dry-run", false, "list what would be removed and why the rest would stay, changing nothing")
	command.Flags().IntVar(&quietDays, "quiet-days", 0, "quiet days to assume (default: [worktrees] conversation_quiet_days, or 14 when that is off)")
	command.Flags().BoolVar(&asJSON, "json", false, "print JSON")
	return command
}

func writeIndentedJSON(out io.Writer, value any) error {
	encoder := json.NewEncoder(out)
	encoder.SetIndent("", "  ")
	return encoder.Encode(value)
}

func confirm(in io.Reader, out io.Writer, prompt string) bool {
	fmt.Fprint(out, prompt)
	line, _ := bufio.NewReader(in).ReadString('\n')
	return strings.EqualFold(strings.TrimSpace(line), "yes")
}

func currentUserName() string {
	if current, err := user.Current(); err == nil && current.Username != "" {
		return current.Username
	}
	if name := os.Getenv("USER"); name != "" {
		return name
	}
	return "unknown"
}

func shortCommit(commit string) string {
	if len(commit) > 12 {
		return commit[:12]
	}
	return commit
}
