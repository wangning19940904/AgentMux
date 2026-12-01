package superagent

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/wangning19940904/AgentMux/core"
)

const raceThread = "github:o/r#1"

// raceAction is a race of a codex and a claudecode attempt at one fix.
func raceAction(extra string) string {
	return `{"action":"race","ref":"r","title":"Fix rounding","instructions":"Make rounding half-even.",` +
		`"done_when":["` + "`go test ./pricing`" + ` passes"],"expect_minutes":20,` +
		`"attempts":[{"worker_id":"auto:codex","approach":"Patch Round()."},{"worker_id":"auto:claudecode","approach":"Switch to decimal."}]` + extra + `}`
}

func raceAnswer(more ...string) string {
	return "racing it\n<agentmux-action>[" + strings.Join(append([]string{raceAction("")}, more...), ",") + "]</agentmux-action>"
}

// raceHarness is a harness whose agent launches codex and claudecode
// workers in a git repository, each in its own worktree.
func raceHarness(t *testing.T) (*harness, string) {
	t.Helper()
	h := newHarness(t)
	repo := newRepo(t)
	h.enableAutoWorkers(repo)
	h.store.mu.Lock()
	h.agent.WorkerRuntimes = []string{"codex", "claudecode"}
	h.store.agents[h.agent.ID] = h.agent
	h.store.mu.Unlock()
	return h, repo
}

// raceWorkers makes each worker's worktree where its turn runs, from the
// base it is given, commits one file and reports. A worker whose framework
// is in hold waits for that channel; uncommitted adds a change it leaves
// uncommitted.
type raceWorkers struct {
	t           *testing.T
	repo        string
	hold        map[string]chan struct{}
	uncommitted map[string]bool
	review      func(call workerCall) string
	mu          sync.Mutex
	inputs      map[string]string
}

