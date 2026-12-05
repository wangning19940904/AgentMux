package superagent

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/wangning19940904/AgentMux/core"
	"github.com/wangning19940904/AgentMux/workspace"
)

// Races. The brain can ask for several attempts at the same work with one
// "race" action: each attempt is an ordinary Ticket made through accept, by
// its own worker in its own worktree, from the same base commit, with the
// same instructions and done_when and optionally an approach of its own. An
// attempt that finishes wakes nobody. Once every attempt is ready, failed or
// stopped, or the race's deadline passes with one ready, the brain gets one
// ticket update with the evidence (and, with a review framework, a fresh
// reviewer's side-by-side comparison) and answers with one "pick". The
// winner carries on as the Ticket for the work; the others are stopped and
// their worktrees archived, then removed. See docs/architecture/ticket-racing.md.
//
// The race lives on its attempts' Tickets (core.SuperAgentTicketRace). The
// race id is the first attempt's id with another prefix, so any attempt is
// found from the race id without an index.

const (
	actionRace = "race"
	actionPick = "pick"

	racePrefix      = "rce_"
	minRaceAttempts = 2
	maxRaceAttempts = 4
	maxApproachRunes = 2000
	maxWhyRunes      = 1000
	// defaultRaceExpect is the expected minutes of a race that gave none;
	// a race may be judged raceDeadlineFactor times that after it opened.
	defaultRaceExpect  = 30
	raceDeadlineFactor = 2
	raceCheckInterval  = 30 * time.Second
	maxRaceReportRunes = 3000
	maxRaceChecks      = 6
	maxRaceStatRunes   = 2000
	// raceTurnEndWait bounds how long a loser's archive waits for its
	// stopped turn to end; one still running later is left to the sweep.
	raceTurnEndWait = 2 * time.Minute

	raceAllFinished = "all_finished"
	raceDeadline    = "deadline"
)

// raceState is what the service keeps in memory about races: the ones being
// put to the brain now, and when the deadlines were last checked.
type raceState struct {
	mu      sync.Mutex
	judging map[string]bool
	checked time.Time
}

func isRaceID(id string) bool { return strings.HasPrefix(strings.TrimSpace(id), racePrefix) }

// raceLead is the race's first attempt, whose id the race id is made from.
func raceLead(raceID string) string {
	return "tkt_" + strings.TrimPrefix(strings.TrimSpace(raceID), racePrefix)
}

// raceOpen reports whether a Ticket is an attempt of a race not yet decided.
func raceOpen(ticket core.SuperAgentTicket) bool {
	return ticket.Race != nil && ticket.Race.State != core.SuperAgentRaceDecided
}

// ---- the actions' own shape ----

// checkRaceShape refuses a race that says nothing AgentMux can carry out.
func checkRaceShape(action routerAction) error {
	if strings.TrimSpace(action.WorkerID) != "" {
		return errors.New(`a race names its workers under "attempts", not "worker_id"`)
	}
	if n := len(action.Attempts); n < minRaceAttempts || n > maxRaceAttempts {
		return fmt.Errorf("a race has %d attempts; give %d to %d", n, minRaceAttempts, maxRaceAttempts)
	}
	if len(action.DoneWhen) == 0 {
		return errors.New(`a race needs "done_when": without criteria there is nothing to judge the attempts by; accept the work instead`)
	}
	if err := checkCriteria(action.DoneWhen, action.ExpectMinutes); err != nil {
		return err
	}
	if strings.EqualFold(strings.TrimSpace(action.MachinePolicy), core.MachinePolicyFlexible) {
		return errors.New(`a race runs each attempt exactly where it names: leave out "machine_policy"`)
	}
	if err := checkMachinePolicy(action.MachinePolicy); err != nil {
		return err
	}
	seen := map[string]int{}
	for index, attempt := range action.Attempts {
		if strings.TrimSpace(attempt.WorkerID) == "" {
			return fmt.Errorf("race attempt %d has no worker_id", index+1)
		}
		if utf8.RuneCountInString(attempt.Approach) > maxApproachRunes {
			return fmt.Errorf("race attempt %d has an approach longer than %d characters", index+1, maxApproachRunes)
		}
		key := strings.TrimSpace(attempt.WorkerID) + "\x00" + strings.ToLower(strings.Join(strings.Fields(attempt.Approach), " "))
		if earlier, ok := seen[key]; ok {
			return fmt.Errorf("race attempts %d and %d have the same worker and the same approach; give each attempt another framework or another approach", earlier, index+1)
		}
		seen[key] = index + 1
	}
	return nil
}

// checkPick refuses a pick that says nothing AgentMux can carry out.
func checkPick(action routerAction) error {
	if !isRaceID(action.RaceID) {
		return errors.New(`a pick action needs "race_id", the race's rce_… id`)
	}
	verdict := reviewVerdict(action)
	if verdict != core.SuperAgentReviewNeedsUser && strings.TrimSpace(action.TicketID) == "" {
		return fmt.Errorf(`a pick with verdict %q needs "ticket_id": the winning attempt, or for rework the closest one`, action.Verdict)
	}
	review := action
	if strings.TrimSpace(review.TicketID) == "" {
		review.TicketID = "(none)"
	}
	if err := checkReview(review); err != nil {
		return err
	}
	for id, why := range action.Why {
		if strings.TrimSpace(why) == "" {
			return fmt.Errorf("why %s lost is empty", id)
		}
		if utf8.RuneCountInString(why) > maxWhyRunes {
			return fmt.Errorf("why %s lost is longer than %d characters", id, maxWhyRunes)
		}
	}
	return nil
}

// ---- opening a race ----

// raceTier is what a race costs: its dearest attempt's tier, one step up,
// since it runs several.
func raceTier(tiers []string) string {
	highest := ""
	for _, tier := range tiers {
		if tierRank(tier) > tierRank(highest) {
			highest = tier
		}
	}
	switch highest {
	case core.CostTierLow:
		return core.CostTierMedium
	case "":
		return ""
	}
	return core.CostTierHigh
}

