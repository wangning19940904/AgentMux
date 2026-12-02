//go:build prompteval

package superagent

// The prompt eval: cases in testdata/prompteval/cases replay events through
// the real Service, with its stores, workers and replies stubbed, so the
// brain is asked with the prompt AgentMux builds from this checkout, and each
// answer is graded by what it does. It is built only with the prompteval tag,
// so make check never runs it: a live run calls a paid model.
//
//	go test -tags prompteval ./superagent -run TestPromptEval -v
//
// replays the recorded answers, which checks the harness and the cases
// themselves at no cost. A live run sets the model command, which gets the
// prompt on its standard input and prints the answer:
//
//	PROMPT_EVAL_CMD='claude -p --output-format json' PROMPT_EVAL_OUT=/tmp/eval-run \
//	  go test -tags prompteval ./superagent -run TestPromptEval -v -timeout 60m
//
// See testdata/prompteval/README.md for every setting.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/wangning19940904/AgentMux/core"
	"github.com/wangning19940904/AgentMux/framework/health"
)

// evalSettings are a run's settings, from the environment.
type evalSettings struct {
	command  string
	out      string
	filter   []string
	samples  int
	baseline string
}

func evalSettingsFromEnv(t *testing.T) evalSettings {
	settings := evalSettings{
		command:  strings.TrimSpace(os.Getenv("PROMPT_EVAL_CMD")),
		out:      strings.TrimSpace(os.Getenv("PROMPT_EVAL_OUT")),
		baseline: strings.TrimSpace(os.Getenv("PROMPT_EVAL_BASELINE")),
		samples:  1,
	}
	for _, item := range strings.Split(os.Getenv("PROMPT_EVAL_CASES"), ",") {
		if item = strings.TrimSpace(item); item != "" {
			settings.filter = append(settings.filter, item)
		}
	}
	if settings.command != "" {
		settings.samples = 3
		if settings.out == "" {
			t.Fatal("a live run needs PROMPT_EVAL_OUT, the directory its results go to")
		}
	}
	if text := strings.TrimSpace(os.Getenv("PROMPT_EVAL_SAMPLES")); text != "" {
		samples, err := strconv.Atoi(text)
		if err != nil || samples < 1 {
			t.Fatalf("PROMPT_EVAL_SAMPLES must be a positive number, not %q", text)
		}
		if settings.command == "" && samples != 1 {
			t.Log("recorded answers do not vary: running one sample per case")
			samples = 1
		}
		settings.samples = samples
	}
	return settings
}