func (w *raceWorkers) run(ctx context.Context, call workerCall) (string, error) {
	if strings.HasPrefix(call.worker.ID, "review:") {
		return w.review(call), nil
	}
	w.mu.Lock()
	if w.inputs == nil {
		w.inputs = map[string]string{}
	}
	w.inputs[call.conv] = call.input
	gate := w.hold[call.worker.ID]
	w.mu.Unlock()
	if gate != nil {
		select {
		case <-gate:
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	if call.worker.HostID != "" {
		return "REMOTE-REPORT: fixed on the other machine\n1. met: go test ./pricing passes", nil
	}
	if _, err := os.Stat(call.dir); err != nil {
		base := firstNonEmpty(call.base, "HEAD")
		runGit(w.t, w.repo, "worktree", "add", "-q", "-b", "race/"+call.conv, call.dir, base)
	}
	name := strings.NewReplacer(":", "-", "/", "-").Replace(call.worker.ID) + ".txt"
	writeFile(w.t, filepath.Join(call.dir, name), fmt.Sprintf("%s %d\n", call.conv, time.Now().UnixNano()))
	runGit(w.t, call.dir, "add", "-A")
	runGit(w.t, call.dir, "commit", "-q", "-m", "work by "+call.worker.ID)
	if w.uncommitted[call.worker.ID] {
		writeFile(w.t, filepath.Join(call.dir, "a.txt"), "uncommitted by "+call.worker.ID+"\n")
	}
	return "REPORT from " + call.worker.ID + "\n1. met: go test ./pricing passes", nil
}

func (w *raceWorkers) input(conv string) string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.inputs[conv]
}

// raceAttempts are the race's tickets in attempt order.
func (h *harness) raceAttempts() []core.SuperAgentTicket {
	h.t.Helper()
	var out []core.SuperAgentTicket
	for _, ticket := range h.store.allTickets() {
		if ticket.Race != nil {
			out = append(out, ticket)
		}
	}
	slices.SortFunc(out, func(a, b core.SuperAgentTicket) int { return a.Race.Attempt - b.Race.Attempt })
	return out
}

func (h *harness) updates() []string {
	h.router.mu.Lock()
	defer h.router.mu.Unlock()
	return slices.Clone(h.router.updatePrompts)
}

// waitFor runs passes until done holds, for tests where a turn is held and
// settle would never return.
func (h *harness) waitFor(what string, done func() bool) {
	h.t.Helper()
	for range 5000 {
		h.service.Pass(context.Background())
		if done() {
			return
		}
		time.Sleep(time.Millisecond)
	}
	h.t.Fatalf("timed out waiting for %s", what)
}

func pickAnswer(raceID, verdict, winner string, why map[string]string, note string) string {
	action := map[string]any{"action": "pick", "race_id": raceID, "verdict": verdict, "note": note}
	if winner != "" {
		action["ticket_id"] = winner
		action["checks"] = []map[string]any{{"criterion": "`go test ./pricing` passes", "met": verdict == core.SuperAgentReviewAccepted, "evidence": "ran it"}}
	}
	if why != nil {
		action["why"] = why
	}
	data, _ := json.Marshal(action)
	return "picked\n<agentmux-action>" + string(data) + "</agentmux-action>"
}

var raceIDInPrompt = regexp.MustCompile(`Race (rce_[0-9a-f-]+) `)

func TestRaceRunsItsAttemptsFromOneBaseAndWakesTheBrainOnce(t *testing.T) {
	h, repo := raceHarness(t)
	head := runGit(t, repo, "rev-parse", "HEAD")
	workers := &raceWorkers{t: t, repo: repo}
	h.workers.run = workers.run
	h.router.answer = func(core.InvocationRequest) (string, error) { return raceAnswer(), nil }
	h.router.updates = func(core.InvocationRequest) (string, error) { return "", nil }
	h.ingest("alice", raceThread, "fix rounding", true)
	h.settle()

	attempts := h.raceAttempts()
	if len(attempts) != 2 {
		t.Fatalf("a race of 2 makes 2 tickets: %d", len(attempts))
	}
	race := attempts[0].Race
	if !strings.HasPrefix(race.ID, racePrefix) || raceLead(race.ID) != attempts[0].ID || !slices.Equal(race.Attempts, []string{attempts[0].ID, attempts[1].ID}) {
		t.Fatalf("race = %+v", race)
	}
	for index, attempt := range attempts {
		if attempt.Race.ID != race.ID || attempt.Race.Of != 2 || attempt.Race.BaseCommit != head || attempt.Race.Attempt != index+1 {
			t.Fatalf("attempt %d race = %+v", index+1, attempt.Race)
		}
		if want := fmt.Sprintf("Fix rounding (attempt %d of 2)", index+1); attempt.Title != want {
			t.Fatalf("title = %q", attempt.Title)
		}
		if attempt.Instructions != "Make rounding half-even." || len(attempt.DoneWhen) != 1 {
			t.Fatalf("attempts share the instructions and criteria: %+v", attempt)
		}
		input := workers.input(attempt.ConversationID)
		if !strings.Contains(input, fmt.Sprintf("RACE: this is attempt %d of 2", index+1)) || !strings.Contains(input, attempt.Race.Approach) || !strings.Contains(input, "do not push") {
			t.Fatalf("attempt %d's worker is told about the race and its approach:\n%s", index+1, input)
		}
		record := readTicketRecord(t, h.ticketFolder(attempt))
		if record.Race == nil || record.Race.ID != race.ID || record.Race.Attempt != index+1 {
			t.Fatalf("ticket.json shows the race: %+v", record.Race)
		}
	}
	if attempts[0].Race.Approach != "Patch Round()." || attempts[1].Race.Approach != "Switch to decimal." {
		t.Fatal("each attempt keeps its own approach")
	}
	for _, call := range h.workers.calls {
		if call.base != head {
			t.Fatalf("every attempt starts from the pinned base: %q", call.base)
		}
	}

	updates := h.updates()
	if len(updates) != 1 {
		t.Fatalf("the brain is woken once for the race, not per attempt: %d updates", len(updates))
	}
	update := updates[0]
	for _, want := range []string{
		"can be judged: all 2 attempts finished, 2 of them ready", "started from commit " + head,
		"REPORT from auto:codex", "REPORT from auto:claudecode", "Approach: Patch Round().",
		"Check commands the criteria name: go test ./pricing", "Commits since the base", "work by auto:codex",
		`"action":"pick"`, "attempt 1 of 2 in race " + race.ID,
	} {
		if !strings.Contains(update, want) {
			t.Fatalf("the race update lacks %q:\n%s", want, update)
		}
	}
	if strings.Contains(update, "finished a turn and is ready") {
		t.Fatalf("no attempt gets a ticket update of its own:\n%s", update)
	}
	for _, attempt := range h.raceAttempts() {
		if attempt.Race.State != core.SuperAgentRaceJudging || attempt.Race.JudgedBecause != raceAllFinished || attempt.AutoReview != nil {
			t.Fatalf("attempt after the wake = %+v", attempt.Race)
		}
	}
	// A later check finds the race judged and wakes no one again.
	h.advance(time.Hour)
	h.settle()
	if got := len(h.updates()); got != 1 {
		t.Fatalf("still one update: %d", got)
	}
}

func TestRaceIsJudgedAtItsDeadlineWithTheAttemptsReady(t *testing.T) {
	h, repo := raceHarness(t)
	// The clock moves while an attempt's turn still runs.
	var clockMu sync.Mutex
	h.service.now = func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return *h.clock
	}
	advance := func(d time.Duration) {
		clockMu.Lock()
		defer clockMu.Unlock()
		*h.clock = h.clock.Add(d)
	}
	release := make(chan struct{})
	workers := &raceWorkers{t: t, repo: repo, hold: map[string]chan struct{}{"auto:claudecode": release}}
	h.workers.run = workers.run
	h.router.answer = func(core.InvocationRequest) (string, error) { return raceAnswer(), nil }
	h.router.updates = func(core.InvocationRequest) (string, error) { return "", nil }
	h.ingest("alice", raceThread, "fix rounding", true)
	h.waitFor("the codex attempt to finish", func() bool {
		attempts := h.raceAttempts()
		return len(attempts) == 2 && attempts[0].Status == core.SuperAgentTicketReady
	})
	advance(39 * time.Minute)
	for range 20 {
		h.service.Pass(context.Background())
	}
	if got := len(h.updates()); got != 0 {
		t.Fatalf("one attempt ready before the deadline wakes no one: %d", got)
	}

	advance(2 * time.Minute) // deadline: 2 × 20 minutes
	h.waitFor("the deadline's update", func() bool { return len(h.updates()) == 1 })
	update := h.updates()[0]
	for _, want := range []string{"its deadline passed with 1 of 2 attempts ready", "REPORT from auto:codex", "still working"} {
		if !strings.Contains(update, want) {
			t.Fatalf("the deadline's update lacks %q:\n%s", want, update)
		}
	}
	h.waitFor("the race to be judging", func() bool {
		return h.raceAttempts()[0].Race.State == core.SuperAgentRaceJudging
	})
	if attempt := h.raceAttempts()[0]; attempt.Race.JudgedBecause != raceDeadline {
		t.Fatalf("judged because %q", attempt.Race.JudgedBecause)
	}

	close(release)
	h.waitFor("the straggler's update", func() bool { return len(h.updates()) == 2 })
	h.settle()
	late := h.updates()[1]
	if !strings.Contains(late, "finished a turn while the race waits for your pick") || !strings.Contains(late, "REPORT from auto:claudecode") {
		t.Fatalf("a straggler is told, not judged again:\n%s", late)
	}
}