// preflightRace checks a race as the accepts of its attempts would be
// checked, plus the race's own rules, and says where each attempt runs and
// at what tier the race is. trigger is the event for the approval check; a
// race of an approved plan needs none.
func (s *Service) preflightRace(ctx context.Context, agent core.SuperAgent, trigger core.SuperAgentTrigger, action routerAction, claims *claimCheck, resolve func(string) (string, error)) ([]placement, string, error) {
	if limit := max(agent.MaxConcurrency, 1); len(action.Attempts) > limit {
		return nil, "", fmt.Errorf("this agent runs at most %d tickets at once, so a race of %d attempts would not run in parallel; give at most %d attempts", limit, len(action.Attempts), limit)
	}
	for _, id := range actionDependencies(action) {
		if err := s.checkRaceBase(ctx, agent.ID, id); err != nil {
			return nil, "", err
		}
		status, err := resolve(id)
		if err != nil {
			return nil, "", err
		}
		if status == core.SuperAgentTicketStopped {
			return nil, "", fmt.Errorf("ticket %s was stopped, so nothing can depend on it", id)
		}
	}
	var placed []placement
	var tiers []string
	for index, attempt := range action.Attempts {
		item := action
		item.Action, item.WorkerID, item.Attempts, item.MachinePolicy = actionAccept, strings.TrimSpace(attempt.WorkerID), nil, ""
		if err := s.checkWorker(agent, item.WorkerID); err != nil {
			return nil, "", fmt.Errorf("race attempt %d: %w", index+1, err)
		}
		place, err := s.place(ctx, agent, item, func(place workerPlace) string { return claims.conflict(ctx, item, place) })
		if err != nil {
			return nil, "", fmt.Errorf("race attempt %d: %w", index+1, err)
		}
		if problem := s.raceIsolation(ctx, agent, place.place); problem != "" {
			return nil, "", fmt.Errorf("race attempt %d: %s", index+1, problem)
		}
		if err := s.checkTicketMCP(ctx, agent, action.MCPServers, place.place); err != nil {
			return nil, "", fmt.Errorf("race attempt %d: %w", index+1, err)
		}
		claims.claim(ctx, item, place.place)
		placed = append(placed, place)
		tiers = append(tiers, s.placeTier(ctx, agent, place.place))
	}
	tier := raceTier(tiers)
	if !action.approved {
		requester, _ := s.requester(ctx, agent.ID, trigger)
		if problem := s.approvalProblem(ctx, agent, planApproval(agent, trigger.SourceID), requester, tier); problem != "" {
			return nil, "", fmt.Errorf("a race of %d attempts is %s-tier work, and %s; a plan item takes the race's fields with its \"attempts\"", len(action.Attempts), tier, problem)
		}
	}
	return placed, tier, nil
}

// raceIsolation says why an attempt at a place could not work in a copy of
// its own, or "". A worker on another machine says whether it isolates only
// when it is launched, which opening the race checks.
func (s *Service) raceIsolation(ctx context.Context, agent core.SuperAgent, place workerPlace) string {
	if place.HostID != "" && !place.Roster {
		return ""
	}
	found, ok := s.workspaceOf(ctx, agent, place)
	switch {
	case !ok:
		return fmt.Sprintf("AgentMux cannot tell whether worker %s gives each ticket its own worktree, so it cannot race; choose an auto: worker or one in worktree mode", place.WorkerID)
	case !found.Isolated:
		return fmt.Sprintf("worker %s writes in %s on %s, which it shares with other tickets, so attempts would edit each other's files; a race needs each attempt in its own worktree: choose an auto: worker in a git repository or a worker in worktree mode", place.WorkerID, found.Dir, s.machineLabel(found.HostID))
	}
	return ""
}

// checkRaceBase refuses to build a race on another race's attempt that is
// not its winner: no race inside a race. The race id stands for its winner.
func (s *Service) checkRaceBase(ctx context.Context, agentID, id string) error {
	if isRaceID(id) || !strings.HasPrefix(id, "tkt_") {
		return nil
	}
	ticket, err := s.store.GetSuperAgentTicket(ctx, id)
	if err != nil || ticket == nil || ticket.SuperAgentID != agentID || ticket.Race == nil {
		return nil
	}
	switch {
	case raceOpen(*ticket):
		return fmt.Errorf("ticket %s is attempt %d of race %s, which is not decided yet, and a race cannot build on another race's attempt: name %s instead, which stands for its winner", id, ticket.Race.Attempt, ticket.Race.ID, ticket.Race.ID)
	case ticket.Race.Outcome == core.SuperAgentRaceLost:
		return fmt.Errorf("ticket %s lost race %s; build on its winner %s", id, ticket.Race.ID, ticket.Race.Winner)
	}
	return nil
}

// openRace starts a checked race: it launches every attempt's worker first,
// so a remote directory that cannot isolate refuses the race before any
// Ticket exists, pins the base commit, then accepts each attempt.
func (s *Service) openRace(ctx context.Context, agent core.SuperAgent, trigger core.SuperAgentTrigger, action routerAction) (string, []string, error) {
	if len(action.raceAttempts) != len(action.Attempts) {
		return "", nil, errors.New("the race was not checked before it was opened")
	}
	action.DependsOn, action.BaseTicket = s.raceTargets(ctx, agent.ID, action.DependsOn, action.BaseTicket)
	var workers []core.SuperAgentWorker
	for index, attempt := range action.Attempts {
		place := action.raceAttempts[index].place
		worker, mode, err := s.launchAssigned(ctx, agent, strings.TrimSpace(attempt.WorkerID))
		if err != nil {
			return "", nil, fmt.Errorf("race attempt %d: %w", index+1, err)
		}
		if worker.HostID != "" && !place.Roster && !strings.EqualFold(mode, "worktree") {
			return "", nil, fmt.Errorf("race attempt %d: %s on %s is not a git repository, so the attempt cannot have its own worktree; nothing was started. Choose another directory or machine", index+1, firstNonEmpty(machineDir(agent, place.Place), hostedDefaultDir), s.machineLabel(worker.HostID))
		}
		workers = append(workers, worker)
	}
	base := strings.TrimSpace(action.BaseTicket)
	if base == "" && len(action.DependsOn) == 1 {
		base = action.DependsOn[0]
	}
	commit, err := s.raceBase(ctx, base, workers)
	if err != nil {
		return "", nil, err
	}
	key := uuid.NewString()
	raceID := racePrefix + key
	now := s.now().UTC()
	expect := action.ExpectMinutes
	if expect <= 0 {
		expect = defaultRaceExpect
	}
	title := firstNonEmpty(strings.TrimSpace(action.Title), trigger.Title, truncateRunes(trigger.Text, 80))
	ids := make([]string, len(action.Attempts))
	ids[0] = raceLead(raceID)
	for index := 1; index < len(ids); index++ {
		ids[index] = "tkt_" + uuid.NewString()
	}
	for index, attempt := range action.Attempts {
		item := action
		item.Action, item.WorkerID, item.Attempts, item.raceAttempts = actionAccept, strings.TrimSpace(attempt.WorkerID), nil, nil
		item.Title = fmt.Sprintf("%s (attempt %d of %d)", title, index+1, len(ids))
		item.placed, item.approved, item.ticketID = &action.raceAttempts[index], true, ids[index]
		item.race = &core.SuperAgentTicketRace{
			ID: raceID, Title: title, Attempt: index + 1, Of: len(ids), Approach: strings.TrimSpace(attempt.Approach),
			Attempts: ids, BaseCommit: commit, Deadline: now.Add(time.Duration(raceDeadlineFactor*expect) * time.Minute),
			State: core.SuperAgentRaceRacing,
		}
		if _, err := s.accept(ctx, agent, trigger, item); err != nil {
			for _, started := range ids[:index] {
				_ = s.stopTicket(ctx, started, "race "+raceID+" could not open: "+err.Error())
			}
			return "", nil, fmt.Errorf("race attempt %d: %w", index+1, err)
		}
	}
	return raceID, ids, nil
}