func TestPromptEval(t *testing.T) {
	settings := evalSettingsFromEnv(t)
	cases, err := loadEvalCases(filepath.Join("testdata", "prompteval", "cases"))
	if err != nil {
		t.Fatal(err)
	}
	var baseline []evalSampleRow
	if settings.baseline != "" {
		if baseline, err = readEvalRows(settings.baseline); err != nil {
			t.Fatal(err)
		}
	}
	live := settings.command != ""
	var run []evalCase
	for _, c := range cases {
		if !evalCaseSelected(settings.filter, c) || (live && c.Kind == evalKindSelfCheck) {
			continue
		}
		run = append(run, c)
	}
	if len(run) == 0 {
		t.Fatalf("no case matches PROMPT_EVAL_CASES=%q", strings.Join(settings.filter, ","))
	}
	if settings.out != "" {
		if err := os.MkdirAll(filepath.Join(settings.out, "prompts"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	started := time.Now()
	var mu sync.Mutex
	var rows []evalSampleRow
	t.Run("cases", func(t *testing.T) {
		for _, c := range run {
			for sample := 1; sample <= settings.samples; sample++ {
				t.Run(fmt.Sprintf("%s/%d", c.ID, sample), func(t *testing.T) {
					t.Parallel()
					row := runEvalSample(t, c, sample, settings)
					mu.Lock()
					rows = append(rows, row)
					mu.Unlock()
					for _, check := range row.Checks {
						mark := "ok  "
						if !check.Passed {
							mark = "FAIL"
						}
						t.Logf("%s turn %d %s %s", mark, check.Turn, check.Check, check.Detail)
					}
					if row.Error != "" {
						t.Logf("error: %s", row.Error)
					}
					if live {
						return
					}
					switch {
					case c.Kind == evalKindSelfCheck && row.Passed:
						t.Errorf("the recorded answers are wrong on purpose, but every check passed")
					case c.Kind != evalKindSelfCheck && !row.Passed:
						t.Errorf("the recorded answers fail their own checks")
					}
				})
			}
		}
	})
	// Rows in case order, then sample order, so runs diff cleanly.
	order := map[string]int{}
	for index, c := range run {
		order[c.ID] = index
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].Case != rows[j].Case {
			return order[rows[i].Case] < order[rows[j].Case]
		}
		return rows[i].Sample < rows[j].Sample
	})
	info := evalRunInfo{Started: started, Command: settings.command, Samples: settings.samples, Baseline: settings.baseline, Seconds: time.Since(started).Seconds()}
	summary := renderEvalSummary(info, rows, baseline)
	t.Log("\n" + summary)
	if settings.out != "" {
		var lines bytes.Buffer
		for _, row := range rows {
			data, _ := json.Marshal(row)
			lines.Write(data)
			lines.WriteByte('\n')
		}
		if err := os.WriteFile(filepath.Join(settings.out, "results.jsonl"), lines.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(settings.out, "summary.md"), []byte(summary), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if baseline != nil {
		for _, change := range compareEvalBaseline(evalVerdicts(rows), evalVerdicts(baseline)) {
			if change.Status == evalRegressed {
				t.Errorf("case %s regressed: it passed in the baseline and fails now", change.Case)
			}
		}
	}
}

// runEvalSample runs one sample of a case and grades it.
func runEvalSample(t *testing.T, c evalCase, sample int, settings evalSettings) evalSampleRow {
	row := evalSampleRow{Case: c.ID, Area: c.Area, Kind: c.Kind, Sample: sample, CostKnown: settings.command != ""}
	started := time.Now()

	var h *harness
	var brain *brainHarness
	if c.Role == evalRoleChat {
		brain = newBrainHarness(t, true)
		h = brain.harness
	} else {
		h = newHarness(t)
	}
	applyEvalSetup(t, h, c.Setup)
	// The model runs in the agent's home, as the brain does, so it can read
	// its memory and tickets.
	home, err := h.service.ensureHome(h.agent.ID)
	if err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	workerTurns := 0
	h.workers.run = func(context.Context, workerCall) (string, error) {
		mu.Lock()
		defer mu.Unlock()
		workerTurns++
		if workerTurns <= len(c.WorkerReports) {
			return c.WorkerReports[workerTurns-1], nil
		}
		return "done", nil
	}
	type seenTurn struct {
		evalSeen
		prompt string
	}
	var turns []seenTurn
	models := map[string]bool{}
	// tickets are the Tickets in the order they appeared, for {{ticket:N}}
	// in recorded answers; ones that appear together go by title.
	var tickets []string
	known := map[string]bool{}
	ticketRefs := func(text string) string {
		var fresh []core.SuperAgentTicket
		for _, ticket := range h.store.allTickets() {
			if !known[ticket.ID] {
				known[ticket.ID] = true
				fresh = append(fresh, ticket)
			}
		}
		sort.Slice(fresh, func(i, j int) bool { return fresh[i].Title < fresh[j].Title })
		for _, ticket := range fresh {
			tickets = append(tickets, ticket.ID)
		}
		for index, id := range tickets {
			text = strings.ReplaceAll(text, fmt.Sprintf("{{ticket:%d}}", index+1), id)
		}
		return text
	}
	// answer is the brain's answer to the next turn: the model's for a
	// graded turn of a live run, the recorded one otherwise, and nothing
	// for a turn past the case's, so a case never pays for turns it does
	// not grade.
	answer := func(prompt string) string {
		mu.Lock()
		index := len(turns)
		turns = append(turns, seenTurn{prompt: prompt, evalSeen: evalSeen{Kind: promptKind(prompt)}})
		mu.Unlock()
		text := ""
		if index < len(c.Turns) {
			spec := c.Turns[index]
			if settings.command != "" && !spec.Scripted {
				output, err := askEvalModel(settings.command, home, prompt)
				mu.Lock()
				if err != nil && row.Error == "" {
					row.Error = fmt.Sprintf("turn %d: %v", index+1, err)
				}
				row.CostUSD += output.CostUSD
				row.CostKnown = row.CostKnown && output.CostKnown
				for _, model := range output.Models {
					models[model] = true
				}
				mu.Unlock()
				text = output.Answer
			} else {
				mu.Lock()
				text = ticketRefs(spec.recordedAnswer())
				mu.Unlock()
			}
		}
		if settings.out != "" {
			name := fmt.Sprintf("%s-%d-turn%d.txt", c.ID, sample, index+1)
			_ = os.WriteFile(filepath.Join(settings.out, "prompts", name), []byte(prompt), 0o644)
		}
		mu.Lock()
		turns[index].Answer = text
		mu.Unlock()
		return text
	}
	routerAnswer := func(req core.InvocationRequest) (string, error) { return answer(req.Input), nil }
	h.router.answer, h.router.updates = routerAnswer, routerAnswer

	for _, event := range c.Events {
		if brain != nil {
			runEvalChatTurn(t, brain, event, answer, func(refused string) {
				mu.Lock()
				defer mu.Unlock()
				if len(turns) > 0 {
					turns[len(turns)-1].Refused = refused
				}
			})
		} else {
			h.ingest(firstNonEmpty(event.Actor, "alice"), firstNonEmpty(event.Thread, "github:acme/app#1"), event.Text, !event.Unaddressed)
		}
		settleWithin(h, 2*time.Minute)
	}
	settleWithin(h, 2*time.Minute)

	mu.Lock()
	defer mu.Unlock()
	// A refused router answer shows in the next router prompt as feedback.
	for index := range turns {
		if index+1 < len(turns) && turns[index].Refused == "" {
			if _, after, found := strings.Cut(turns[index+1].prompt, "Your previous answer to it was not carried out: "); found {
				turns[index].Refused, _, _ = strings.Cut(after, ". Nothing happened")
			}
		}
	}
	row.Passed = true
	for index, spec := range c.Turns {
		if index < len(turns) {
			row.Answers = append(row.Answers, turns[index].Answer)
		}
		if spec.Scripted {
			continue
		}
		var checks []evalCheck
		if index >= len(turns) {
			checks = []evalCheck{{Turn: index + 1, Check: "happened", Detail: "the brain was never asked this turn"}}
		} else {
			checks = gradeEvalTurn(index+1, spec, turns[index].evalSeen)
		}
		for _, check := range checks {
			row.Passed = row.Passed && check.Passed
		}
		row.Checks = append(row.Checks, checks...)
	}
	for model := range models {
		row.Models = append(row.Models, model)
	}
	sort.Strings(row.Models)
	if row.Error != "" {
		row.Passed = false
	}
	row.Seconds = time.Since(started).Seconds()
	return row
}

// runEvalChatTurn is one chat message to the brain: the brief AgentMux puts
// before it (BrainBrief), the message, and the answer carried out
// (BrainFinished). The channel engine's own framing of the message is left
// out. refused is told why AgentMux could not carry the answer out.
func runEvalChatTurn(t *testing.T, h *brainHarness, event evalEvent, answer func(string) string, refused func(string)) {
	ctx := context.Background()
	msg := *h.msg
	h.store.mu.Lock()
	count := len(h.store.triggers)
	h.store.mu.Unlock()
	msg.ID = fmt.Sprintf("om_%d", count+1)
	msg.SourceMessageID = msg.ID
	msg.Text = event.Text
	brief := h.service.BrainBrief(ctx, "coder", &msg)
	if brief == "" {
		t.Fatal("the brain got no brief: the agent has no workers")
	}
	text := answer(brief + "\n\n" + msg.Text)
	h.service.BrainFinished(ctx, "coder", &msg, text)
	h.store.mu.Lock()
	defer h.store.mu.Unlock()
	for _, trigger := range h.store.triggers {
		if trigger.DedupeKey == msg.ID && trigger.Disposition == core.SuperAgentDispositionFailed {
			refused(trigger.Reason)
		}
	}
}

// applyEvalSetup gives the harness's agent what a case sets up.
func applyEvalSetup(t *testing.T, h *harness, setup evalSetup) {
	home, err := h.service.ensureHome(h.agent.ID)
	if err != nil {
		t.Fatal(err)
	}
	for name, text := range setup.Memory {
		if err := os.WriteFile(filepath.Join(home, memoryDirName, filepath.Base(name)), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	local := map[string]health.Record{}
	remote := map[string][]health.Record{}
	for _, item := range setup.Health {
		record := health.Record{Kind: item.Runtime, State: health.State(item.State), Reason: item.Reason, CheckedAt: h.service.now().UTC()}
		if item.ResetsAt != "" {
			at, _ := time.Parse(time.RFC3339, item.ResetsAt)
			record.ResetsAt = &at
		}
		if item.HostID == "" {
			local[item.Runtime] = record
		} else {
			remote[item.HostID] = append(remote[item.HostID], record)
		}
	}
	h.service.healthRecords = &healthStub{records: local}
	if len(setup.Machines) > 0 {
		stub := &machineHealthStub{
			machineStub: &machineStub{workerStub: h.workers, names: map[string]string{}, runtimes: map[string][]string{}, offline: map[string]bool{}},
			records:     remote,
		}
		for _, machine := range setup.Machines {
			stub.names[machine.HostID] = machine.Name
			stub.runtimes[machine.HostID] = machine.Runtimes
			stub.offline[machine.HostID] = machine.Offline
		}
		h.service.workers = stub
	}

	h.store.mu.Lock()
	defer h.store.mu.Unlock()
	agent := h.store.agents[h.agent.ID]
	if setup.NoRosterWorkers {
		agent.Workers = nil
	}
	if len(setup.AutoWorkers) > 0 || len(setup.Machines) > 0 {
		router := h.store.local[agent.RouterAgentID]
		if router.WorkDir == "" {
			router.WorkDir = t.TempDir()
		}
		h.store.local[agent.RouterAgentID] = router
		// A git repository, as code usually is, so each Ticket gets a
		// worktree of its own and races can run.
		agent.AutoWorkers, agent.AutoWorkerDir = true, newRepo(t)
		agent.AutoWorkerApprovalMode = core.ApprovalModeYolo
		agent.WorkerRuntimes = setup.AutoWorkers
	}
	for _, machine := range setup.Machines {
		agent.WorkerMachines = append(agent.WorkerMachines, core.SuperAgentMachine{HostID: machine.HostID, Dir: machine.Dir, Capabilities: machine.Capabilities})
	}
	if setup.MaxConcurrency > 0 {
		agent.MaxConcurrency = setup.MaxConcurrency
	}
	if setup.PlanApproval != "" {
		agent.PlanApproval = setup.PlanApproval
	}
	if setup.OperatorRules != "" {
		agent.RouterPrompt = setup.OperatorRules
	}
	h.store.agents[agent.ID] = agent
	h.agent = agent
}

var eventKindPattern = regexp.MustCompile(`"kind": "([a-z_]+)"`)

// promptKind is the kind of the event a router prompt is about; "" for a
// person's message and for a chat brief.
func promptKind(prompt string) string {
	at := strings.LastIndex(prompt, "\nEVENT ")
	if at < 0 {
		return ""
	}
	if match := eventKindPattern.FindStringSubmatch(prompt[at:]); match != nil {
		return match[1]
	}
	return ""
}

// settleWithin is settle without failing the test when the brain keeps the
// service busy, as a live model may.
func settleWithin(h *harness, limit time.Duration) {
	deadline := time.Now().Add(limit)
	for time.Now().Before(deadline) {
		h.service.Pass(context.Background())
		h.service.mu.Lock()
		idle := len(h.service.running) == 0 && len(h.service.evaluating) == 0
		h.service.mu.Unlock()
		pending, _ := h.store.ListPendingSuperAgentTriggers(context.Background(), 10)
		queued, _ := h.store.ListSuperAgentTicketsByStatus(context.Background(), core.SuperAgentTicketQueued)
		if idle && len(pending) == 0 && len(queued) == 0 {
			return
		}
		// A refused answer is retried after a delay on the harness's clock.
		if idle && h.onlyDelayed(pending, queued) {
			h.advance(retryDelay + time.Second)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// askEvalModel runs the model command with the prompt on its standard input.
func askEvalModel(command, dir, prompt string) (evalModelOutput, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	run := exec.CommandContext(ctx, "sh", "-c", command)
	run.Dir = dir
	// TestMain points HOME at a scratch directory; the model command needs
	// the user's own, where its login lives.
	if account, err := user.Current(); err == nil && account.HomeDir != "" {
		run.Env = append(os.Environ(), "HOME="+account.HomeDir)
	}
	run.Stdin = strings.NewReader(prompt)
	var stderr bytes.Buffer
	run.Stderr = &stderr
	output, err := run.Output()
	if err != nil {
		parsed, _ := parseEvalModelOutput(output)
		return parsed, fmt.Errorf("%v: %s", err, oneLine(stderr.String()+" "+string(output), 300))
	}
	return parseEvalModelOutput(output)
}
