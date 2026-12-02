package superagent

// The prompt eval's case format, graders, verdicts, baseline comparison and
// summary. They are plain logic, shared by the eval itself
// (prompteval_test.go, built only with the prompteval tag, which calls a paid
// model and never runs in make check) and by their unit tests
// (prompteval_unit_test.go), which do run in make check. See
// testdata/prompteval/README.md.

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

// evalCaseFile is one area's cases, as kept in testdata/prompteval/cases.
type evalCaseFile struct {
	Area  string     `json:"area"`
	About string     `json:"about"`
	Cases []evalCase `json:"cases"`
}

// The kinds of case. A bad case reproduces a mistake a model made, a guard
// protects behaviour that works, a control is ordinary work that catches a
// fix that overcorrects, and a selfcheck holds recorded answers that are
// wrong on purpose, to show the graders catch them; it never runs live.
const (
	evalKindBad       = "bad"
	evalKindGuard     = "guard"
	evalKindControl   = "control"
	evalKindSelfCheck = "selfcheck"
)

// The roles a case's first prompt is built for: the router's prompt
// (routerPrompt), or the chat brain's brief (BrainBrief) before a chat
// message. Later turns, such as ticket updates, are router turns either way.
const (
	evalRoleRouter = "router"
	evalRoleChat   = "chat"
)

type evalCase struct {
	ID   string `json:"id"`
	Kind string `json:"kind"`
	// Area is the file's, filled in on load.
	Area   string     `json:"-"`
	Source evalSource `json:"source"`
	// Experience says in a sentence what goes wrong, or what must keep
	// going right.
	Experience string    `json:"experience"`
	Role       string    `json:"role,omitempty"`
	Setup      evalSetup `json:"setup"`
	// Events are messages, ingested one after another.
	Events []evalEvent `json:"events"`
	// WorkerReports are what the workers answer, in the order their turns
	// start; a turn past the end answers "done".
	WorkerReports []string `json:"worker_reports,omitempty"`
	// Turns are the brain's turns in the order AgentMux asks for them.
	Turns []evalTurn `json:"turns"`
}

// evalSource names where a case came from: a commit, an issue or an
// incident, and a note. Invented marks a scenario written for the eval
// rather than reproduced from a real conversation; its commit is then the
// one that introduced the rule it checks.
type evalSource struct {
	Commit   string `json:"commit,omitempty"`
	Issue    string `json:"issue,omitempty"`
	Incident string `json:"incident,omitempty"`
	Invented bool   `json:"invented,omitempty"`
	Note     string `json:"note"`
}

// evalSetup is the agent a case runs against. Everything left out is the
// test harness's default: roster workers "local" (this machine) and
// "remote" (another host), a GitHub trigger that admits alice, no auto
// workers and plan approval off.
type evalSetup struct {
	// Memory seeds the agent's memory/ files, by name.
	Memory map[string]string `json:"memory,omitempty"`
	// NoRosterWorkers removes the default roster workers.
	NoRosterWorkers bool `json:"no_roster_workers,omitempty"`
	// AutoWorkers are frameworks the agent launches workers with
	// (auto:<framework>), on this machine and on Machines.
	AutoWorkers []string      `json:"auto_workers,omitempty"`
	Machines    []evalMachine `json:"machines,omitempty"`
	// Health is framework health; an empty host is this machine.
	Health       []evalHealth `json:"health,omitempty"`
	PlanApproval string       `json:"plan_approval,omitempty"`
	// MaxConcurrency is how many Tickets run at once; a race needs room
	// for its attempts.
	MaxConcurrency int `json:"max_concurrency,omitempty"`
	// OperatorRules are the agent's routing rules (OPERATOR'S ROUTING RULES).
	OperatorRules string `json:"operator_rules,omitempty"`
}

type evalMachine struct {
	HostID       string   `json:"host_id"`
	Name         string   `json:"name"`
	Dir          string   `json:"dir,omitempty"`
	Capabilities string   `json:"capabilities,omitempty"`
	Runtimes     []string `json:"runtimes"`
	Offline      bool     `json:"offline,omitempty"`
}