// machineDir is the directory the operator listed for a path id.
func machineDir(agent core.SuperAgent, pathID string) string {
	machine, _ := agentMachine(agent, pathID)
	return machine.Dir
}

// raceBase is the commit every local attempt starts from: the base Ticket's
// latest, or the checkout of the one repository the local attempts' worktrees
// are cut from. A base race not decided yet gives none: its winner is the
// base once the attempts can start.
func (s *Service) raceBase(ctx context.Context, base string, workers []core.SuperAgentWorker) (string, error) {
	if base != "" {
		if isRaceID(base) {
			return "", nil
		}
		return s.baseCommit(ctx, core.SuperAgentTicket{ID: "(race)", BaseTicket: base}), nil
	}
	repository, commit := "", ""
	for _, worker := range workers {
		if worker.HostID != "" {
			continue
		}
		instance, err := s.store.GetAgentInstance(ctx, worker.AgentID)
		if err != nil || instance == nil || !strings.EqualFold(strings.TrimSpace(instance.WorkspaceMode), "worktree") {
			continue
		}
		dir, err := expandHome(instance.WorkDir)
		if err != nil || dir == "" {
			continue
		}
		top, err := git(ctx, dir, "rev-parse", "--show-toplevel")
		if err != nil {
			continue
		}
		head, err := git(ctx, top, "rev-parse", "HEAD")
		if err != nil {
			continue
		}
		if repository != "" && repository != top {
			return "", fmt.Errorf("the attempts work in different repositories (%s and %s), but a race compares changes from one base; choose workers in the same repository", repository, top)
		}
		repository, commit = top, head
	}
	return commit, nil
}

// raceBrief is what an attempt's worker is told about the race.
func raceBrief(race *core.SuperAgentTicketRace) string {
	brief := fmt.Sprintf("RACE: this is attempt %d of %d at this ticket. Other workers try the same ticket at the same time, each in its own working directory, and the router keeps the best result, judged by DONE WHEN and by the change itself. Work only in your own working directory, commit on your branch, and do not push, merge or open a pull request: only the winning branch is used.", race.Attempt, race.Of)
	if race.Approach != "" {
		brief += "\nYOUR APPROACH (the router chose a different one for each attempt; follow it unless it cannot work, and then say why in your report):\n" + race.Approach
	}
	return brief
}

// raceTargets points dependencies on a decided race at its winner. A race
// not yet decided stays named: its dependants wait until it is.
func (s *Service) raceTargets(ctx context.Context, agentID string, dependsOn []string, base string) ([]string, string) {
	winner := func(id string) string {
		if !isRaceID(id) {
			return id
		}
		attempts := s.loadRace(ctx, agentID, id)
		if len(attempts) > 0 && attempts[0].Race.State == core.SuperAgentRaceDecided && attempts[0].Race.Winner != "" {
			return attempts[0].Race.Winner
		}
		return strings.TrimSpace(id)
	}
	var out []string
	for _, id := range dependsOn {
		out = append(out, winner(id))
	}
	return out, winner(base)
}

// raceStatus is a race's status as a dependency: its winner's once it is
// decided, and queued until then.
func (s *Service) raceStatus(ctx context.Context, agentID, raceID string) (string, error) {
	attempts := s.loadRace(ctx, agentID, raceID)
	if len(attempts) == 0 {
		return "", fmt.Errorf("race %q is not one of this Super Agent's races", raceID)
	}
	race := attempts[0].Race
	if race.State != core.SuperAgentRaceDecided {
		return core.SuperAgentTicketQueued, nil
	}
	for _, attempt := range attempts {
		if attempt.ID == race.Winner {
			return attempt.Status, nil
		}
	}
	return core.SuperAgentTicketStopped, nil
}

// loadRace returns a race's attempts in order, as far as they exist yet.
func (s *Service) loadRace(ctx context.Context, agentID, raceID string) []core.SuperAgentTicket {
	lead, err := s.store.GetSuperAgentTicket(ctx, raceLead(raceID))
	if err != nil || lead == nil || lead.SuperAgentID != agentID || lead.Race == nil || lead.Race.ID != strings.TrimSpace(raceID) {
		return nil
	}
	out := []core.SuperAgentTicket{*lead}
	for _, id := range lead.Race.Attempts[1:] {
		if attempt, err := s.store.GetSuperAgentTicket(ctx, id); err == nil && attempt != nil && attempt.Race != nil {
			out = append(out, *attempt)
		}
	}
	return out
}

// mutateRace changes every attempt of a race in the same way.
func (s *Service) mutateRace(ctx context.Context, attempts []core.SuperAgentTicket, change func(ticket *core.SuperAgentTicket)) error {
	var problems []error
	for _, attempt := range attempts {
		if err := s.mutateTicket(ctx, attempt.ID, func(current *core.SuperAgentTicket) error {
			if current.Race != nil {
				change(current)
			}
			return nil
		}); err != nil {
			problems = append(problems, err)
		}
	}
	return errors.Join(problems...)
}

// ---- when a race is judged ----

// raceTurnEnded is called when an attempt's turn ends, ready or failed. It
// reports whether the Ticket is an attempt of a race not yet decided, whose
// turn wakes no one on its own: the race is judged once it can be, and a
// turn that ends after the brain was asked to judge is told as such.
func (s *Service) raceTurnEnded(ctx context.Context, agent core.SuperAgent, ticket core.SuperAgentTicket) bool {
	if !raceOpen(ticket) {
		return false
	}
	if ticket.Race.State == core.SuperAgentRaceRacing {
		s.checkRace(ctx, agent, ticket.Race.ID)
		return true
	}
	if err := s.lateRaceTurn(ctx, agent, ticket); err != nil && ctx.Err() == nil {
		s.log.Error("tell the brain about a race attempt's turn", "ticket", ticket.ID, "err", err)
	}
	return true
}

