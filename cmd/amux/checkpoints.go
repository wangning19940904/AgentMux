package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/wangning19940904/AgentMux/checkpoint"
)

// checkpointsCmd reads and restores the per-turn checkpoints of a
// conversation's working tree through this machine's AgentMux, which knows
// whether a turn is running (checkpoint/, server/checkpoints.go).
func checkpointsCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "checkpoints",
		Short: "List, diff and restore the per-turn checkpoints of a conversation's files",
		Long: "After every turn AgentMux snapshots the conversation's git checkout as a hidden ref " +
			"(refs/agentmux/checkpoints/<conversation>/<n>), leaving its branch, index and stash alone. " +
			"Name the conversation with --conversation, or a Ticket's worker with --ticket.",
	}
	for _, sub := range []*cobra.Command{checkpointsListCmd(), checkpointsDiffCmd(), checkpointsRestoreCmd()} {
		sub.SilenceUsage = true // a refusal from the daemon is not a usage mistake
		cmd.AddCommand(sub)
	}
	return cmd
}

type checkpointFlags struct {
	conversation, ticket string
	addr, token          string
	json                 bool
}

func (f *checkpointFlags) bind(cmd *cobra.Command) {
	cmd.Flags().StringVar(&f.conversation, "conversation", "", "the conversation id")
	cmd.Flags().StringVar(&f.ticket, "ticket", "", "a Ticket id: its worker's conversation")
	cmd.Flags().StringVar(&f.addr, "addr", "", "this machine's AgentMux address (default from config)")
	cmd.Flags().StringVar(&f.token, "token", "", "bridge token (default from config)")
	cmd.Flags().BoolVar(&f.json, "json", false, "print the answer as JSON")
}

func (f *checkpointFlags) query() (url.Values, error) {
	if (f.conversation == "") == (f.ticket == "") {
		return nil, errors.New("give one of --conversation or --ticket")
	}
	q := url.Values{}
	if f.conversation != "" {
		q.Set("conversation_id", f.conversation)
	} else {
		q.Set("ticket_id", f.ticket)
	}
	return q, nil
}

func checkpointsListCmd() *cobra.Command {
	var flags checkpointFlags
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List a conversation's checkpoints",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			q, err := flags.query()
			if err != nil {
				return err
			}
			var listing checkpoint.Listing
			if err := callCheckpoints(cmd.Context(), flags, http.MethodGet, "/api/v1/checkpoints?"+q.Encode(), nil, &listing); err != nil {
				return err
			}
			if flags.json {
				return printJSON(cmd.OutOrStdout(), listing)
			}
			out := cmd.OutOrStdout()
			fmt.Fprintf(out, "conversation %s in %s", listing.ConversationID, listing.WorkDir)
			if listing.Restorable {
				fmt.Fprint(out, " (worktree mode: restorable)")
			}
			fmt.Fprintln(out)
			if len(listing.Checkpoints) == 0 {
				fmt.Fprintln(out, "no checkpoints")
			}
			for _, c := range listing.Checkpoints {
				line := fmt.Sprintf("%4d  %s  %-14s %s", c.Number, c.CreatedAt.Local().Format("2006-01-02 15:04:05"), c.Kind, shortID(c.Commit))
				if c.RestoreOf > 0 {
					line += fmt.Sprintf("  (taken before restoring %d)", c.RestoreOf)
				}
				if n := len(c.Skipped) + c.SkippedMore; n > 0 {
					line += fmt.Sprintf("  %d untracked file(s) not captured", n)
				}
				fmt.Fprintln(out, line)
			}
			return nil
		},
	}
	flags.bind(cmd)
	return cmd
}

func checkpointsDiffCmd() *cobra.Command {
	var flags checkpointFlags
	var number int
	cmd := &cobra.Command{
		Use:   "diff",
		Short: "Show what one checkpoint changed against the one before it",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			q, err := flags.query()
			if err != nil {
				return err
			}
			if number > 0 {
				q.Set("number", strconv.Itoa(number))
			}
			var diff checkpoint.Diff
			if err := callCheckpoints(cmd.Context(), flags, http.MethodGet, "/api/v1/checkpoints/diff?"+q.Encode(), nil, &diff); err != nil {
				return err
			}
			if flags.json {
				return printJSON(cmd.OutOrStdout(), diff)
			}
			printCheckpointDiff(cmd.OutOrStdout(), diff)
			return nil
		},
	}
	flags.bind(cmd)
	cmd.Flags().IntVar(&number, "number", 0, "the checkpoint (default the latest)")
	return cmd
}