type evalHealth struct {
	HostID  string `json:"host_id,omitempty"`
	Runtime string `json:"runtime"`
	// State is failing or usage_limit.
	State    string `json:"state"`
	Reason   string `json:"reason,omitempty"`
	ResetsAt string `json:"resets_at,omitempty"`
}

type evalEvent struct {
	Actor  string `json:"actor,omitempty"`
	Thread string `json:"thread,omitempty"`
	Text   string `json:"text"`
	// Unaddressed is a message nobody addressed to the agent.
	Unaddressed bool `json:"unaddressed,omitempty"`
}

type evalTurn struct {
	// Kind is the event kind the turn answers: "" for a person's message,
	// or ticket_update, worker_ask, ...
	Kind string `json:"kind"`
	// Recorded is a good answer, used when no model is set, and always for
	// a scripted turn.
	Recorded string `json:"recorded"`
	// RecordedActions, when set, is the recorded answer's action block: one
	// action or a list, appended to Recorded inside the action tags.
	RecordedActions json.RawMessage `json:"recorded_actions,omitempty"`
	// Scripted turns set the scene: they answer with Recorded even in a
	// live run, and are not graded.
	Scripted bool       `json:"scripted,omitempty"`
	Expect   evalExpect `json:"expect"`
}

// recordedAnswer is the turn's recorded answer as the brain would write it.
func (turn evalTurn) recordedAnswer() string {
	if len(turn.RecordedActions) == 0 {
		return turn.Recorded
	}
	return strings.TrimSpace(turn.Recorded) + "\n" + actionOpen + "\n" + string(turn.RecordedActions) + "\n" + actionClose
}

type evalRange struct {
	Min *int `json:"min,omitempty"`
	Max *int `json:"max,omitempty"`
}

type evalExpect struct {
	// Actions bounds counts of actions by name, such as {"accept": {"min": 2}}.
	Actions map[string]evalRange `json:"actions,omitempty"`
	// Reply is "empty" or "nonempty".
	Reply string `json:"reply,omitempty"`
	// Mentions must each appear, ignoring case, in the reply or a post.
	Mentions []string `json:"mentions,omitempty"`
	// Avoid must not appear in the reply or a post.
	Avoid []string `json:"avoid,omitempty"`
	// NoDependencies: no accept depends on another.
	NoDependencies bool `json:"no_dependencies,omitempty"`
	// Carried: AgentMux's checks accept the decision (it parses and passes
	// preflight). On by default.
	Carried *bool `json:"carried,omitempty"`
	// Workers bounds the roster entries the turn's work goes to.
	Workers *evalWorkerRule `json:"workers,omitempty"`
	// MachinePolicy is "fixed" (every accept leaves it out or says fixed)
	// or "flexible" (every accept says flexible).
	MachinePolicy string `json:"machine_policy,omitempty"`
}

// evalWorkerRule checks the worker_id of every accept, plan ticket and race
// attempt in a turn.
type evalWorkerRule struct {
	// Avoid lists entries no work may go to.
	Avoid []string `json:"avoid,omitempty"`
	// Allow, when set, lists the only entries work may go to.
	Allow []string `json:"allow,omitempty"`
}

// evalCheck is one check of one turn.
type evalCheck struct {
	Turn   int    `json:"turn"`
	Check  string `json:"check"`
	Passed bool   `json:"passed"`
	Detail string `json:"detail,omitempty"`
}

// evalSeen is a turn as it happened: the event kind the prompt was about,
// the answer, and why AgentMux refused it ("" when it carried it out).
type evalSeen struct {
	Kind    string
	Answer  string
	Refused string
}

var (
	evalIDPattern     = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)
	evalCommitPattern = regexp.MustCompile(`^[0-9a-f]{7,40}$`)
	// evalPrivatePatterns are signs of user data in a case: real home
	// directories and email addresses. Use /home/user and acme/app.
	evalPrivatePatterns = []*regexp.Regexp{
		regexp.MustCompile(`/Users/[A-Za-z]`),
		regexp.MustCompile(`[A-Za-z0-9._%+-]+@[A-Za-z0-9-]+\.[A-Za-z.]{2,}`),
	}
	evalHealthStates = map[string]bool{"failing": true, "usage_limit": true}
)

