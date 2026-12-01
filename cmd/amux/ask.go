package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/wangning19940904/AgentMux/superagent"
)

// askCmd is how a worker running a Ticket asks its brain a question without
// ending its turn: it records the question, then waits for the answer and
// prints it. The Ticket's token is the credential.
func askCmd() *cobra.Command {
	var flags dispatchFlags
	var wait time.Duration
	var questionFile string
	cmd := &cobra.Command{
		Use:   `ask "<question>"`,
		Short: "Ask the router a question about the Ticket you are working on, and wait for its answer",
		Long: "A worker is given a token and this command in its Ticket's first input. ask sends the question to the " +
			"agent's router and waits for its answer: 10 minutes by default, at most 30. It prints the answer, " +
			"or what to do without one. At most 3 questions a turn, one at a time.",
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			question := ""
			if len(args) == 1 {
				question = args[0]
			}
			if questionFile != "" {
				var data []byte
				var err error
				if questionFile == "-" {
					data, err = io.ReadAll(cmd.InOrStdin())
				} else {
					data, err = os.ReadFile(questionFile)
				}
				if err != nil {
					return err
				}
				question = string(data)
			}
			if strings.TrimSpace(question) == "" {
				return errors.New("give the question as the argument, or --question-file")
			}
			result, err := runAsk(cmd.Context(), flags.addr, flags.token, question, wait, time.Second)
			if err != nil {
				return err
			}
			return printAsk(cmd, result, flags.json)
		},
	}
	flags.register(cmd)
	cmd.Flags().DurationVar(&wait, "wait", 10*time.Minute, "how long to wait for the answer, at most 30m")
	cmd.Flags().StringVar(&questionFile, "question-file", "", "read the question from a file, or - for standard input")
	return cmd
}

// runAsk starts the ask and reads it until it is no longer waiting. The host
// keeps the deadline, so the last read reports that nobody answered.
func runAsk(ctx context.Context, addr, token, question string, wait, pause time.Duration) (superagent.WorkerAskResult, error) {
	request := superagent.WorkerAskRequest{Token: token, Question: question, WaitSeconds: int(wait.Seconds())}
	result, err := callWorkerAsk(ctx, addr, superagent.WorkerAskStartPath, request)
	if err != nil {
		return result, err
	}
	for result.Status == "waiting" {
		read := superagent.WorkerAskRequest{Token: token, ID: result.ID, PollSeconds: 30}
		next, err := callWorkerAsk(ctx, addr, superagent.WorkerAskReadPath, read)
		if err != nil {
			// A failed read is tried again until the deadline: the answer is
			// kept on the Ticket.
			if time.Now().After(result.Deadline.Add(time.Minute)) {
				return result, err
			}
			select {
			case <-ctx.Done():
				return result, ctx.Err()
			case <-time.After(5 * pause):
			}
			continue
		}
		result = next
		if result.Status == "waiting" {
			select {
			case <-ctx.Done():
				return result, ctx.Err()
			case <-time.After(pause):
			}
		}
	}
	return result, nil
}

func callWorkerAsk(ctx context.Context, addr, path string, request superagent.WorkerAskRequest) (superagent.WorkerAskResult, error) {
	var result superagent.WorkerAskResult
	if strings.TrimSpace(request.Token) == "" {
		return result, errors.New("--token is required: use the token from your Ticket's brief")
	}
	if addr == "" {
		cfg, _, err := loadConfig(false)
		if err != nil {
			return result, err
		}
		addr = cfg.Server.Addr
	}
	if !strings.Contains(addr, "://") {
		addr = "http://" + addr
	}
	body, _ := json.Marshal(request)
	httpRequest, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimSuffix(addr, "/")+path, bytes.NewReader(body))
	if err != nil {
		return result, err
	}
	httpRequest.Header.Set("Content-Type", "application/json")
	response, err := (&http.Client{Timeout: 3 * time.Minute}).Do(httpRequest)
	if err != nil {
		return result, err
	}
	defer response.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if response.StatusCode >= 300 {
		var failure struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(data, &failure) == nil && failure.Error != "" {
			return result, fmt.Errorf("ask refused (%s): %s", response.Status, failure.Error)
		}
		return result, fmt.Errorf("ask failed: %s: %s", response.Status, strings.TrimSpace(string(data)))
	}
	if err := json.Unmarshal(data, &result); err != nil {
		return result, fmt.Errorf("read the answer: %w", err)
	}
	return result, nil
}

func printAsk(cmd *cobra.Command, result superagent.WorkerAskResult, asJSON bool) error {
	out := cmd.OutOrStdout()
	if asJSON {
		encoder := json.NewEncoder(out)
		encoder.SetIndent("", "  ")
		return encoder.Encode(result)
	}
	fmt.Fprintf(out, "status: %s\nquestions left this turn: %d\n\n%s\n", result.Status, result.AsksLeft, result.Message)
	return nil
}