func TestRacePickKeepsTheWinnerAndArchivesTheLosers(t *testing.T) {
	h, repo := raceHarness(t)
	workers := &raceWorkers{t: t, repo: repo, uncommitted: map[string]bool{"auto:claudecode": true}}
	h.workers.run = workers.run
	dependant := `{"action":"accept","worker_id":"auto:codex","title":"Ship it","instructions":"Release the fix.","depends_on":["r"]}`
	h.router.answer = func(core.InvocationRequest) (string, error) { return raceAnswer(dependant), nil }
	h.router.updates = func(req core.InvocationRequest) (string, error) {
		match := raceIDInPrompt.FindStringSubmatch(req.Input)
		if match == nil {
			return "", nil
		}
		attempts := h.raceAttempts()
		return pickAnswer(match[1], core.SuperAgentReviewAccepted, attempts[0].ID, map[string]string{attempts[1].ID: "decimal changes the API"}, "smallest change"), nil
	}
	h.ingest("alice", raceThread, "fix rounding", true)
	h.settle()
	h.service.wg.Wait()

	attempts := h.raceAttempts()
	winner, loser := attempts[0], attempts[1]
	if winner.Status != core.SuperAgentTicketReady || winner.Title != "Fix rounding" || winner.Race.Outcome != core.SuperAgentRaceWon || winner.Race.State != core.SuperAgentRaceDecided || winner.Race.Winner != winner.ID {
		t.Fatalf("winner = %s %q %+v", winner.Status, winner.Title, winner.Race)
	}
	if len(winner.Reviews) != 1 || winner.Reviews[0].Verdict != core.SuperAgentReviewAccepted {
		t.Fatalf("the pick is recorded as the winner's review: %+v", winner.Reviews)
	}
	if loser.Status != core.SuperAgentTicketStopped || !strings.Contains(loser.StopReason, "lost race "+winner.Race.ID) || !strings.Contains(loser.StopReason, "decimal changes the API") {
		t.Fatalf("loser = %s %q", loser.Status, loser.StopReason)
	}
	if loser.Race.Outcome != core.SuperAgentRaceLost || loser.Race.Reason != "decimal changes the API" || loser.Race.Winner != winner.ID {
		t.Fatalf("loser race = %+v", loser.Race)
	}
	for _, attempt := range attempts {
		if attempt.Unreported {
			t.Fatalf("the brain took every attempt's report: %s", attempt.ID)
		}
	}

	// The loser's worktree is gone, its commit is still on its branch, and
	// its uncommitted change is in the archive.
	work := filepath.Join(h.ticketFolder(loser), ticketWorkDir)
	if _, err := os.Stat(work); err == nil {
		t.Fatal("the loser's worktree is removed")
	}
	branch := "race/" + loser.ConversationID
	if log := runGit(t, repo, "log", "--format=%s", "-n", "1", branch); log != "work by auto:claudecode" {
		t.Fatalf("the loser's branch keeps its commit: %q", log)
	}
	if loser.Race.Archive == "" || !strings.HasSuffix(loser.Race.Archive, ".race.tar.gz") {
		t.Fatalf("archive = %q", loser.Race.Archive)
	}
	if info, err := os.Stat(loser.Race.Archive); err != nil || info.Size() == 0 {
		t.Fatalf("the archive is written: %v", err)
	}
	result, _ := os.ReadFile(filepath.Join(h.ticketFolder(loser), ticketResultFile))
	for _, want := range []string{"STOPPED: lost race", "Its branch " + branch + " stays", "were saved in " + loser.Race.Archive} {
		if !strings.Contains(string(result), want) {
			t.Fatalf("result.md says %q:\n%s", want, result)
		}
	}
	if _, err := os.Stat(filepath.Join(h.ticketFolder(winner), ticketWorkDir)); err != nil {
		t.Fatal("the winner keeps its worktree")
	}

	// The ticket that waited for the race starts from the winner.
	var shipped core.SuperAgentTicket
	for _, ticket := range h.store.allTickets() {
		if ticket.Title == "Ship it" {
			shipped = ticket
		}
	}
	if !slices.Equal(shipped.DependsOn, []string{winner.ID}) || shipped.BaseTicket != winner.ID || shipped.Status != core.SuperAgentTicketReady {
		t.Fatalf("dependant = %s %v %q", shipped.Status, shipped.DependsOn, shipped.BaseTicket)
	}
	winnerHead := runGit(t, repo, "rev-parse", "race/"+winner.ConversationID)
	for _, call := range h.workers.calls {
		if call.conv == shipped.ConversationID && !strings.HasPrefix(winnerHead, call.base) {
			t.Fatalf("the dependant starts from the winner's commit %s, not %q", winnerHead, call.base)
		}
	}
	if input := workers.input(shipped.ConversationID); !strings.Contains(input, "was won by ticket "+winner.ID) {
		t.Fatalf("the dependant is told which attempt won:\n%s", input)
	}
}

