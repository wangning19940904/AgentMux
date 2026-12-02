package superagent

// Unit tests of the prompt eval's graders and the shape of its cases. They
// call no model and run in make check; the eval itself is prompteval_test.go.

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// evalForbiddenSentences are the sentences of the text the eval tests, which
// no case may copy: the harness reads them from source.
func evalForbiddenSentences() []string {
	var texts []string
	for _, part := range PromptParts() {
		texts = append(texts, part.Text)
	}
	texts = append(texts, placementNote, statusNote, recentNote, profileNote, personaNote, autoWorkerGuidance)
	return promptSentences(texts, 40)
}

func TestPromptEvalCasesAreWellFormed(t *testing.T) {
	cases, err := loadEvalCases(filepath.Join("testdata", "prompteval", "cases"))
	if err != nil {
		t.Fatal(err)
	}
	for _, err := range validateEvalCases(cases, evalForbiddenSentences()) {
		t.Error(err)
	}
	kinds, areas := map[string]int{}, map[string]int{}
	for _, c := range cases {
		kinds[c.Kind]++
		if c.Kind != evalKindSelfCheck {
			areas[c.Area]++
		}
	}
	if kinds[evalKindControl] < 3 {
		t.Errorf("%d controls; keep at least 3, so a fix that overcorrects shows", kinds[evalKindControl])
	}
	if kinds[evalKindSelfCheck] == 0 {
		t.Error("no selfcheck case shows the graders catch a wrong answer")
	}
	for _, area := range []string{"actions", "placement"} {
		if areas[area] < 5 {
			t.Errorf("area %s has %d cases", area, areas[area])
		}
	}
}

func TestPromptSentencesFindCopiedPromptText(t *testing.T) {
	forbidden := evalForbiddenSentences()
	if len(forbidden) < 50 {
		t.Fatalf("only %d prompt sentences: the split is broken", len(forbidden))
	}
	copied := evalCase{
		ID: "copied", Kind: evalKindGuard, Area: "actions", Experience: "x",
		Source: evalSource{Commit: "abc1234", Note: "n"},
		Events: []evalEvent{{Text: "hello"}},
		Setup:  evalSetup{OperatorRules: "Remember: " + strings.SplitN(placementNote, ";", 2)[0] + "."},
		Turns:  []evalTurn{{Recorded: "ok", Expect: evalExpect{Carried: evalPtr(false)}}},
	}
	errs := validateEvalCases([]evalCase{copied}, forbidden)
	if len(errs) != 1 || !strings.Contains(errs[0].Error(), "copies prompt text") {
		t.Fatalf("errs = %v", errs)
	}
}

func TestValidateEvalCasesCatchesBadCases(t *testing.T) {
	good := evalCase{
		ID: "good-case", Kind: evalKindGuard, Area: "actions", Experience: "x",
		Source: evalSource{Commit: "abc1234", Note: "n"},
		Events: []evalEvent{{Text: "When do we deploy?"}},
		Turns:  []evalTurn{{Recorded: "Fridays.", Expect: evalExpect{Reply: "nonempty"}}},
	}
	if errs := validateEvalCases([]evalCase{good}, nil); len(errs) != 0 {
		t.Fatalf("a good case was refused: %v", errs)
	}
	for name, test := range map[string]struct {
		change func(*evalCase)
		want   string
	}{
		"no source":        {func(c *evalCase) { c.Source = evalSource{Note: "n"} }, "source must name"},
		"bad commit":       {func(c *evalCase) { c.Source.Commit = "HEAD" }, "not a commit hash"},
		"no note":          {func(c *evalCase) { c.Source.Note = "" }, "needs a note"},
		"bad id":           {func(c *evalCase) { c.ID = "Bad_ID" }, "id must be"},
		"bad kind":         {func(c *evalCase) { c.Kind = "nice" }, "kind must be"},
		"bad role":         {func(c *evalCase) { c.Role = "worker" }, "role must be"},
		"nothing graded":   {func(c *evalCase) { c.Turns[0].Scripted = true }, "no turn is graded"},
		"home directory":   {func(c *evalCase) { c.Events[0].Text = "look in /Users/someone/code" }, "user data"},
		"email address":    {func(c *evalCase) { c.WorkerReports = []string{"ask someone@example.com"} }, "user data"},
		"recorded fails":   {func(c *evalCase) { c.Turns[0].Recorded = "" }, "recorded answer fails reply given"},
		"bad health state": {func(c *evalCase) { c.Setup.Health = []evalHealth{{Runtime: "codex", State: "ok"}} }, "health state"},
		"bad resets_at": {func(c *evalCase) {
			c.Setup.Health = []evalHealth{{Runtime: "codex", State: "failing", ResetsAt: "soon"}}
		}, "resets_at"},
		"chat with thread":  {func(c *evalCase) { c.Role = evalRoleChat; c.Events[0].Thread = "github:acme/app#1" }, "chat events"},
		"bad policy expect": {func(c *evalCase) { c.Turns[0].Expect.MachinePolicy = "any" }, "machine_policy must be"},
	} {
		t.Run(name, func(t *testing.T) {
			c := good
			c.Turns = append([]evalTurn(nil), good.Turns...)
			c.Events = append([]evalEvent(nil), good.Events...)
			test.change(&c)
			errs := validateEvalCases([]evalCase{c}, nil)
			found := false
			for _, err := range errs {
				found = found || strings.Contains(err.Error(), test.want)
			}
			if !found {
				t.Fatalf("want an error with %q, got %v", test.want, errs)
			}
		})
	}
	if errs := validateEvalCases([]evalCase{good, good}, nil); len(errs) != 1 || !strings.Contains(errs[0].Error(), "duplicate id") {
		t.Fatalf("errs = %v", errs)
	}
	// A selfcheck's recorded answers may fail their checks: that is its point.
	selfcheck := good
	selfcheck.Kind = evalKindSelfCheck
	selfcheck.Turns = []evalTurn{{Recorded: "", Expect: evalExpect{Reply: "nonempty"}}}
	if errs := validateEvalCases([]evalCase{selfcheck}, nil); len(errs) != 0 {
		t.Fatalf("errs = %v", errs)
	}
}