// raceAttemptStopped checks a race again after one of its attempts was
// stopped, which may leave every attempt finished. It runs apart from the
// stop, which holds the service's lock.
func (s *Service) raceAttemptStopped(ctx context.Context, ticket core.SuperAgentTicket) {
	if ticket.Race == nil || ticket.Race.State != core.SuperAgentRaceRacing {
		return
	}
	ctx = context.WithoutCancel(ctx)
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		agent, err := s.store.GetSuperAgent(ctx, ticket.SuperAgentID)
		if err != nil || agent == nil || !agent.Enabled {
			return
		}
		s.checkRace(ctx, s.withWorkerRuntimes(ctx, *agent), ticket.Race.ID)
	}()
}

// checkRaces judges the races whose deadline passed with an attempt ready,
// and any whose attempts all finished while nothing was watching, such as
// across a restart. It runs in the routing pass, at most every
// raceCheckInterval, and judges in the background.
func (s *Service) checkRaces(ctx context.Context) {
	now := s.now()
	s.races.mu.Lock()
	due := now.Sub(s.races.checked) >= raceCheckInterval
	if due {
		s.races.checked = now
	}
	s.races.mu.Unlock()
	if !due {
		return
	}
	tickets, err := s.store.ListSuperAgentTicketsByStatus(ctx, core.SuperAgentTicketQueued, core.SuperAgentTicketRunning, core.SuperAgentTicketReady, core.SuperAgentTicketFailed)
	if err != nil {
		if ctx.Err() == nil {
			s.log.Warn("list tickets for races", "err", err)
		}
		return
	}
	seen := map[string]bool{}
	for _, ticket := range tickets {
		if ticket.Race == nil || ticket.Race.State != core.SuperAgentRaceRacing || seen[ticket.Race.ID] {
			continue
		}
		seen[ticket.Race.ID] = true
		agentID, raceID := ticket.SuperAgentID, ticket.Race.ID
		if judgeReason(s.loadRace(ctx, agentID, raceID), now) == "" {
			continue
		}
		agent, err := s.store.GetSuperAgent(ctx, agentID)
		if err != nil || agent == nil || !agent.Enabled {
			continue
		}
		run := s.withWorkerRuntimes(ctx, *agent)
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			s.checkRace(ctx, run, raceID)
		}()
	}
}

// judgeReason says why a racing race can be judged now, or "".
func judgeReason(attempts []core.SuperAgentTicket, now time.Time) string {
	if len(attempts) == 0 || attempts[0].Race.State != core.SuperAgentRaceRacing {
		return ""
	}
	finished, ready := 0, 0
	for _, attempt := range attempts {
		switch attempt.Status {
		case core.SuperAgentTicketReady:
			ready++
			finished++
		case core.SuperAgentTicketFailed, core.SuperAgentTicketStopped:
			finished++
		}
	}
	switch {
	case finished == attempts[0].Race.Of:
		return raceAllFinished
	case ready > 0 && !now.Before(attempts[0].Race.Deadline):
		return raceDeadline
	}
	return ""
}

// checkRace puts a race to the brain once it can be judged, once: one
// caller at a time judges it, and its event's dedupe key keeps a second
// one, such as after a restart, from being stored.
func (s *Service) checkRace(ctx context.Context, agent core.SuperAgent, raceID string) {
	if reason := judgeReason(s.loadRace(ctx, agent.ID, raceID), s.now()); reason == "" {
		return
	}
	s.races.mu.Lock()
	if s.races.judging[raceID] {
		s.races.mu.Unlock()
		return
	}
	if s.races.judging == nil {
		s.races.judging = map[string]bool{}
	}
	s.races.judging[raceID] = true
	s.races.mu.Unlock()
	defer func() {
		s.races.mu.Lock()
		delete(s.races.judging, raceID)
		s.races.mu.Unlock()
	}()
	// Read again: another caller may have judged it in between.
	attempts := s.loadRace(ctx, agent.ID, raceID)
	reason := judgeReason(attempts, s.now())
	if reason == "" {
		return
	}
	if err := s.judgeRace(ctx, agent, attempts, reason); err != nil && ctx.Err() == nil {
		s.log.Error("put a race to the brain", "race", raceID, "err", err)
	}
}

// judgeRace gathers the evidence, has a reviewer compare the candidates when
// the agent has a review framework, and wakes the brain once.
func (s *Service) judgeRace(ctx context.Context, agent core.SuperAgent, attempts []core.SuperAgentTicket, because string) error {
	race := *attempts[0].Race
	var comparison *core.SuperAgentAutoReview
	compared := ""
	if agent.ReviewRuntime != "" {
		comparison, compared = s.compareAttempts(ctx, agent, attempts)
	}
	text := s.raceUpdate(ctx, race, attempts, because, compared)
	subject := attempts[0]
	if index := slices.IndexFunc(attempts, func(ticket core.SuperAgentTicket) bool { return ticket.Status == core.SuperAgentTicketReady }); index >= 0 {
		subject = attempts[index]
	}
	if err := s.insertAgentMuxEvent(ctx, agent, subject, core.SuperAgentTriggerTicketUpdate, "Race ready to judge: "+race.Title, text, subject.Reply, "race:"+race.ID+":judge"); err != nil {
		return err
	}
	now := s.now().UTC()
	return s.mutateRace(ctx, attempts, func(ticket *core.SuperAgentTicket) {
		if ticket.Race.State == core.SuperAgentRaceRacing {
			ticket.Race.State, ticket.Race.JudgingAt, ticket.Race.JudgedBecause = core.SuperAgentRaceJudging, now, because
			ticket.Race.Comparison = comparison
		}
	})
}

var checkCommand = regexp.MustCompile("`([^`\n]+)`")

// raceChecks are the commands the criteria name, in backticks.
func raceChecks(doneWhen []string) []string {
	var out []string
	for _, criterion := range doneWhen {
		for _, match := range checkCommand.FindAllStringSubmatch(criterion, -1) {
			if command := strings.TrimSpace(match[1]); command != "" && !slices.Contains(out, command) && len(out) < maxRaceChecks {
				out = append(out, command)
			}
		}
	}
	return out
}