func TestRaceWithoutAWinnerGoesToAPersonThenRework(t *testing.T) {
	h, repo := raceHarness(t)
	workers := &raceWorkers{t: t, repo: repo}
	h.workers.run = workers.run
	events := 0
	h.router.answer = func(core.InvocationRequest) (string, error) {
		events++
		if events == 1 {
			return raceAnswer(), nil
		}
		// The person said: take the codex one and finish it.
		attempts := h.raceAttempts()
		return pickAnswer(attempts[0].Race.ID, core.SuperAgentReviewRework, attempts[0].ID, map[string]string{attempts[1].ID: "the person chose codex"}, "also handle negative amounts"), nil
	}
	h.router.updates = func(req core.InvocationRequest) (string, error) {
		if match := raceIDInPrompt.FindStringSubmatch(req.Input); match != nil {
			return pickAnswer(match[1], core.SuperAgentReviewNeedsUser, "", nil, "both break negative amounts; which API should stay?"), nil
		}
		return "", nil
	}
	h.ingest("alice", raceThread, "fix rounding", true)
	h.settle()

	attempts := h.raceAttempts()
	for _, attempt := range attempts {
		if attempt.Race.State != core.SuperAgentRaceNeedsUser || attempt.Status != core.SuperAgentTicketReady || attempt.Race.Winner != "" {
			t.Fatalf("no winner leaves the race to a person: %s %+v", attempt.Status, attempt.Race)
		}
	}
	notice := h.replies.sent()
	if !slices.ContainsFunc(notice, func(text string) bool {
		return strings.Contains(text, "needs a decision from you: both break negative amounts")
	}) {
		t.Fatalf("the thread is told: %q", notice)
	}

	h.ingest("alice", raceThread, "take the codex one and finish it", true)
	h.settle()
	h.service.wg.Wait()
	attempts = h.raceAttempts()
	winner, loser := attempts[0], attempts[1]
	if winner.Race.Outcome != core.SuperAgentRaceWon || winner.ReworkRounds != 1 || loser.Status != core.SuperAgentTicketStopped {
		t.Fatalf("rework keeps the closest attempt: winner %+v rounds %d, loser %s", winner.Race, winner.ReworkRounds, loser.Status)
	}
	if !strings.Contains(winner.Race.Reason, "also handle negative amounts") {
		t.Fatalf("why it won: %q", winner.Race.Reason)
	}
	if input := workers.input(winner.ConversationID); !strings.Contains(input, "REWORK (round 1 of 2)") {
		t.Fatalf("the winner goes back with the gaps:\n%s", input)
	}
	// The reworked winner is an ordinary ticket again: its finish is a
	// ticket update of its own.
	last := h.updates()[len(h.updates())-1]
	if !strings.Contains(last, "finished a turn and is ready") || !strings.Contains(last, winner.ID) {
		t.Fatalf("the winner's next turn is reported as usual:\n%s", last)
	}
}