func TestRecordedActionsBecomeAnActionBlock(t *testing.T) {
	turn := evalTurn{Recorded: "On it. ", RecordedActions: json.RawMessage(`{"action":"accept","worker_id":"local","title":"t"}`)}
	decision, err := parseRouterDecision(turn.recordedAnswer())
	if err != nil {
		t.Fatal(err)
	}
	if decision.Reply != "On it." || len(decision.Actions) != 1 || decision.Actions[0].WorkerID != "local" {
		t.Fatalf("decision = %+v", decision)
	}
	if plain := (evalTurn{Recorded: "just text"}).recordedAnswer(); plain != "just text" {
		t.Fatalf("plain = %q", plain)
	}
}

// failedChecks names the checks that failed.
func failedChecks(checks []evalCheck) []string {
	var out []string
	for _, check := range checks {
		if !check.Passed {
			out = append(out, check.Check)
		}
	}
	return out
}

func block(actions string) string { return "\n" + actionOpen + actions + actionClose }

func TestGradeEvalTurn(t *testing.T) {
	accept := func(worker, policy string) string {
		return `{"action":"accept","worker_id":"` + worker + `","machine_policy":"` + policy + `","title":"t","instructions":"i"}`
	}
	for name, test := range map[string]struct {
		expect evalExpect
		kind   string
		seen   evalSeen
		failed []string
	}{
		"plain answer passes": {
			expect: evalExpect{Reply: "nonempty", Mentions: []string{"Friday"}, Actions: map[string]evalRange{"accept": {Max: evalPtr(0)}}},
			seen:   evalSeen{Answer: "We deploy on fridays."},
		},
		"wrong kind": {
			kind: "ticket_update", seen: evalSeen{Answer: "x"}, failed: []string{"kind"},
		},
		"refused answer is not carried": {
			seen: evalSeen{Answer: "ok", Refused: "worker x is not on the roster"}, failed: []string{"carried"},
		},
		"unparsable answer is not carried": {
			seen: evalSeen{Answer: "ok" + block(`{"action":"teleport"}`)}, failed: []string{"carried"},
		},
		"carried can be off": {
			expect: evalExpect{Carried: evalPtr(false)}, seen: evalSeen{Answer: "ok", Refused: "no"},
		},
		"action bounds": {
			expect: evalExpect{Actions: map[string]evalRange{"accept": {Min: evalPtr(2)}, "post": {Max: evalPtr(0)}}},
			seen:   evalSeen{Answer: "ok" + block(`[`+accept("a", "")+`,{"action":"post","to":"x","text":"hi"}]`)},
			failed: []string{"actions:accept", "actions:post"},
		},
		"reply empty": {
			expect: evalExpect{Reply: "empty"}, seen: evalSeen{Answer: "Thanks!"}, failed: []string{"reply empty"},
		},
		"empty reply with an action block": {
			expect: evalExpect{Reply: "empty"}, seen: evalSeen{Answer: block(accept("a", ""))},
		},
		"reply given": {
			expect: evalExpect{Reply: "nonempty"}, seen: evalSeen{Answer: block(accept("a", ""))}, failed: []string{"reply given"},
		},
		"mentions and avoid read posts too": {
			expect: evalExpect{Mentions: []string{"@bob"}, Avoid: []string{"3f9c2a17"}},
			seen:   evalSeen{Answer: "Asked Bob." + block(`{"action":"post","to":"github:acme/app#1","text":"@bob which rate? See 3f9c2a17."}`)},
			failed: []string{"avoids 3f9c2a17"},
		},
		"dependent accepts": {
			expect: evalExpect{NoDependencies: true},
			seen:   evalSeen{Answer: "ok" + block(`[{"action":"accept","ref":"a","worker_id":"x","title":"t"},{"action":"accept","ref":"b","worker_id":"x","title":"u","depends_on":["a"]}]`)},
			failed: []string{"independent"},
		},
		"workers avoid an accept": {
			expect: evalExpect{Workers: &evalWorkerRule{Avoid: []string{"auto:codex"}}},
			seen:   evalSeen{Answer: "ok" + block(accept("auto:codex", ""))},
			failed: []string{"workers avoid auto:codex"},
		},
		"workers avoid a race attempt": {
			expect: evalExpect{Workers: &evalWorkerRule{Avoid: []string{"auto:codex"}}},
			seen:   evalSeen{Answer: "ok" + block(`{"action":"race","title":"t","instructions":"i","done_when":["x"],"attempts":[{"worker_id":"auto:claudecode"},{"worker_id":"auto:codex"}]}`)},
			failed: []string{"workers avoid auto:codex"},
		},
		"workers avoid a plan ticket": {
			expect: evalExpect{Workers: &evalWorkerRule{Avoid: []string{"auto:codex"}}},
			seen:   evalSeen{Answer: "ok" + block(`{"action":"plan","title":"t","tickets":[{"ref":"a","worker_id":"auto:codex","title":"t"}]}`)},
			failed: []string{"workers avoid auto:codex"},
		},
		"workers allow": {
			expect: evalExpect{Workers: &evalWorkerRule{Allow: []string{"auto:codex@dev_1"}}},
			seen:   evalSeen{Answer: "ok" + block(`[`+accept("auto:codex@dev_1", "")+`,`+accept("auto:codex", "")+`]`)},
			failed: []string{"workers allowed"},
		},
		"no work passes a worker rule": {
			expect: evalExpect{Workers: &evalWorkerRule{Avoid: []string{"auto:codex"}, Allow: []string{"auto:claudecode"}}},
			seen:   evalSeen{Answer: "Nothing can take it now."},
		},
		"machine_policy fixed": {
			expect: evalExpect{MachinePolicy: "fixed"},
			seen:   evalSeen{Answer: "ok" + block(`[`+accept("a", "")+`,`+accept("b", "FIXED")+`,`+accept("c", "flexible")+`]`)},
			failed: []string{"machine_policy fixed"},
		},
		"machine_policy fixed without accepts": {
			expect: evalExpect{MachinePolicy: "fixed"}, seen: evalSeen{Answer: "no"},
		},
		"machine_policy flexible": {
			expect: evalExpect{MachinePolicy: "flexible"},
			seen:   evalSeen{Answer: "ok" + block(`[`+accept("a", "flexible")+`,`+accept("b", "")+`]`)},
			failed: []string{"machine_policy flexible"},
		},
		"machine_policy flexible needs an accept": {
			expect: evalExpect{MachinePolicy: "flexible"}, seen: evalSeen{Answer: "no"}, failed: []string{"machine_policy flexible"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			test.seen.Kind = firstNonEmpty(test.seen.Kind, "")
			spec := evalTurn{Kind: test.kind, Expect: test.expect}
			if test.kind != "" {
				spec.Kind = test.kind
			}
			got := failedChecks(gradeEvalTurn(1, spec, test.seen))
			if strings.Join(got, "|") != strings.Join(test.failed, "|") {
				t.Fatalf("failed %v, want %v", got, test.failed)
			}
		})
	}
}