// raceUpdate is the ticket update that asks the brain to judge a race.
func (s *Service) raceUpdate(ctx context.Context, race core.SuperAgentTicketRace, attempts []core.SuperAgentTicket, because, compared string) string {
	var text strings.Builder
	ready := 0
	for _, attempt := range attempts {
		if attempt.Status == core.SuperAgentTicketReady {
			ready++
		}
	}
	if because == raceAllFinished {
		fmt.Fprintf(&text, "Race %s %q can be judged: all %d attempts finished, %d of them ready.\n", race.ID, race.Title, race.Of, ready)
	} else {
		fmt.Fprintf(&text, "Race %s %q can be judged: its deadline passed with %d of %d attempts ready. The others keep running until you pick, and AgentMux tells you if one finishes first.\n", race.ID, race.Title, ready, race.Of)
	}
	lead := attempts[0]
	if race.BaseCommit != "" {
		fmt.Fprintf(&text, "Every local attempt started from commit %s.", race.BaseCommit)
	}
	text.WriteString(" They share these criteria:\n")
	for index, criterion := range lead.DoneWhen {
		fmt.Fprintf(&text, "%d. %s\n", index+1, criterion)
	}
	if checks := raceChecks(lead.DoneWhen); len(checks) > 0 {
		who := "Run them in each ready attempt's work/ before you pick"
		if compared != "" {
			who = "The comparison below ran them in each local candidate's copy"
		}
		fmt.Fprintf(&text, "Check commands the criteria name: %s. %s.\n", strings.Join(checks, "; "), who)
	}
	for _, attempt := range attempts {
		r := attempt.Race
		fmt.Fprintf(&text, "\nATTEMPT %d: %s, worker %s, %s", r.Attempt, attempt.ID, attempt.Worker.ID, attempt.Status)
		if r.Approach != "" {
			fmt.Fprintf(&text, "\nApproach: %s", oneLine(r.Approach, 400))
		}
		switch attempt.Status {
		case core.SuperAgentTicketReady:
			text.WriteString("\n" + s.attemptEvidence(ctx, attempt))
			fmt.Fprintf(&text, "\nWorker's report:\n%s\n", truncateRunes(strings.TrimSpace(attempt.Output), maxRaceReportRunes))
		case core.SuperAgentTicketFailed:
			fmt.Fprintf(&text, ": %s\n", oneLine(attempt.Error, 400))
		case core.SuperAgentTicketStopped:
			fmt.Fprintf(&text, ": %s\n", oneLine(attempt.StopReason, 400))
		default:
			text.WriteString(": still working\n")
		}
	}
	if compared != "" {
		text.WriteString("\n" + compared + "\n")
	}
	fmt.Fprintf(&text, "\nJudge the race with one pick action, from this evidence and the files, not from what the reports claim:\n"+
		`{"action":"pick","race_id":%q,"verdict":"accepted","ticket_id":"<the winner>","checks":[{"criterion":"…","met":true,"evidence":"…"}],"why":{"<each other ready attempt>":"why it lost"}}`+"\n"+
		`"accepted" needs every criterion met by the winner. When none passes, give "rework" with the closest attempt as ticket_id and the gaps (it continues alone and goes back to its worker), or "needs_user" with a note saying what a person must decide. The winner carries on as the ticket for this work; the others are stopped and their worktrees archived. Tickets that named %s in depends_on or base_ticket start from the winner.`+"\n", race.ID, race.ID)
	return text.String()
}

// attemptEvidence is where a ready attempt's work is and what it changed.
func (s *Service) attemptEvidence(ctx context.Context, attempt core.SuperAgentTicket) string {
	if attempt.Worker.HostID != "" {
		return fmt.Sprintf("No diff: its files are on %s, which AgentMux cannot read from here, and its worktree was cut from that machine's checkout. Judge it from its report, or attach to it to ask its worker for its diff and check results before you pick.", s.machineLabel(attempt.Worker.HostID))
	}
	folder := ticketsDirName + "/" + attempt.ID
	placement, _ := s.placeTicket(ctx, attempt)
	if placement.ConversationDir == "" {
		return "Folder: " + folder + "."
	}
	work := placement.ConversationDir
	if _, err := git(ctx, work, "rev-parse", "--is-inside-work-tree"); err != nil {
		return fmt.Sprintf("Folder: %s; its work/ is not a git worktree, so compare its files.", folder)
	}
	branch, _ := git(ctx, work, "rev-parse", "--abbrev-ref", "HEAD")
	line := fmt.Sprintf("Folder: %s; work/ is its worktree on branch %s.", folder, branch)
	base := attempt.Race.BaseCommit
	if base == "" {
		return line
	}
	stat, err := git(ctx, work, "diff", "--no-color", "--no-ext-diff", "--stat", base)
	if err != nil {
		return line
	}
	commits, _ := git(ctx, work, "log", "--oneline", "-n", "10", base+"..HEAD")
	untracked, _ := git(ctx, work, "ls-files", "--others", "--exclude-standard")
	line += "\nCommits since the base:\n" + firstNonEmpty(commits, "(none)")
	line += "\nChange against the base (git diff --stat " + base + "):\n" + firstNonEmpty(truncateRunes(stat, maxRaceStatRunes), "(no change to tracked files)")
	if untracked != "" {
		line += fmt.Sprintf("\nUntracked files: %d", len(strings.Split(untracked, "\n")))
	}
	return line
}

// lateRaceTurn tells the brain that an attempt finished a turn after the
// race was put to it: a straggler after the deadline, or one it asked
// something with attach. The race is not judged again.
func (s *Service) lateRaceTurn(ctx context.Context, agent core.SuperAgent, ticket core.SuperAgentTicket) error {
	race := ticket.Race
	var text strings.Builder
	if ticket.Status == core.SuperAgentTicketFailed {
		fmt.Fprintf(&text, "Attempt %d of race %s %q (%s) failed while the race waits for your pick: %s\n", race.Attempt, race.ID, race.Title, ticket.ID, ticket.Error)
	} else {
		fmt.Fprintf(&text, "Attempt %d of race %s %q (%s) finished a turn while the race waits for your pick.\n", race.Attempt, race.ID, race.Title, ticket.ID)
		text.WriteString(s.attemptEvidence(ctx, ticket) + "\n")
		fmt.Fprintf(&text, "\nWorker's report:\n%s\n", truncateRunes(strings.TrimSpace(ticket.Output), maxReportRunes))
	}
	fmt.Fprintf(&text, "\nJudge race %s with one pick action when you have what you need.\n", race.ID)
	return s.insertAgentMuxEvent(ctx, agent, ticket, core.SuperAgentTriggerTicketUpdate, "Race attempt update: "+race.Title, text.String(), ticket.Reply, "race:"+race.ID+":turn:"+ticket.ID+":"+uuid.NewString())
}

// ---- the comparison reviewer ----

// raceCandidate is one local attempt the comparison reviewer sees.
type raceCandidate struct {
	ticket   core.SuperAgentTicket
	snapshot *reviewSnapshot
	diff     string
}

