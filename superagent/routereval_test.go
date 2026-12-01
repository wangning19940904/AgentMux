//go:build routereval

package superagent

// Scenario evals of the router. Each scenario in testdata/routereval replays a
// fixed sequence of events through the real Service, with its stores, workers
// and replies stubbed, and scores what the router answers at each turn: which
// actions it takes, whether it replies, who it names. It runs on demand, never
// in make check:
//
//	go test -tags routereval ./superagent -run TestRouterScenarios -v
//
// By default each turn's answer is the scenario's recorded one, which checks
// the harness and the scenarios themselves. With ROUTER_EVAL_CMD set, the
// router is a real model instead: the command is run with sh -c, the prompt on
// its standard input, and its standard output is the answer, for example
//
//	ROUTER_EVAL_CMD='claude -p' go test -tags routereval ./superagent -run TestRouterScenarios -v
//
// A live run reports scores and fails nothing unless ROUTER_EVAL_MIN (0 to 1)
// is set; ROUTER_EVAL_REPORT names a JSON file to write the scores to. See
// testdata/routereval/README.md for adding scenarios.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/wangning19940904/AgentMux/core"
)

type evalScenario struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	// Memory seeds the agent's memory/ files, by name.
	Memory map[string]string `json:"memory"`
	// Events are a person's messages, ingested one after another.
	Events []evalEvent `json:"events"`
	// WorkerReports are what the workers answer, in the order their turns
	// start; a turn past the end answers "done".
	WorkerReports []string `json:"worker_reports"`
	// Turns are the router's turns in order: what kind of event each one
	// answers, its recorded answer and what is expected of it.
	Turns []evalTurn `json:"turns"`
	// ExpectFail marks a scenario whose recorded answers are wrong on
	// purpose, to show the scoring catches them.
	ExpectFail bool `json:"expect_fail"`
}

type evalEvent struct {
	Actor  string `json:"actor"`
	Thread string `json:"thread"`
	Text   string `json:"text"`
}

type evalTurn struct {
	// Kind is the event kind the turn answers: "" for a person's message,
	// or ticket_update, worker_ask, ...
	Kind     string     `json:"kind"`
	Recorded string     `json:"recorded"`
	Expect   evalExpect `json:"expect"`
}

type evalRange struct {
	Min *int `json:"min"`
	Max *int `json:"max"`
}

type evalExpect struct {
	// Counts of actions by name, such as {"accept": {"min": 2}}.
	Actions map[string]evalRange `json:"actions"`
	// Reply is "empty" or "nonempty".
	Reply string `json:"reply"`
	// Mentions must each appear, ignoring case, in the reply or a post.
	Mentions []string `json:"mentions"`
	// Avoid must not appear in the reply or a post.
	Avoid []string `json:"avoid"`
	// NoDependencies: no accept depends on another.
	NoDependencies bool `json:"no_dependencies"`
	// Carried: AgentMux's checks accept the decision (it parses and passes
	// preflight). On by default.
	Carried *bool `json:"carried"`
}

type evalCheck struct {
	Turn   int    `json:"turn"`
	Check  string `json:"check"`
	Passed bool   `json:"passed"`
	Detail string `json:"detail,omitempty"`
}

type evalResult struct {
	Scenario string      `json:"scenario"`
	Score    float64     `json:"score"`
	Checks   []evalCheck `json:"checks"`
}

var eventKindPattern = regexp.MustCompile(`"kind": "([a-z_]+)"`)

// promptKind is the kind of the event a router prompt is about.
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