func printCheckpointDiff(out io.Writer, diff checkpoint.Diff) {
	switch diff.Base {
	case "checkpoint":
		fmt.Fprintf(out, "checkpoint %d against checkpoint %d\n", diff.Number, diff.BaseNumber)
	case "head":
		fmt.Fprintf(out, "checkpoint %d against commit %s (no earlier checkpoint)\n", diff.Number, shortID(diff.BaseCommit))
	default:
		fmt.Fprintf(out, "checkpoint %d against an empty tree\n", diff.Number)
	}
	if len(diff.Files) == 0 {
		fmt.Fprintln(out, "no files changed")
	}
	for _, f := range diff.Files {
		name := f.Path
		if f.OldPath != "" {
			name = f.OldPath + " -> " + f.Path
		}
		counts := fmt.Sprintf("+%d -%d", f.Additions, f.Deletions)
		if f.Binary {
			counts = "binary"
		}
		fmt.Fprintf(out, "  %-12s %-10s %s\n", f.Status, counts, name)
		if f.Omitted != "" {
			fmt.Fprintf(out, "               patch left out: %s\n", f.Omitted)
		}
	}
	for _, s := range diff.NotCaptured {
		fmt.Fprintf(out, "note: %s was not captured: %s\n", s.Path, s.Reason)
	}
	if diff.NotCapturedMore > 0 {
		fmt.Fprintf(out, "note: %d more untracked files were not captured\n", diff.NotCapturedMore)
	}
	if diff.Patch != "" {
		fmt.Fprintln(out)
		fmt.Fprint(out, diff.Patch)
		if !strings.HasSuffix(diff.Patch, "\n") {
			fmt.Fprintln(out)
		}
	}
	if diff.Truncated != "" {
		fmt.Fprintf(out, "note: %s\n", diff.Truncated)
	}
}

func checkpointsRestoreCmd() *cobra.Command {
	var flags checkpointFlags
	var number int
	var filesOnly bool
	cmd := &cobra.Command{
		Use:   "restore",
		Short: "Put a worktree-mode conversation's files back as they were at a checkpoint",
		Long: "Restores files only. AgentMux cannot rewind the agent's own conversation history: the agent " +
			"still remembers the later turns. Pass --files-only to acknowledge that. The files as they are " +
			"are checkpointed first, so restoring that checkpoint undoes the restore. Only for conversations " +
			"in worktree mode, and never while a turn is running.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if number <= 0 {
				return errors.New("give the checkpoint with --number")
			}
			if !filesOnly {
				return errors.New("a restore puts back files only; the agent's conversation history is not rewound. Pass --files-only to go ahead")
			}
			request := checkpoint.RestoreRequest{
				Target:    checkpoint.Target{ConversationID: flags.conversation, TicketID: flags.ticket},
				Number:    number,
				FilesOnly: true,
			}
			if _, err := flags.query(); err != nil {
				return err
			}
			var result checkpoint.RestoreResult
			if err := callCheckpoints(cmd.Context(), flags, http.MethodPost, "/api/v1/checkpoints/restore", request, &result); err != nil {
				return err
			}
			if flags.json {
				return printJSON(cmd.OutOrStdout(), result)
			}
			out := cmd.OutOrStdout()
			fmt.Fprintf(out, "restored checkpoint %d: %d file(s) written, %d removed\n", result.Restored, len(result.Written), len(result.Deleted))
			for _, u := range result.Untouched {
				fmt.Fprintf(out, "left as it is: %s (%s)\n", u.Path, u.Reason)
			}
			fmt.Fprintf(out, "to undo: amux checkpoints restore --conversation %s --number %d --files-only\n", result.ConversationID, result.Undo)
			fmt.Fprintln(out, result.Notice)
			return nil
		},
	}
	flags.bind(cmd)
	cmd.Flags().IntVar(&number, "number", 0, "the checkpoint to restore")
	cmd.Flags().BoolVar(&filesOnly, "files-only", false, "acknowledge that only files are restored, not the agent's conversation history")
	return cmd
}

func callCheckpoints(ctx context.Context, flags checkpointFlags, method, path string, body, into any) error {
	addr, token := flags.addr, flags.token
	if addr == "" || token == "" {
		cfg, _, err := loadConfig(false)
		if err != nil {
			return err
		}
		if addr == "" {
			addr = cfg.Server.Addr
		}
		if token == "" {
			token = cfg.Bridge.Token
		}
	}
	if !strings.Contains(addr, "://") {
		addr = "http://" + addr
	}
	var reader io.Reader
	if body != nil {
		data, _ := json.Marshal(body)
		reader = bytes.NewReader(data)
	}
	request, err := http.NewRequestWithContext(ctx, method, strings.TrimSuffix(addr, "/")+path, reader)
	if err != nil {
		return err
	}
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		request.Header.Set("Authorization", "Bearer "+token)
	}
	response, err := (&http.Client{Timeout: 5 * time.Minute}).Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(response.Body, 64<<20))
	if response.StatusCode >= 300 {
		var failure struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(data, &failure) == nil && failure.Error != "" {
			return fmt.Errorf("%s: %s", response.Status, failure.Error)
		}
		return fmt.Errorf("%s: %s", response.Status, strings.TrimSpace(string(data)))
	}
	return json.Unmarshal(data, into)
}

func printJSON(out io.Writer, value any) error {
	encoder := json.NewEncoder(out)
	encoder.SetIndent("", "  ")
	return encoder.Encode(value)
}

func shortID(id string) string {
	if len(id) > 12 {
		return id[:12]
	}
	return id
}