// describingWorkers is a worker runner that can read a remote worker's
// Agent, as the fleet does.
type describingWorkers struct{ *workerStub }

func (describingWorkers) Describe(_ context.Context, worker core.SuperAgentWorker) (*core.AgentInstance, error) {
	return &core.AgentInstance{ID: worker.AgentID, WorkDir: "/srv/repo", WorkspaceMode: "worktree"}, nil
}

func TestRaceWithARemoteAttemptIsJudgedFromItsReport(t *testing.T) {
	h, repo := raceHarness(t)
	h.service.workers = describingWorkers{h.workers}
	h.store.mu.Lock()
	h.agent.ReviewRuntime = "codex"
	h.store.agents[h.agent.ID] = h.agent
	h.store.mu.Unlock()
	var reviewInput string
	workers := &raceWorkers{t: t, repo: repo, review: func(call workerCall) string {
		reviewInput = call.input
		return "1. the local one: meets the criterion"
	}}
	h.workers.run = workers.run
	answer := strings.Replace(raceAnswer(), `{"worker_id":"auto:claudecode","approach":"Switch to decimal."}`, `{"worker_id":"remote","approach":"Switch to decimal."}`, 1)
	h.router.answer = func(core.InvocationRequest) (string, error) { return answer, nil }
	h.router.updates = func(core.InvocationRequest) (string, error) { return "", nil }
	h.ingest("alice", raceThread, "fix rounding", true)
	h.settle()

	attempts := h.raceAttempts()
	if len(attempts) != 2 || attempts[1].Worker.HostID != "host-1" {
		t.Fatalf("attempts = %+v", attempts)
	}
	local, remote := attempts[0], attempts[1]
	updates := h.updates()
	if len(updates) != 1 {
		t.Fatalf("one update: %d", len(updates))
	}
	for _, want := range []string{
		"No diff: its files are on", "REMOTE-REPORT", "Comparison by a fresh codex reviewer", "changes of " + local.ID,
		"The reviewer did not see " + remote.ID, "1. the local one",
	} {
		if !strings.Contains(updates[0], want) {
			t.Fatalf("the update lacks %q:\n%s", want, updates[0])
		}
	}
	for _, want := range []string{"CANDIDATE " + local.ID, "+" + local.ConversationID, "CHECKS:\n- go test ./pricing", "1 other attempt(s) finished where you cannot see them"} {
		if !strings.Contains(reviewInput, want) {
			t.Fatalf("the reviewer is not told %q:\n%s", want, reviewInput)
		}
	}
	for _, unwanted := range []string{"REMOTE-REPORT", "REPORT from", remote.ID} {
		if strings.Contains(reviewInput, unwanted) {
			t.Fatalf("the reviewer must not see %q:\n%s", unwanted, reviewInput)
		}
	}
	if local.Race.Comparison == nil || remote.Race.Comparison == nil || local.Race.Comparison.Runtime != "codex" {
		t.Fatalf("the comparison is kept on the race: %+v", local.Race.Comparison)
	}
	if _, err := os.Stat(filepath.Join(h.ticketFolder(local), reviewSnapshotName)); err == nil {
		t.Fatal("the comparison's copy is removed")
	}
}