// compareAttempts has a fresh read-only reviewer compare the ready local
// attempts side by side, each in a detached copy as an independent review
// would see it, with the criteria and nothing the workers said. It returns
// the record and the text the update carries.
func (s *Service) compareAttempts(ctx context.Context, agent core.SuperAgent, attempts []core.SuperAgentTicket) (*core.SuperAgentAutoReview, string) {
	reviewCtx, cancel := context.WithTimeout(ctx, independentReviewTime)
	defer cancel()
	record := &core.SuperAgentAutoReview{Runtime: agent.ReviewRuntime, Count: -1, Blocking: -1}
	var candidates []raceCandidate
	var unseen []core.SuperAgentTicket
	defer func() {
		for _, candidate := range candidates {
			if err := candidate.snapshot.remove(); err != nil {
				s.log.Warn("remove race review copy", "ticket", candidate.ticket.ID, "err", err)
			}
		}
	}()
	for _, attempt := range attempts {
		if attempt.Status != core.SuperAgentTicketReady {
			continue
		}
		placement, _ := s.placeTicket(reviewCtx, attempt)
		folder := s.existingTicketDir(attempt)
		if !reviewable(reviewCtx, agent, attempt, placement) || folder == "" {
			unseen = append(unseen, attempt)
			continue
		}
		snapshot, err := takeSnapshot(reviewCtx, placement.ConversationDir, filepath.Join(folder, reviewSnapshotName), filepath.Join(folder, reviewSnapshotIndexName))
		if err != nil {
			s.log.Warn("copy a race attempt for comparison", "ticket", attempt.ID, "err", err)
			unseen = append(unseen, attempt)
			continue
		}
		snapshot.base = s.reviewBase(reviewCtx, attempt, snapshot)
		candidates = append(candidates, raceCandidate{ticket: attempt, snapshot: snapshot})
	}
	if len(candidates) == 0 {
		return nil, ""
	}
	var err error
	for index := range candidates {
		if candidates[index].diff, err = candidates[index].snapshot.diff(reviewCtx); err != nil {
			break
		}
		candidates[index].diff = truncateRunes(candidates[index].diff, maxReviewDiffRunes/len(candidates))
	}
	answer := ""
	if err == nil {
		var reviewer core.SuperAgentWorker
		if reviewer, err = s.ensureReviewer(reviewCtx, agent); err == nil {
			conversation := fmt.Sprintf("superagent-race-%s-%d", attempts[0].Race.ID, s.now().UnixNano())
			answer, err = s.workers.Run(reviewCtx, reviewer, conversation, comparisonPrompt(attempts[0], candidates, unseen), RunOptions{Dir: candidates[0].snapshot.dir})
			if err != nil {
				err = fmt.Errorf("the reviewer failed: %w", err)
			}
		}
	}
	record.At = s.now().UTC()
	if err != nil {
		record.Error = err.Error()
		s.log.Warn("race comparison failed", "race", attempts[0].Race.ID, "err", err)
		return record, fmt.Sprintf("Comparison (%s) could not run: %s", record.Runtime, record.Error)
	}
	record.Findings = truncateRunes(strings.TrimSpace(answer), maxReviewFindingsRunes)
	var ids []string
	for _, candidate := range candidates {
		ids = append(ids, candidate.ticket.ID)
	}
	text := fmt.Sprintf("Comparison by a fresh %s reviewer that saw only the criteria and the changes of %s, not the workers' reports:\n%s", record.Runtime, strings.Join(ids, ", "), record.Findings)
	if len(unseen) > 0 {
		var names []string
		for _, attempt := range unseen {
			names = append(names, attempt.ID)
		}
		text += "\nThe reviewer did not see " + strings.Join(names, ", ") + ", whose files it could not copy here; judge them from the evidence above."
	}
	return record, text
}

// comparisonPrompt is all the comparison reviewer is told: the work as the
// brain asked for it, each attempt's approach and change, and where its
// copy is.
func comparisonPrompt(lead core.SuperAgentTicket, candidates []raceCandidate, unseen []core.SuperAgentTicket) string {
	var prompt strings.Builder
	prompt.WriteString(`You are an independent reviewer in AgentMux. Several agents each tried the same work, described below, in copies of their own. You are given what they were asked to do and each one's change, not their reasoning or their own account of the work, so check every claim yourself.

Each candidate's copy is a disposable directory listed below; its HEAD is the change and the commit named beside it is where it started. Read any file and run read-only checks and tests in each copy. Do not commit, push, switch branches or change anything remote: the copies are deleted after the review.

- For each candidate, say for each criterion whether it is met, with the evidence: a command and its result, or path:line. Run every command under CHECKS in each candidate's copy and give its result.
- Then list the problems each change introduced, one per line: "- [P0] path:line: what is wrong and why." P0 blocks, P1 is likely wrong or untested, P2 is minor.
- End with a ranking, best first, one line per candidate: "1. <ticket id>: why". A candidate that leaves a criterion unmet ranks below every one that meets them all.
- Answer directly. Ask nothing and wait for nothing.
`)
	prompt.WriteString("\nTICKET: " + lead.Race.Title + "\n")
	if lead.Instructions != "" {
		prompt.WriteString("\nWHAT EACH WAS ASKED TO DO:\n" + lead.Instructions + "\n")
	}
	prompt.WriteString("\nDONE WHEN:\n")
	for index, criterion := range lead.DoneWhen {
		fmt.Fprintf(&prompt, "%d. %s\n", index+1, criterion)
	}
	if checks := raceChecks(lead.DoneWhen); len(checks) > 0 {
		prompt.WriteString("\nCHECKS:\n")
		for _, check := range checks {
			prompt.WriteString("- " + check + "\n")
		}
	}
	for _, candidate := range candidates {
		race := candidate.ticket.Race
		fmt.Fprintf(&prompt, "\nCANDIDATE %s (attempt %d of %d), copy at %s, started at %s\n", candidate.ticket.ID, race.Attempt, race.Of, candidate.snapshot.dir, candidate.snapshot.base)
		if race.Approach != "" {
			prompt.WriteString("Approach it was asked to take: " + race.Approach + "\n")
		}
		prompt.WriteString("THE CHANGE:\n" + candidate.diff + "\n")
	}
	if len(unseen) > 0 {
		fmt.Fprintf(&prompt, "\n%d other attempt(s) finished where you cannot see them. Rank only the candidates above.\n", len(unseen))
	}
	return prompt.String()
}

// ---- picking ----