func TestRouterScenarios(t *testing.T) {
	paths, err := filepath.Glob(filepath.Join("testdata", "routereval", "*.json"))
	if err != nil || len(paths) == 0 {
		t.Fatalf("no scenarios: %v", err)
	}
	sort.Strings(paths)
	live := strings.TrimSpace(os.Getenv("ROUTER_EVAL_CMD"))
	var results []evalResult
	for _, path := range paths {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var scenario evalScenario
		if err := json.Unmarshal(data, &scenario); err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		if live != "" && scenario.ExpectFail {
			continue
		}
		t.Run(scenario.Name, func(t *testing.T) {
			result := runScenario(t, scenario, live)
			results = append(results, result)
			for _, check := range result.Checks {
				mark := "ok  "
				if !check.Passed {
					mark = "FAIL"
				}
				t.Logf("%s turn %d %s %s", mark, check.Turn, check.Check, check.Detail)
			}
			t.Logf("score %.2f", result.Score)
			switch {
			case live == "" && scenario.ExpectFail && result.Score == 1:
				t.Errorf("the recorded answers are wrong on purpose, but every check passed")
			case live == "" && !scenario.ExpectFail && result.Score < 1:
				t.Errorf("the recorded answers fail their own checks")
			case live != "":
				if minimum, err := strconv.ParseFloat(os.Getenv("ROUTER_EVAL_MIN"), 64); err == nil && result.Score < minimum {
					t.Errorf("score %.2f is under %.2f", result.Score, minimum)
				}
			}
		})
	}
	if report := os.Getenv("ROUTER_EVAL_REPORT"); report != "" {
		data, _ := json.MarshalIndent(results, "", "  ")
		if err := os.WriteFile(report, data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// runScenario replays a scenario and scores the router's turns.
func runScenario(t *testing.T, scenario evalScenario, live string) evalResult {
	h := newHarness(t)
	home, err := h.service.ensureHome(h.agent.ID)
	if err != nil {
		t.Fatal(err)
	}
	for name, text := range scenario.Memory {
		if err := os.WriteFile(filepath.Join(home, memoryDirName, filepath.Base(name)), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var mu sync.Mutex
	workerTurns := 0
	h.workers.run = func(context.Context, workerCall) (string, error) {
		mu.Lock()
		defer mu.Unlock()
		workerTurns++
		if workerTurns <= len(scenario.WorkerReports) {
			return scenario.WorkerReports[workerTurns-1], nil
		}
		return "done", nil
	}
	type seen struct {
		kind, prompt, answer string
	}
	var turns []seen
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
	answer := func(req core.InvocationRequest) (string, error) {
		mu.Lock()
		index := len(turns)
		mu.Unlock()
		text := ""
		switch {
		case live != "":
			text = liveAnswer(t, live, req.Input)
		case index < len(scenario.Turns):
			text = ticketRefs(scenario.Turns[index].Recorded)
		}
		mu.Lock()
		turns = append(turns, seen{kind: promptKind(req.Input), prompt: req.Input, answer: text})
		mu.Unlock()
		return text, nil
	}
	h.router.answer, h.router.updates = answer, answer
	for _, event := range scenario.Events {
		h.ingest(firstNonEmpty(event.Actor, "alice"), firstNonEmpty(event.Thread, "github:o/r#1"), event.Text, true)
		settleWithin(h, time.Minute)
	}
	settleWithin(h, time.Minute)

	result := evalResult{Scenario: scenario.Name}
	for index, spec := range scenario.Turns {
		number := index + 1
		if index >= len(turns) {
			result.Checks = append(result.Checks, evalCheck{Turn: number, Check: "happened", Detail: "the router was never asked this turn"})
			continue
		}
		got := turns[index]
		refused := ""
		if index+1 < len(turns) {
			if _, after, found := strings.Cut(turns[index+1].prompt, "Your previous answer to it was not carried out: "); found {
				refused, _, _ = strings.Cut(after, ". Nothing happened")
			}
		}
		result.Checks = append(result.Checks, scoreTurn(number, spec, got.kind, got.answer, refused)...)
	}
	passed := 0
	for _, check := range result.Checks {
		if check.Passed {
			passed++
		}
	}
	if len(result.Checks) > 0 {
		result.Score = float64(passed) / float64(len(result.Checks))
	}
	return result
}

// settleWithin is settle without failing the test when the router keeps the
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

// scoreTurn checks one router answer against what the scenario expects.
// refused is why AgentMux did not carry the answer out, as the router's next
// prompt tells it, or "".
func scoreTurn(number int, spec evalTurn, kind, answer, refused string) []evalCheck {
	var checks []evalCheck
	add := func(name string, passed bool, detail string) {
		checks = append(checks, evalCheck{Turn: number, Check: name, Passed: passed, Detail: detail})
	}
	add("kind", kind == spec.Kind, fmt.Sprintf("answered %q, expected %q", kind, spec.Kind))
	decision, err := parseRouterDecision(answer)
	if spec.Expect.Carried == nil || *spec.Expect.Carried {
		detail := refused
		if err != nil {
			detail = err.Error()
		}
		add("carried", err == nil && refused == "", detail)
	}
	counts := map[string]int{}
	words := decision.Reply
	dependent := false
	for _, action := range decision.Actions {
		counts[action.Action]++
		if action.Action == actionPost {
			words += "\n" + action.Text
		}
		if action.Action == actionAccept && len(action.DependsOn) > 0 {
			dependent = true
		}
	}
	names := make([]string, 0, len(spec.Expect.Actions))
	for name := range spec.Expect.Actions {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		bounds := spec.Expect.Actions[name]
		ok := (bounds.Min == nil || counts[name] >= *bounds.Min) && (bounds.Max == nil || counts[name] <= *bounds.Max)
		add("actions:"+name, ok, fmt.Sprintf("%d %s actions", counts[name], name))
	}
	switch spec.Expect.Reply {
	case "empty":
		add("reply empty", strings.TrimSpace(decision.Reply) == "", oneLine(decision.Reply, 120))
	case "nonempty":
		add("reply given", strings.TrimSpace(decision.Reply) != "", "")
	}
	lower := strings.ToLower(words)
	for _, word := range spec.Expect.Mentions {
		add("mentions "+word, strings.Contains(lower, strings.ToLower(word)), oneLine(words, 120))
	}
	for _, word := range spec.Expect.Avoid {
		add("avoids "+word, !strings.Contains(lower, strings.ToLower(word)), "")
	}
	if spec.Expect.NoDependencies {
		add("independent", !dependent, "")
	}
	return checks
}

// liveAnswer asks a real model through ROUTER_EVAL_CMD.
func liveAnswer(t *testing.T, command, prompt string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	run := exec.CommandContext(ctx, "sh", "-c", command)
	run.Stdin = strings.NewReader(prompt)
	var stderr bytes.Buffer
	run.Stderr = &stderr
	output, err := run.Output()
	if err != nil {
		t.Logf("ROUTER_EVAL_CMD failed: %v: %s", err, oneLine(stderr.String(), 300))
	}
	return string(output)
}