func TestRaceGuardrails(t *testing.T) {
	h, repo := raceHarness(t)
	ctx := context.Background()
	trigger := core.SuperAgentTrigger{ID: "sat_1", SourceID: "gh", ThreadKey: raceThread, Actor: "alice", Reply: json.RawMessage(`{"repo":"o/r","number":1}`)}
	agent := func() core.SuperAgent {
		stored, _ := h.store.GetSuperAgent(ctx, h.agent.ID)
		return h.service.withWorkerRuntimes(ctx, *stored)
	}
	check := func(answer string) error {
		decision, err := parseRouterDecision(answer)
		if err != nil {
			return err
		}
		return h.service.preflight(ctx, agent(), trigger, decision)
	}
	block := func(actions ...string) string {
		return "<agentmux-action>[" + strings.Join(actions, ",") + "]</agentmux-action>"
	}
	attempt := func(worker, approach string) string {
		return fmt.Sprintf(`{"worker_id":%q,"approach":%q}`, worker, approach)
	}
	race := func(fields string, attempts ...string) string {
		return `{"action":"race","title":"Fix","instructions":"Fix it.","done_when":["tests pass"]` + fields + `,"attempts":[` + strings.Join(attempts, ",") + `]}`
	}
	two := []string{attempt("auto:codex", "a"), attempt("auto:claudecode", "b")}

	if err := check(block(race("", two...))); err != nil {
		t.Fatalf("a well-formed race passes: %v", err)
	}
	h.setLocalAgent(core.AgentInstance{ID: "coder", Name: "Coder", RuntimeID: "codex", WorkDir: repo, WorkspaceMode: "shared", Enabled: true})

	// Undecided attempts on the thread, for the checks that need a race.
	now := h.service.now().UTC()
	stored := func(id string, attempt int, state, status string) {
		lead := raceLead("rce_open-1")
		if err := h.store.UpsertSuperAgentTicket(ctx, core.SuperAgentTicket{
			ID: id, SuperAgentID: h.agent.ID, SourceID: "gh", ThreadKey: raceThread, Status: status, Title: "Open race",
			Race:      &core.SuperAgentTicketRace{ID: "rce_open-1", Attempt: attempt, Of: 2, State: state, Attempts: []string{lead, "tkt_open-2"}},
			CreatedAt: now, UpdatedAt: now,
		}); err != nil {
			t.Fatal(err)
		}
	}
	stored(raceLead("rce_open-1"), 1, core.SuperAgentRaceRacing, core.SuperAgentTicketReady)
	stored("tkt_open-2", 2, core.SuperAgentRaceRacing, core.SuperAgentTicketRunning)

	for name, test := range map[string]struct {
		answer string
		want   string
	}{
		"one attempt":         {block(race("", attempt("auto:codex", "a"))), "give 2 to 4"},
		"five attempts":       {block(race("", attempt("auto:codex", "1"), attempt("auto:codex", "2"), attempt("auto:codex", "3"), attempt("auto:codex", "4"), attempt("auto:codex", "5"))), "give 2 to 4"},
		"no criteria":         {block(`{"action":"race","title":"Fix","attempts":[` + strings.Join(two, ",") + `]}`), `needs "done_when"`},
		"identical attempts":  {block(race("", attempt("auto:codex", "same"), attempt("auto:codex", " Same "))), "same worker and the same approach"},
		"flexible placement":  {block(race(`,"machine_policy":"flexible"`, two...)), `leave out "machine_policy"`},
		"worker_id on a race": {block(race(`,"worker_id":"auto:codex"`, two...)), `under "attempts"`},
		"more than run at once": {block(race("", attempt("auto:codex", "1"), attempt("auto:codex", "2"), attempt("auto:claudecode", "3"))),
			"runs at most 2 tickets at once"},
		"shared directory":      {block(race("", attempt("local", "a"), attempt("auto:codex", "b"))), "shares with other tickets"},
		"race inside a race":    {block(race(`,"base_ticket":"`+raceLead("rce_open-1")+`"`, two...)), "cannot build on another race's attempt: name rce_open-1"},
		"review of an attempt":  {block(`{"action":"review","ticket_id":"` + raceLead("rce_open-1") + `","verdict":"accepted"}`), "judge the race with a pick"},
		"pick while racing":     {block(`{"action":"pick","race_id":"rce_open-1","verdict":"needs_user","note":"x"}`), "still racing"},
		"pick of no race":       {block(`{"action":"pick","race_id":"rce_nope","verdict":"needs_user","note":"x"}`), "not one of this Super Agent's races"},
		"pick without a winner": {block(`{"action":"pick","race_id":"rce_open-1","verdict":"accepted"}`), `needs "ticket_id"`},
		"plan over its size": {block(`{"action":"plan","title":"P","tickets":[` + race(`,"ref":"a"`, attempt("auto:codex", "1"), attempt("auto:claudecode", "2"), attempt("auto:codex", "3"), attempt("auto:claudecode", "4")) + `,` +
			race(`,"ref":"b"`, attempt("auto:codex", "1"), attempt("auto:claudecode", "2"), attempt("auto:codex", "3"), attempt("auto:claudecode", "4")) + `,{"worker_id":"auto:codex","title":"one more"}]}`), "counting each attempt of a race"},
	} {
		err := check(test.answer)
		if err == nil || !strings.Contains(err.Error(), test.want) {
			t.Errorf("%s: want %q, got %v", name, test.want, err)
		}
	}

	// A race that waits for the brain's pick needs a reason for each loser,
	// and is picked only on its own thread.
	stored(raceLead("rce_open-1"), 1, core.SuperAgentRaceJudging, core.SuperAgentTicketReady)
	stored("tkt_open-2", 2, core.SuperAgentRaceJudging, core.SuperAgentTicketReady)
	if err := check(block(`{"action":"pick","race_id":"rce_open-1","verdict":"accepted","ticket_id":"` + raceLead("rce_open-1") + `"}`)); err == nil || !strings.Contains(err.Error(), `give "why" for tkt_open-2`) {
		t.Fatalf("a loser needs a reason: %v", err)
	}
	if err := check(block(`{"action":"pick","race_id":"rce_open-1","verdict":"accepted","ticket_id":"` + raceLead("rce_open-1") + `","why":{"tkt_open-2":"slower"}}`)); err != nil {
		t.Fatalf("a complete pick passes: %v", err)
	}
	elsewhere := trigger
	elsewhere.ThreadKey = "github:o/r#2"
	decision, _ := parseRouterDecision(block(`{"action":"pick","race_id":"rce_open-1","verdict":"needs_user","note":"x"}`))
	if err := h.service.preflight(ctx, agent(), elsewhere, decision); err == nil || !strings.Contains(err.Error(), "not on this event's thread") {
		t.Fatalf("a race is picked on its own thread: %v", err)
	}

	// Under plan approval a race is approved as N attempts: one step above
	// its dearest attempt.
	h.store.mu.Lock()
	h.agent.PlanApproval = core.PlanApprovalAboveMedium
	h.store.agents[h.agent.ID] = h.agent
	h.store.mu.Unlock()
	if err := check(block(`{"action":"accept","worker_id":"auto:codex","title":"one"}`)); err != nil {
		t.Fatalf("one medium-tier accept starts at once: %v", err)
	}
	if err := check(block(race("", two...))); err == nil || !strings.Contains(err.Error(), "high-tier work") || !strings.Contains(err.Error(), `"attempts"`) {
		t.Fatalf("a race of medium-tier attempts needs a plan: %v", err)
	}
	if err := check(block(`{"action":"plan","title":"P","tickets":[` + race(`,"ref":"a"`, two...) + `]}`)); err != nil {
		t.Fatalf("a race can be proposed in a plan: %v", err)
	}
}