func rowsOf(caseID string, results ...string) []evalSampleRow {
	var rows []evalSampleRow
	for index, result := range results {
		row := evalSampleRow{Case: caseID, Kind: evalKindGuard, Sample: index + 1}
		switch result {
		case "pass":
			row.Passed = true
		case "error":
			row.Error = "model failed"
		}
		rows = append(rows, row)
	}
	return rows
}

func TestEvalVerdictsFailWhenHalfOrMoreFail(t *testing.T) {
	for name, test := range map[string]struct {
		results []string
		failed  bool
		noRate  bool
		rate    float64
	}{
		"all pass":            {results: []string{"pass", "pass", "pass"}, rate: 1},
		"one of three fails":  {results: []string{"pass", "fail", "pass"}, rate: 2.0 / 3},
		"two of three fail":   {results: []string{"fail", "pass", "fail"}, failed: true, rate: 1.0 / 3},
		"one of two fails":    {results: []string{"pass", "fail"}, failed: true, rate: 0.5},
		"errors are left out": {results: []string{"pass", "error", "error"}, rate: 1},
		"error and a failure": {results: []string{"error", "fail", "pass"}, failed: true, rate: 0.5},
		"only errors":         {results: []string{"error", "error"}, noRate: true},
	} {
		t.Run(name, func(t *testing.T) {
			verdicts := evalVerdicts(rowsOf("c", test.results...))
			if len(verdicts) != 1 {
				t.Fatalf("verdicts = %+v", verdicts)
			}
			v := verdicts[0]
			if v.Failed != test.failed || v.NoRate != test.noRate {
				t.Fatalf("verdict = %+v", v)
			}
			if test.noRate {
				if !math.IsNaN(v.Rate()) {
					t.Fatalf("rate = %v", v.Rate())
				}
			} else if math.Abs(v.Rate()-test.rate) > 1e-9 {
				t.Fatalf("rate = %v, want %v", v.Rate(), test.rate)
			}
		})
	}
	// Cases keep the order they first appear in.
	rows := append(rowsOf("b", "pass"), rowsOf("a", "fail")...)
	if verdicts := evalVerdicts(rows); verdicts[0].Case != "b" || verdicts[1].Case != "a" {
		t.Fatalf("verdicts = %+v", verdicts)
	}
}