// preflightPick checks a pick against the host's records: the race is this
// agent's, on the event's thread and waiting for a pick, the winner is a
// ready attempt of it, and every other ready attempt has a reason it lost.
func (s *Service) preflightPick(ctx context.Context, agent core.SuperAgent, trigger core.SuperAgentTrigger, action routerAction, picked map[string]bool) error {
	raceID := strings.TrimSpace(action.RaceID)
	attempts := s.loadRace(ctx, agent.ID, raceID)
	if len(attempts) == 0 {
		return fmt.Errorf("race %q is not one of this Super Agent's races", raceID)
	}
	race := attempts[0].Race
	if attempts[0].ThreadKey != trigger.ThreadKey {
		return fmt.Errorf("race %s is not on this event's thread; pick its winner on its own thread, when AgentMux asks you to judge it", raceID)
	}
	if picked[raceID] {
		return fmt.Errorf("race %s is picked twice in one answer", raceID)
	}
	picked[raceID] = true
	switch race.State {
	case core.SuperAgentRaceRacing:
		return fmt.Errorf("race %s is still racing: AgentMux asks you to judge it once every attempt has finished or its deadline passes with one ready", raceID)
	case core.SuperAgentRaceDecided:
		return fmt.Errorf("race %s was already decided: %s won", raceID, race.Winner)
	}
	if reviewVerdict(action) == core.SuperAgentReviewNeedsUser {
		return nil
	}
	winner := strings.TrimSpace(action.TicketID)
	index := slices.IndexFunc(attempts, func(ticket core.SuperAgentTicket) bool { return ticket.ID == winner })
	if index < 0 {
		return fmt.Errorf("ticket %s is not an attempt of race %s", winner, raceID)
	}
	if attempts[index].Status != core.SuperAgentTicketReady {
		return fmt.Errorf("attempt %s is %s; pick a ready attempt, or answer needs_user", winner, attempts[index].Status)
	}
	for id := range action.Why {
		if !slices.ContainsFunc(attempts, func(ticket core.SuperAgentTicket) bool { return ticket.ID == id }) {
			return fmt.Errorf("why names %s, which is not an attempt of race %s", id, raceID)
		}
	}
	for _, attempt := range attempts {
		if attempt.ID != winner && attempt.Status == core.SuperAgentTicketReady && strings.TrimSpace(action.Why[attempt.ID]) == "" {
			return fmt.Errorf(`give "why" for %s: every ready attempt that does not win needs a reason it lost, which is kept on it`, attempt.ID)
		}
	}
	return nil
}

// pickOutcome is what a pick did besides its record.
type pickOutcome struct {
	reviewOutcome
	winner string
	losers []string
}

// pick carries out a checked pick. The winner's review is recorded as a
// review would be, which for rework sends it back with the gaps. The losers
// are stopped with why they lost, their worktrees archived and removed, and
// queued Tickets that waited for the race are pointed at the winner.
func (s *Service) pick(ctx context.Context, agent core.SuperAgent, trigger core.SuperAgentTrigger, action routerAction) (pickOutcome, error) {
	raceID := strings.TrimSpace(action.RaceID)
	attempts := s.loadRace(ctx, agent.ID, raceID)
	if len(attempts) == 0 {
		return pickOutcome{}, fmt.Errorf("race %q is not one of this Super Agent's races", raceID)
	}
	race := *attempts[0].Race
	if race.State != core.SuperAgentRaceJudging && race.State != core.SuperAgentRaceNeedsUser {
		return pickOutcome{}, conflictError(fmt.Sprintf("race %s is %s and cannot be picked now", raceID, race.State))
	}
	defer func() {
		// The brain has taken every attempt's report.
		for _, attempt := range attempts {
			s.reported(ctx, attempt.ID)
		}
	}()
	note := strings.TrimSpace(action.Note)
	if reviewVerdict(action) == core.SuperAgentReviewNeedsUser {
		err := s.mutateRace(ctx, attempts, func(ticket *core.SuperAgentTicket) {
			ticket.Race.State = core.SuperAgentRaceNeedsUser
		})
		notice := fmt.Sprintf("None of the %d attempts at “%s” is good enough yet, so it needs a decision from you: %s", race.Of, race.Title, note)
		return pickOutcome{reviewOutcome: reviewOutcome{notice: notice}}, err
	}
	winner := strings.TrimSpace(action.TicketID)
	review := action
	review.Action, review.TicketID = actionReview, winner
	outcome, err := s.review(ctx, trigger, winner, review)
	if err != nil {
		return pickOutcome{}, err
	}
	if outcome.refused != "" {
		err := s.mutateRace(ctx, attempts, func(ticket *core.SuperAgentTicket) {
			ticket.Race.State = core.SuperAgentRaceNeedsUser
		})
		return pickOutcome{reviewOutcome: outcome}, err
	}
	now := s.now().UTC()
	reasons := map[string]string{}
	var losers []core.SuperAgentTicket
	for _, attempt := range attempts {
		if attempt.ID == winner {
			continue
		}
		reason := strings.TrimSpace(action.Why[attempt.ID])
		switch {
		case reason != "":
		case attempt.Status == core.SuperAgentTicketFailed:
			reason = "it failed: " + oneLine(attempt.Error, 300)
		case attempt.Status == core.SuperAgentTicketStopped:
			reason = "it was stopped: " + oneLine(attempt.StopReason, 300)
		default:
			reason = "it had not finished when the race was decided"
		}
		reasons[attempt.ID] = truncateRunes(reason, maxWhyRunes)
		losers = append(losers, attempt)
	}
	won := firstNonEmpty(note, "it met the criteria best")
	if reviewVerdict(action) == core.SuperAgentReviewRework {
		won = "closest to the criteria; it continues alone and was sent back with the gaps"
		if note != "" {
			won += ": " + note
		}
	}
	err = s.mutateRace(ctx, attempts, func(ticket *core.SuperAgentTicket) {
		ticket.Race.State, ticket.Race.Winner, ticket.Race.DecidedAt = core.SuperAgentRaceDecided, winner, now
		if ticket.ID == winner {
			ticket.Race.Outcome, ticket.Race.Reason = core.SuperAgentRaceWon, won
			ticket.Title = ticket.Race.Title
			return
		}
		ticket.Race.Outcome, ticket.Race.Reason = core.SuperAgentRaceLost, reasons[ticket.ID]
	})
	if err != nil {
		return pickOutcome{}, err
	}
	result := pickOutcome{reviewOutcome: outcome, winner: winner}
	for _, loser := range losers {
		result.losers = append(result.losers, loser.ID)
		if loser.Status == core.SuperAgentTicketStopped {
			continue
		}
		if err := s.stopTicket(ctx, loser.ID, fmt.Sprintf("lost race %s to %s: %s", raceID, winner, reasons[loser.ID])); err != nil && !errors.Is(err, ErrConflict) {
			s.log.Warn("stop a losing race attempt", "ticket", loser.ID, "err", err)
		}
	}
	s.followWinner(ctx, agent.ID, race, winner)
	s.archiveLosers(losers)
	return result, nil
}