func TestRaceTier(t *testing.T) {
	for tiers, want := range map[string]string{
		"low,low": core.CostTierMedium, "low,medium": core.CostTierHigh, "high,low": core.CostTierHigh, "": "",
	} {
		if got := raceTier(strings.Split(tiers, ",")); got != want {
			t.Errorf("%s: %q, want %q", tiers, got, want)
		}
	}
}

func TestRaceInAnApprovedPlanOpensTheRace(t *testing.T) {
	h, repo := raceHarness(t)
	workers := &raceWorkers{t: t, repo: repo}
	h.workers.run = workers.run
	h.store.mu.Lock()
	h.agent.PlanApproval = core.PlanApprovalAlways
	h.store.agents[h.agent.ID] = h.agent
	h.store.mu.Unlock()
	plan := `{"action":"plan","title":"Rounding","tickets":[` + strings.Replace(raceAction(""), `"action":"race",`, ``, 1) + `]}`
	h.router.answer = func(core.InvocationRequest) (string, error) {
		return "<agentmux-action>" + plan + "</agentmux-action>", nil
	}
	h.router.updates = func(core.InvocationRequest) (string, error) { return "", nil }
	h.ingest("alice", raceThread, "fix rounding", true)
	h.settle()
	plans, err := h.service.Plans(context.Background(), h.agent.ID)
	if err != nil || len(plans) != 1 || len(plans[0].Tickets[0].Attempts) != 2 || plans[0].Tickets[0].Tier == "" {
		t.Fatalf("plans = %+v, %v", plans, err)
	}
	if !strings.Contains(planText(plans[0]), "a race of 2 attempts (auto:codex, auto:claudecode)") {
		t.Fatalf("plan text: %s", planText(plans[0]))
	}
	approved, err := h.service.ApprovePlan(context.Background(), h.agent.ID, plans[0].ID, false, "")
	if err != nil || len(approved.TicketIDs) != 2 {
		t.Fatalf("approve = %+v, %v", approved, err)
	}
	h.settle()
	if attempts := h.raceAttempts(); len(attempts) != 2 || attempts[0].Race.State != core.SuperAgentRaceJudging {
		t.Fatalf("the approved plan opened the race: %+v", attempts)
	}
}