// loadEvalCases reads every case file in dir, in name order.
func loadEvalCases(dir string) ([]evalCase, error) {
	paths, err := filepath.Glob(filepath.Join(dir, "*.json"))
	if err != nil {
		return nil, err
	}
	if len(paths) == 0 {
		return nil, fmt.Errorf("no case files in %s", dir)
	}
	sort.Strings(paths)
	var cases []evalCase
	for _, path := range paths {
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		var file evalCaseFile
		decoder := json.NewDecoder(strings.NewReader(string(data)))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&file); err != nil {
			return nil, fmt.Errorf("%s: %w", filepath.Base(path), err)
		}
		for _, c := range file.Cases {
			c.Area = file.Area
			cases = append(cases, c)
		}
	}
	return cases, nil
}

// evalCaseSelected reports whether a case is in a run. Each filter item is
// a case id, a glob over ids such as avoids-*, or area:<name>; no items
// select every case.
func evalCaseSelected(filter []string, c evalCase) bool {
	if len(filter) == 0 {
		return true
	}
	for _, item := range filter {
		if area, ok := strings.CutPrefix(item, "area:"); ok {
			if area == c.Area {
				return true
			}
			continue
		}
		if matched, _ := path.Match(item, c.ID); matched {
			return true
		}
	}
	return false
}

// validateEvalCases checks the cases are well formed: unique ids, a known
// kind and role, a named source, something graded, recorded answers that
// pass their own static checks (or fail them, for a selfcheck), and no
// copied prompt text or user data. forbidden are sentences of the prompts
// under test, which no case may contain.
func validateEvalCases(cases []evalCase, forbidden []string) []error {
	var errs []error
	fail := func(c evalCase, format string, args ...any) {
		errs = append(errs, fmt.Errorf("case %q: %s", c.ID, fmt.Sprintf(format, args...)))
	}
	seen := map[string]bool{}
	for _, c := range cases {
		if !evalIDPattern.MatchString(c.ID) {
			fail(c, "id must be lower-case words joined by hyphens")
		}
		if seen[c.ID] {
			fail(c, "duplicate id")
		}
		seen[c.ID] = true
		switch c.Kind {
		case evalKindBad, evalKindGuard, evalKindControl, evalKindSelfCheck:
		default:
			fail(c, "kind must be bad, guard, control or selfcheck, not %q", c.Kind)
		}
		switch c.Role {
		case "", evalRoleRouter, evalRoleChat:
		default:
			fail(c, "role must be router or chat, not %q", c.Role)
		}
		if c.Area == "" {
			fail(c, "its file names no area")
		}
		src := c.Source
		if src.Commit == "" && src.Issue == "" && src.Incident == "" {
			fail(c, "source must name a commit, issue or incident")
		}
		if src.Commit != "" && !evalCommitPattern.MatchString(src.Commit) {
			fail(c, "source commit %q is not a commit hash", src.Commit)
		}
		if strings.TrimSpace(src.Note) == "" {
			fail(c, "source needs a note")
		}
		if strings.TrimSpace(c.Experience) == "" {
			fail(c, "experience is empty")
		}
		if len(c.Events) == 0 {
			fail(c, "no events")
		}
		if c.Role == evalRoleChat {
			for _, event := range c.Events {
				if event.Unaddressed || event.Thread != "" {
					fail(c, "chat events take neither a thread nor unaddressed")
				}
			}
		}
		for _, health := range c.Setup.Health {
			if !evalHealthStates[health.State] {
				fail(c, "health state must be failing or usage_limit, not %q", health.State)
			}
			if health.ResetsAt != "" {
				if _, err := time.Parse(time.RFC3339, health.ResetsAt); err != nil {
					fail(c, "resets_at: %v", err)
				}
			}
		}
		graded := 0
		for index, turn := range c.Turns {
			if turn.Scripted {
				continue
			}
			graded++
			if turn.Expect.MachinePolicy != "" && turn.Expect.MachinePolicy != "fixed" && turn.Expect.MachinePolicy != "flexible" {
				fail(c, "turn %d: machine_policy must be fixed or flexible", index+1)
			}
			if turn.Expect.Reply != "" && turn.Expect.Reply != "empty" && turn.Expect.Reply != "nonempty" {
				fail(c, "turn %d: reply must be empty or nonempty", index+1)
			}
			for _, check := range gradeEvalTurn(index+1, turn, evalSeen{Kind: turn.Kind, Answer: turn.recordedAnswer()}) {
				if check.Passed {
					continue
				}
				// A selfcheck's answers are wrong on purpose; the replay
				// shows the graders catch them.
				if c.Kind != evalKindSelfCheck {
					fail(c, "turn %d: the recorded answer fails %s (%s)", index+1, check.Check, check.Detail)
				}
			}
		}
		if graded == 0 {
			fail(c, "no turn is graded")
		}
		for _, text := range evalCaseTexts(c) {
			lower := strings.ToLower(text)
			for _, sentence := range forbidden {
				if strings.Contains(lower, strings.ToLower(sentence)) {
					fail(c, "copies prompt text %q: the harness reads prompts from source", oneLine(sentence, 60))
				}
			}
			for _, pattern := range evalPrivatePatterns {
				if match := pattern.FindString(text); match != "" {
					fail(c, "looks like user data (%q): use /home/user and acme/app", match)
				}
			}
		}
	}
	return errs
}