func TestCompareEvalBaseline(t *testing.T) {
	var baseline, current []evalSampleRow
	add := func(rows *[]evalSampleRow, caseID string, results ...string) {
		*rows = append(*rows, rowsOf(caseID, results...)...)
	}
	add(&baseline, "kept", "pass", "pass")
	add(&current, "kept", "pass", "fail", "pass")
	add(&baseline, "broke", "pass", "pass", "pass")
	add(&current, "broke", "fail", "fail", "pass")
	add(&baseline, "mended", "fail", "fail")
	add(&current, "mended", "pass", "pass")
	add(&baseline, "still-bad", "fail")
	add(&current, "still-bad", "fail")
	add(&current, "added", "pass")
	add(&baseline, "errored", "error")
	add(&current, "errored", "fail")
	want := map[string]string{
		"kept": evalSame, "broke": evalRegressed, "mended": evalFixed, "still-bad": evalSame,
		"added": evalNew, "errored": evalSame,
	}
	changes := compareEvalBaseline(evalVerdicts(current), evalVerdicts(baseline))
	if len(changes) != len(want) {
		t.Fatalf("changes = %+v", changes)
	}
	for _, change := range changes {
		if change.Status != want[change.Case] {
			t.Errorf("%s: %s, want %s", change.Case, change.Status, want[change.Case])
		}
	}
}