// followWinner points queued Tickets that named the race at its winner, and
// tells their workers which attempt that is.
func (s *Service) followWinner(ctx context.Context, agentID string, race core.SuperAgentTicketRace, winner string) {
	queued, err := s.store.ListSuperAgentTicketsByStatus(ctx, core.SuperAgentTicketQueued)
	if err != nil {
		s.log.Warn("list tickets waiting for a race", "race", race.ID, "err", err)
		return
	}
	for _, ticket := range queued {
		if ticket.SuperAgentID != agentID || (!slices.Contains(ticket.DependsOn, race.ID) && ticket.BaseTicket != race.ID) {
			continue
		}
		err := s.mutateTicket(ctx, ticket.ID, func(current *core.SuperAgentTicket) error {
			for index, id := range current.DependsOn {
				if id == race.ID {
					current.DependsOn[index] = winner
				}
			}
			if current.BaseTicket == race.ID {
				current.BaseTicket = winner
			}
			home, _ := s.homeDir(agentID)
			current.Inputs = append(current.Inputs, fmt.Sprintf("Race %s (%q) was won by ticket %s: read %s, and where this ticket builds on the race, build on that ticket's work.", race.ID, race.Title, winner, filepath.Join(home, ticketsDirName, winner, ticketResultFile)))
			return nil
		})
		if err != nil {
			s.log.Warn("point a ticket at a race's winner", "ticket", ticket.ID, "race", race.ID, "err", err)
		}
	}
	s.notify()
}

// archiveLosers saves what exists only in each local loser's worktree, its
// commits on no remote and its uncommitted changes, then removes the
// worktree through its repository, whose branch stays. It waits for a
// stopped turn to end first, in the background.
func (s *Service) archiveLosers(losers []core.SuperAgentTicket) {
	var local []core.SuperAgentTicket
	for _, loser := range losers {
		if loser.Worker.HostID == "" {
			local = append(local, loser)
		}
	}
	if len(local) == 0 {
		return
	}
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		ctx, cancel := context.WithTimeout(context.Background(), raceTurnEndWait+ticketFolderRemoveWait)
		defer cancel()
		for _, loser := range local {
			if !s.awaitTurnEnd(ctx, loser) {
				s.log.Info("a losing race attempt is still running; the worktree sweep removes it later", "ticket", loser.ID)
				continue
			}
			s.archiveLoser(ctx, loser)
		}
	}()
}

// awaitTurnEnd waits, up to raceTurnEndWait, until no turn of the Ticket runs.
func (s *Service) awaitTurnEnd(ctx context.Context, ticket core.SuperAgentTicket) bool {
	deadline := time.Now().Add(raceTurnEndWait)
	for {
		s.mu.Lock()
		_, running := s.running[ticket.SuperAgentID+"|"+ticket.ID]
		s.mu.Unlock()
		if !running {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(50 * time.Millisecond):
		}
	}
}

// archiveLoser archives and removes one loser's worktree. A work/ that is
// not a git worktree of its own is left to the usual sweep, which never
// deletes what is not committed.
func (s *Service) archiveLoser(ctx context.Context, loser core.SuperAgentTicket) {
	dir := s.existingTicketDir(loser)
	if dir == "" {
		return
	}
	work := filepath.Join(dir, ticketWorkDir)
	if info, err := os.Lstat(work); err != nil || !info.IsDir() {
		return
	}
	top, err := git(ctx, work, "rev-parse", "--show-toplevel")
	if err != nil || filepath.Clean(top) != filepath.Clean(evalPath(work)) {
		return
	}
	branch, _ := git(ctx, work, "rev-parse", "--abbrev-ref", "HEAD")
	common, _ := git(ctx, work, "rev-parse", "--path-format=absolute", "--git-common-dir")
	_, archive, err := s.ticketFolderPaths(TicketFolderRequest{OwnerID: loser.SuperAgentID, TicketID: loser.ID})
	if err != nil {
		s.log.Warn("archive a losing race attempt", "ticket", loser.ID, "err", err)
		return
	}
	archive = strings.TrimSuffix(archive, ".tar.gz") + ".race.tar.gz"
	if err := os.MkdirAll(filepath.Dir(archive), 0o755); err != nil {
		s.log.Warn("archive a losing race attempt", "ticket", loser.ID, "err", err)
		return
	}
	removal, err := workspace.RemoveTicketFolder(ctx, work, archive)
	if err != nil || !removal.Removed {
		s.log.Warn("archive a losing race attempt", "ticket", loser.ID, "dir", work, "err", err)
		return
	}
	s.log.Info("archived and removed a losing race attempt's worktree", "ticket", loser.ID, "archive", removal.Archive, "commits", removal.Commits, "patches", removal.Patches)
	repository := filepath.Dir(common)
	saved := "Nothing needed saving: its commits are on a remote or in the branch."
	if removal.Archive != "" {
		saved = fmt.Sprintf("Its unpushed commits (%d) and uncommitted changes were saved in %s.", removal.Commits, removal.Archive)
	}
	s.appendTicketLog(loser, ticketResultFile, fmt.Sprintf("Its worktree was removed after it lost the race. Its branch %s stays in %s. %s", branch, repository, saved))
	if err := s.mutateTicket(ctx, loser.ID, func(current *core.SuperAgentTicket) error {
		if current.Race != nil {
			current.Race.Archive = removal.Archive
		}
		return nil
	}); err != nil {
		s.log.Warn("record a losing race attempt's archive", "ticket", loser.ID, "err", err)
	}
}

// evalPath resolves links in a path, such as /var to /private/var, so it
// compares with what git prints.
func evalPath(path string) string {
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		return resolved
	}
	return path
}

// ---- what the brain is shown ----

// raceLine is an attempt's place in its race, as OPEN TICKETS shows it.
func raceLine(ticket core.SuperAgentTicket) string {
	race := ticket.Race
	if race == nil {
		return ""
	}
	line := fmt.Sprintf("attempt %d of %d in race %s, %s", race.Attempt, race.Of, race.ID, race.State)
	switch {
	case race.Outcome == core.SuperAgentRaceWon:
		line = fmt.Sprintf("won race %s", race.ID)
	case race.Outcome == core.SuperAgentRaceLost:
		line += ", lost to " + race.Winner + ": " + oneLine(race.Reason, 200)
	case race.State == core.SuperAgentRaceRacing:
		line += "; AgentMux asks you to judge it with pick once it can be judged"
	}
	return line
}