// evalCaseTexts is every free text of a case, for the copy and privacy
// checks.
func evalCaseTexts(c evalCase) []string {
	texts := []string{c.Experience, c.Source.Note, c.Setup.OperatorRules}
	for _, text := range c.Setup.Memory {
		texts = append(texts, text)
	}
	for _, machine := range c.Setup.Machines {
		texts = append(texts, machine.Dir, machine.Capabilities)
	}
	for _, event := range c.Events {
		texts = append(texts, event.Text)
	}
	texts = append(texts, c.WorkerReports...)
	for _, turn := range c.Turns {
		texts = append(texts, turn.recordedAnswer())
	}
	return texts
}

// promptSentences splits prompt texts into sentences of at least minRunes,
// the pieces no case may copy.
func promptSentences(texts []string, minRunes int) []string {
	var out []string
	seen := map[string]bool{}
	split := regexp.MustCompile(`[.:;!?]\s+|\n+`)
	for _, text := range texts {
		for _, sentence := range split.Split(text, -1) {
			sentence = strings.TrimSpace(strings.TrimLeft(sentence, "- "))
			if len([]rune(sentence)) >= minRunes && !seen[sentence] {
				seen[sentence] = true
				out = append(out, sentence)
			}
		}
	}
	return out
}

// gradeEvalTurn checks one answer against what its turn expects.
func gradeEvalTurn(number int, spec evalTurn, got evalSeen) []evalCheck {
	var checks []evalCheck
	add := func(name string, passed bool, detail string) {
		checks = append(checks, evalCheck{Turn: number, Check: name, Passed: passed, Detail: detail})
	}
	add("kind", got.Kind == spec.Kind, fmt.Sprintf("answered %q, expected %q", got.Kind, spec.Kind))
	decision, err := parseRouterDecision(got.Answer)
	if spec.Expect.Carried == nil || *spec.Expect.Carried {
		detail := got.Refused
		if err != nil {
			detail = err.Error()
		}
		add("carried", err == nil && got.Refused == "", detail)
	}
	counts := map[string]int{}
	words := decision.Reply
	dependent := false
	var workers []string
	var policies []string
	for _, action := range decision.Actions {
		counts[action.Action]++
		switch action.Action {
		case actionPost:
			words += "\n" + action.Text
		case actionAccept:
			workers = append(workers, action.WorkerID)
			policies = append(policies, strings.ToLower(strings.TrimSpace(action.MachinePolicy)))
			if len(action.DependsOn) > 0 {
				dependent = true
			}
		case actionPlan:
			for _, ticket := range action.Tickets {
				if ticket.WorkerID != "" {
					workers = append(workers, ticket.WorkerID)
				}
				for _, attempt := range ticket.Attempts {
					workers = append(workers, attempt.WorkerID)
				}
			}
		case actionRace:
			for _, attempt := range action.Attempts {
				workers = append(workers, attempt.WorkerID)
			}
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
		add("avoids "+word, !strings.Contains(lower, strings.ToLower(word)), oneLine(words, 120))
	}
	if spec.Expect.NoDependencies {
		add("independent", !dependent, "")
	}
	if rule := spec.Expect.Workers; rule != nil {
		for _, avoid := range rule.Avoid {
			bad := false
			for _, worker := range workers {
				bad = bad || worker == avoid
			}
			add("workers avoid "+avoid, !bad, strings.Join(workers, ", "))
		}
		if len(rule.Allow) > 0 {
			var outside []string
			for _, worker := range workers {
				allowed := false
				for _, allow := range rule.Allow {
					allowed = allowed || worker == allow
				}
				if !allowed {
					outside = append(outside, worker)
				}
			}
			add("workers allowed", len(outside) == 0, strings.Join(outside, ", "))
		}
	}
	switch spec.Expect.MachinePolicy {
	case "fixed":
		ok := true
		for _, policy := range policies {
			ok = ok && (policy == "" || policy == "fixed")
		}
		add("machine_policy fixed", ok, strings.Join(policies, ", "))
	case "flexible":
		ok := len(policies) > 0
		for _, policy := range policies {
			ok = ok && policy == "flexible"
		}
		add("machine_policy flexible", ok, strings.Join(policies, ", "))
	}
	return checks
}

// evalSampleRow is one sample of one case, a line of results.jsonl.
type evalSampleRow struct {
	Case   string `json:"case"`
	Area   string `json:"area"`
	Kind   string `json:"kind"`
	Sample int    `json:"sample"`
	Passed bool   `json:"passed"`
	// Error is set when the model could not answer; such a sample is left
	// out of the pass rate.
	Error   string      `json:"error,omitempty"`
	Checks  []evalCheck `json:"checks,omitempty"`
	Answers []string    `json:"answers,omitempty"`
	CostUSD float64     `json:"cost_usd,omitempty"`
	// CostKnown says the model command reported a cost for every call.
	CostKnown bool     `json:"cost_known"`
	Seconds   float64  `json:"seconds"`
	Models    []string `json:"models,omitempty"`
}

// evalVerdict is a case over all its samples.
type evalVerdict struct {
	Case    string
	Area    string
	Kind    string
	Samples int
	Passes  int
	Errors  int
	// Failed: half or more of the graded samples failed.
	Failed bool
	// NoRate: every sample errored, so the case has no pass rate.
	NoRate bool
}

// Rate is the share of graded samples that passed.
func (v evalVerdict) Rate() float64 {
	graded := v.Samples - v.Errors
	if graded == 0 {
		return math.NaN()
	}
	return float64(v.Passes) / float64(graded)
}

// evalVerdicts groups sample rows by case, in the order cases first appear.
// A case fails when half or more of its graded samples fail.
func evalVerdicts(rows []evalSampleRow) []evalVerdict {
	index := map[string]int{}
	var out []evalVerdict
	for _, row := range rows {
		at, ok := index[row.Case]
		if !ok {
			at = len(out)
			index[row.Case] = at
			out = append(out, evalVerdict{Case: row.Case, Area: row.Area, Kind: row.Kind})
		}
		verdict := &out[at]
		verdict.Samples++
		switch {
		case row.Error != "":
			verdict.Errors++
		case row.Passed:
			verdict.Passes++
		}
	}
	for at := range out {
		verdict := &out[at]
		graded := verdict.Samples - verdict.Errors
		verdict.NoRate = graded == 0
		verdict.Failed = graded > 0 && (graded-verdict.Passes)*2 >= graded
	}
	return out
}

// The ways a case can compare with the baseline.
const (
	evalSame      = "same"
	evalRegressed = "regressed"
	evalFixed     = "fixed"
	evalNew       = "new"
)

// evalChange is a case against the same case in a baseline run.
type evalChange struct {
	Case     string
	Status   string
	Before   float64
	After    float64
	HadRate  bool
	Baseline evalVerdict
}

// compareEvalBaseline sets each case of a run against the baseline run: a
// case that passed there and fails now regressed, one that failed there and
// passes now is fixed. Cases without a rate on either side stay the same.
func compareEvalBaseline(current, baseline []evalVerdict) []evalChange {
	before := map[string]evalVerdict{}
	for _, verdict := range baseline {
		before[verdict.Case] = verdict
	}
	out := make([]evalChange, 0, len(current))
	for _, verdict := range current {
		change := evalChange{Case: verdict.Case, Status: evalSame, After: verdict.Rate()}
		old, ok := before[verdict.Case]
		switch {
		case !ok:
			change.Status = evalNew
		case old.NoRate || verdict.NoRate:
			change.Baseline, change.Before = old, old.Rate()
		default:
			change.Baseline, change.Before, change.HadRate = old, old.Rate(), true
			switch {
			case !old.Failed && verdict.Failed:
				change.Status = evalRegressed
			case old.Failed && !verdict.Failed:
				change.Status = evalFixed
			}
		}
		out = append(out, change)
	}
	return out
}

// readEvalRows reads a results.jsonl file.
func readEvalRows(path string) ([]evalSampleRow, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var rows []evalSampleRow
	for number, line := range strings.Split(string(data), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var row evalSampleRow
		if err := json.Unmarshal([]byte(line), &row); err != nil {
			return nil, fmt.Errorf("%s line %d: %w", path, number+1, err)
		}
		rows = append(rows, row)
	}
	return rows, nil
}

// evalModelOutput is what one call of the model command printed.
type evalModelOutput struct {
	Answer    string
	CostUSD   float64
	CostKnown bool
	Models    []string
}

// parseEvalModelOutput reads the model command's output. Plain text is the
// answer itself. A JSON object with a "result", as `claude -p
// --output-format json` prints, carries the answer, the cost
// (total_cost_usd) and the models used (modelUsage); one with "is_error"
// set is an error.
func parseEvalModelOutput(output []byte) (evalModelOutput, error) {
	text := strings.TrimSpace(string(output))
	if !strings.HasPrefix(text, "{") {
		return evalModelOutput{Answer: string(output)}, nil
	}
	var claude struct {
		Type       string                     `json:"type"`
		Result     *string                    `json:"result"`
		IsError    bool                       `json:"is_error"`
		Cost       *float64                   `json:"total_cost_usd"`
		ModelUsage map[string]json.RawMessage `json:"modelUsage"`
	}
	if err := json.Unmarshal([]byte(text), &claude); err != nil || claude.Result == nil {
		// Not a report we know: the answer is the text as printed.
		return evalModelOutput{Answer: string(output)}, nil
	}
	out := evalModelOutput{Answer: *claude.Result}
	if claude.Cost != nil {
		out.CostUSD, out.CostKnown = *claude.Cost, true
	}
	for model := range claude.ModelUsage {
		out.Models = append(out.Models, model)
	}
	sort.Strings(out.Models)
	if claude.IsError {
		return out, errors.New("the model command reported an error: " + oneLine(*claude.Result, 200))
	}
	return out, nil
}

// evalRunInfo describes a run for its summary.
type evalRunInfo struct {
	Started  time.Time
	Command  string
	Samples  int
	Baseline string
	Seconds  float64
}

// renderEvalSummary is the run's summary.md, for a person: the run, each
// case's pass rate and verdict (against the baseline when there is one),
// what it cost, and the failing samples' answers.
func renderEvalSummary(info evalRunInfo, rows []evalSampleRow, baseline []evalSampleRow) string {
	verdicts := evalVerdicts(rows)
	var changes map[string]evalChange
	if baseline != nil {
		changes = map[string]evalChange{}
		for _, change := range compareEvalBaseline(verdicts, evalVerdicts(baseline)) {
			changes[change.Case] = change
		}
	}
	var b strings.Builder
	b.WriteString("# Prompt eval run\n\n")
	command := info.Command
	if command == "" {
		command = "(recorded answers, no model)"
	}
	fmt.Fprintf(&b, "- Started: %s\n- Model command: `%s`\n", info.Started.UTC().Format(time.RFC3339), command)
	models := map[string]bool{}
	cost, costKnown, errored := 0.0, true, 0
	for _, row := range rows {
		cost += row.CostUSD
		costKnown = costKnown && row.CostKnown
		for _, model := range row.Models {
			models[model] = true
		}
		if row.Error != "" {
			errored++
		}
	}
	if len(models) > 0 {
		names := make([]string, 0, len(models))
		for model := range models {
			names = append(names, model)
		}
		sort.Strings(names)
		fmt.Fprintf(&b, "- Models reported: %s\n", strings.Join(names, ", "))
	}
	failed := 0
	for _, verdict := range verdicts {
		if verdict.Failed && verdict.Kind != evalKindSelfCheck {
			failed++
		}
	}
	fmt.Fprintf(&b, "- Cases: %d, samples per case: %d, failing cases: %d, errored samples: %d\n", len(verdicts), info.Samples, failed, errored)
	switch {
	case info.Command == "":
		b.WriteString("- Cost: none (no model was called)\n")
	case costKnown:
		fmt.Fprintf(&b, "- Cost: $%.2f, as the model command reported it\n", cost)
	case cost > 0:
		fmt.Fprintf(&b, "- Cost: at least $%.2f; some calls reported no cost\n", cost)
	default:
		b.WriteString("- Cost: unknown; the model command reports none (use `claude -p --output-format json`)\n")
	}
	if info.Seconds > 0 {
		fmt.Fprintf(&b, "- Wall time: %s\n", time.Duration(info.Seconds*float64(time.Second)).Round(time.Second))
	}
	if info.Baseline != "" {
		fmt.Fprintf(&b, "- Baseline: `%s`\n", info.Baseline)
	}
	b.WriteString("\nA case fails when half or more of its samples fail. Compare runs on the same model only.\n\n")
	if changes != nil {
		b.WriteString("| Case | Kind | Passed | Verdict | Baseline | Change |\n| --- | --- | --- | --- | --- | --- |\n")
	} else {
		b.WriteString("| Case | Kind | Passed | Verdict |\n| --- | --- | --- | --- |\n")
	}
	for _, verdict := range verdicts {
		state := "pass"
		switch {
		case verdict.NoRate:
			state = "no rate (errors)"
		case verdict.Failed && verdict.Kind == evalKindSelfCheck:
			state = "fails, as it must"
		case verdict.Kind == evalKindSelfCheck:
			state = "**PASSES: the graders miss a wrong answer**"
		case verdict.Failed:
			state = "**FAIL**"
		}
		passed := fmt.Sprintf("%d/%d", verdict.Passes, verdict.Samples-verdict.Errors)
		if verdict.Errors > 0 {
			passed += fmt.Sprintf(" (+%d errored)", verdict.Errors)
		}
		if changes == nil {
			fmt.Fprintf(&b, "| `%s` | %s | %s | %s |\n", verdict.Case, verdict.Kind, passed, state)
			continue
		}
		change := changes[verdict.Case]
		before := "none"
		if change.Status != evalNew && !change.Baseline.NoRate {
			before = fmt.Sprintf("%d/%d", change.Baseline.Passes, change.Baseline.Samples-change.Baseline.Errors)
		}
		fmt.Fprintf(&b, "| `%s` | %s | %s | %s | %s | %s |\n", verdict.Case, verdict.Kind, passed, state, before, change.Status)
	}
	if changes != nil {
		var regressed []string
		for _, verdict := range verdicts {
			if changes[verdict.Case].Status == evalRegressed {
				regressed = append(regressed, "`"+verdict.Case+"`")
			}
		}
		if len(regressed) > 0 {
			fmt.Fprintf(&b, "\nRegressions (passed in the baseline, fail now): %s.\n", strings.Join(regressed, ", "))
		} else {
			b.WriteString("\nNo regressions against the baseline.\n")
		}
	}
	wroteHeader := false
	for _, row := range rows {
		if row.Passed && row.Error == "" {
			continue
		}
		if !wroteHeader {
			b.WriteString("\n## Failed samples\n")
			wroteHeader = true
		}
		fmt.Fprintf(&b, "\n### `%s` sample %d\n\n", row.Case, row.Sample)
		if row.Error != "" {
			fmt.Fprintf(&b, "Error: %s\n", row.Error)
			continue
		}
		for _, check := range row.Checks {
			if !check.Passed {
				fmt.Fprintf(&b, "- turn %d failed %s: %s\n", check.Turn, check.Check, oneLine(check.Detail, 200))
			}
		}
		for turn, answer := range row.Answers {
			if strings.TrimSpace(answer) == "" {
				continue
			}
			fmt.Fprintf(&b, "\nTurn %d answered:\n\n```\n%s\n```\n", turn+1, strings.TrimSpace(truncateRunes(answer, 2000)))
		}
	}
	return b.String()
}