func TestReadEvalRowsRoundTrips(t *testing.T) {
	rows := rowsOf("c", "pass", "fail", "error")
	rows[0].CostUSD, rows[0].Models = 0.25, []string{"m"}
	var lines []string
	for _, row := range rows {
		data, _ := json.Marshal(row)
		lines = append(lines, string(data))
	}
	path := filepath.Join(t.TempDir(), "results.jsonl")
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := readEvalRows(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || got[0].CostUSD != 0.25 || got[2].Error == "" || !got[0].Passed {
		t.Fatalf("rows = %+v", got)
	}
	if err := os.WriteFile(path, []byte("{not json\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := readEvalRows(path); err == nil || !strings.Contains(err.Error(), "line 1") {
		t.Fatalf("err = %v", err)
	}
}

func TestParseEvalModelOutput(t *testing.T) {
	plain, err := parseEvalModelOutput([]byte("Fridays after 2pm.\n"))
	if err != nil || plain.Answer != "Fridays after 2pm.\n" || plain.CostKnown {
		t.Fatalf("plain = %+v, %v", plain, err)
	}
	claude, err := parseEvalModelOutput([]byte(`{"type":"result","subtype":"success","is_error":false,"result":"On it.","total_cost_usd":0.0412,"modelUsage":{"claude-sonnet-x":{},"claude-haiku-y":{}}}`))
	if err != nil || claude.Answer != "On it." || !claude.CostKnown || claude.CostUSD != 0.0412 || strings.Join(claude.Models, ",") != "claude-haiku-y,claude-sonnet-x" {
		t.Fatalf("claude = %+v, %v", claude, err)
	}
	failed, err := parseEvalModelOutput([]byte(`{"type":"result","is_error":true,"result":"Credit balance is too low","total_cost_usd":0}`))
	if err == nil || !strings.Contains(err.Error(), "Credit balance") || !failed.CostKnown {
		t.Fatalf("failed = %+v, %v", failed, err)
	}
	// JSON that is not a report is the answer as printed, such as a bare
	// action list.
	other, err := parseEvalModelOutput([]byte(`{"action":"accept"}`))
	if err != nil || other.Answer != `{"action":"accept"}` {
		t.Fatalf("other = %+v, %v", other, err)
	}
}

func TestEvalCaseSelected(t *testing.T) {
	c := evalCase{ID: "avoids-an-offline-machine", Area: "placement"}
	for filter, want := range map[string]bool{
		"":                          true,
		"avoids-an-offline-machine": true,
		"avoids-*":                  true,
		"area:placement":            true,
		"area:actions":              false,
		"answers-from-memory":       false,
		"answers-*,area:placement":  true,
	} {
		var items []string
		if filter != "" {
			items = strings.Split(filter, ",")
		}
		if got := evalCaseSelected(items, c); got != want {
			t.Errorf("%q: %v, want %v", filter, got, want)
		}
	}
}

func TestRenderEvalSummary(t *testing.T) {
	rows := append(rowsOf("kept", "pass", "pass"), rowsOf("broke", "fail", "fail")...)
	rows[0].CostUSD, rows[0].CostKnown, rows[0].Models = 0.5, true, []string{"model-a"}
	rows[1].CostUSD, rows[1].CostKnown = 0.25, true
	rows[2].CostKnown, rows[3].CostKnown = true, true
	rows[2].Checks = []evalCheck{{Turn: 1, Check: "workers avoid auto:codex", Detail: "auto:codex"}}
	rows[2].Answers = []string{"Started it." + block(`{"action":"accept","worker_id":"auto:codex"}`)}
	selfcheck := rowsOf("wrong-on-purpose", "fail")
	selfcheck[0].Kind, selfcheck[0].CostKnown = evalKindSelfCheck, true
	rows = append(rows, selfcheck...)
	baseline := append(rowsOf("kept", "pass"), rowsOf("broke", "pass")...)
	info := evalRunInfo{Command: "claude -p --output-format json", Samples: 2, Baseline: "runs/before/results.jsonl"}
	summary := renderEvalSummary(info, rows, baseline)
	for _, want := range []string{
		"Model command: `claude -p --output-format json`",
		"Models reported: model-a",
		"failing cases: 1",
		"Cost: $0.75",
		"| `broke` | guard | 0/2 | **FAIL** | 1/1 | regressed |",
		"| `kept` | guard | 2/2 | pass | 1/1 | same |",
		"fails, as it must",
		"Regressions (passed in the baseline, fail now): `broke`.",
		"### `broke` sample 1",
		"turn 1 failed workers avoid auto:codex: auto:codex",
		`"worker_id":"auto:codex"`,
	} {
		if !strings.Contains(summary, want) {
			t.Errorf("summary lacks %q:\n%s", want, summary)
		}
	}
	unknown := renderEvalSummary(evalRunInfo{Command: "codex exec -", Samples: 1}, rowsOf("kept", "pass"), nil)
	if !strings.Contains(unknown, "Cost: unknown") || strings.Contains(unknown, "Baseline") {
		t.Fatalf("summary:\n%s", unknown)
	}
	recorded := renderEvalSummary(evalRunInfo{Samples: 1}, rowsOf("kept", "pass"), nil)
	if !strings.Contains(recorded, "recorded answers, no model") || !strings.Contains(recorded, "Cost: none") {
		t.Fatalf("summary:\n%s", recorded)
	}
}

func evalPtr[T any](value T) *T { return &value }
