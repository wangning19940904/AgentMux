package superagent

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/wangning19940904/AgentMux/core"
)

// TaskRow is one finished task as the history table lists it: the Tickets
// that belong together, grouped the way the Work page groups them, summed up
// in one line. Key is the id of its first Ticket.
type TaskRow struct {
	Key            string    `json:"key"`
	Title          string    `json:"title"`
	Requester      string    `json:"requester,omitempty"`
	SuperAgentID   string    `json:"super_agent_id"`
	SuperAgentName string    `json:"super_agent_name"`
	StartedAt      time.Time `json:"started_at"`
	EndedAt        time.Time `json:"ended_at"`
	Tally          TaskTally `json:"tally"`
}

// TaskTally counts a task's workers by state: its Tickets and the helpers
// their workers handed work to.
type TaskTally struct {
	Total   int `json:"total"`
	Running int `json:"running"`
	Queued  int `json:"queued"`
	Done    int `json:"done"`
	Failed  int `json:"failed"`
	Stopped int `json:"stopped"`
}

// TaskPage is one page of the finished tasks that match a query, newest
// first, and how many match in all.
type TaskPage struct {
	Tasks []TaskRow `json:"tasks"`
	Total int       `json:"total"`
}

// TaskQuery picks a page of finished tasks: Offset and Limit count tasks,
// AgentID keeps one agent's, and Query keeps those whose titles, requests,
// requesters or workers mention it.
type TaskQuery struct {
	Offset  int
	Limit   int
	Query   string
	AgentID string
}

const (
	DefaultTaskPage = 20
	// maxTaskPage lets a page across machines ask each for every task up
	// to the end of the page it shows.
	maxTaskPage = 1000
	// taskIndexRebuild is how often the index is read again in full, when
	// a page asks: supervision and helpers change a Ticket without a new
	// update time (quietlyMutateTicket), which moves at most a helper count.
	taskIndexRebuild = time.Hour
	// taskIndexOverlap is how far before the latest change seen the next
	// read starts, for writes that commit after a later one.
	taskIndexOverlap = 5 * time.Second
	taskRequestText  = 500
)

// ErrTaskNotFound is returned for a Ticket the task index does not hold.
var ErrTaskNotFound = errors.New("task not found")

// taskIndex holds what listing tasks needs of every Ticket on this machine,
// without outputs or instructions. Each read brings in what changed since
// the one before.
type taskIndex struct {
	mu           sync.Mutex
	tickets      map[string]*indexedTicket
	requests     map[string]indexedRequest
	timerTickets map[string]string
	// handoffs are events a router delivered to one Ticket about another:
	// event id to the Ticket it reached and the one it was about.
	handoffs      map[string][2]string
	ticketsSince  time.Time
	handoffsSince time.Time
	builtAt       time.Time
	groups        []taskGroup
	grouped       bool
}

type indexedTicket struct {
	id, agentID, triggerID, title, status string
	requester                             string
	// asked is true when a person's event started the Ticket, not one
	// AgentMux raised.
	asked        bool
	originTicket string
	base         string
	dependsOn    []string
	helpers      []string
	created      time.Time
	ended        time.Time
	search       string
}

// indexedRequest is what a Ticket needs of the event it came from.
type indexedRequest struct {
	actor, text, kind string
	ticketID, timerID string
}

type taskGroup struct {
	row     TaskRow
	tickets []string
	active  bool
	search  string
}

// TaskPage lists a page of the finished tasks on this machine.
func (s *Service) TaskPage(ctx context.Context, query TaskQuery) (*TaskPage, error) {
	if query.Limit <= 0 {
		query.Limit = DefaultTaskPage
	}
	query.Limit = min(query.Limit, maxTaskPage)
	query.Offset = max(query.Offset, 0)
	page := &TaskPage{Tasks: []TaskRow{}}
	agents, err := s.store.ListSuperAgents(ctx)
	if err != nil || len(agents) == 0 {
		return page, err
	}
	names := make(map[string]string, len(agents))
	for _, agent := range agents {
		names[agent.ID] = agent.Name
	}
	// A task with a follow-up still set or an event still with its router
	// is in hand, as the Work page shows it.
	inHand := map[string]bool{}
	for _, agent := range agents {
		timers, err := s.store.ListActiveSuperAgentTimers(ctx, agent.ID)
		if err != nil {
			return nil, err
		}
		for _, timer := range timers {
			inHand[timer.TicketID] = true
		}
	}
	pending, err := s.store.ListPendingSuperAgentTriggers(ctx, maxRoutingShown)
	if err != nil {
		return nil, err
	}
	for _, trigger := range pending {
		inHand[trigger.TicketID] = true
	}
	delete(inHand, "")

	index := &s.tasks
	index.mu.Lock()
	defer index.mu.Unlock()
	if err := s.refreshTaskIndex(ctx); err != nil {
		return nil, err
	}
	words := strings.Fields(strings.ToLower(query.Query))
	for _, group := range index.taskGroups() {
		name, known := names[group.row.SuperAgentID]
		if group.active || !known || (query.AgentID != "" && group.row.SuperAgentID != query.AgentID) {
			continue
		}
		if slices.ContainsFunc(group.tickets, func(id string) bool { return inHand[id] }) {
			continue
		}
		if slices.ContainsFunc(words, func(word string) bool { return !strings.Contains(group.search, word) }) {
			continue
		}
		if page.Total >= query.Offset && len(page.Tasks) < query.Limit {
			row := group.row
			row.SuperAgentName = name
			page.Tasks = append(page.Tasks, row)
		}
		page.Total++
	}
	return page, nil
}

// TaskWork is what the Work page shows of the task a Ticket belongs to:
// its Tickets in full, their requests, what reached their workers later and
// the follow-ups set for them.
func (s *Service) TaskWork(ctx context.Context, ticketID string) (*Work, error) {
	agents, err := s.store.ListSuperAgents(ctx)
	if err != nil {
		return nil, err
	}
	if len(agents) == 0 {
		return nil, ErrTaskNotFound
	}
	names := make(map[string]string, len(agents))
	for _, agent := range agents {
		names[agent.ID] = agent.Name
	}
	index := &s.tasks
	index.mu.Lock()
	if err := s.refreshTaskIndex(ctx); err != nil {
		index.mu.Unlock()
		return nil, err
	}
	var ids []string
	for _, group := range index.taskGroups() {
		if slices.Contains(group.tickets, ticketID) {
			ids = group.tickets
			break
		}
	}
	index.mu.Unlock()
	if ids == nil {
		return nil, ErrTaskNotFound
	}
	tickets := map[string]core.SuperAgentTicket{}
	for _, id := range ids {
		ticket, err := s.store.GetSuperAgentTicket(ctx, id)
		if err != nil {
			return nil, err
		}
		if ticket != nil {
			if _, known := names[ticket.SuperAgentID]; known {
				tickets[id] = *ticket
			}
		}
	}
	if len(tickets) == 0 {
		return nil, ErrTaskNotFound
	}
	work := &Work{Routing: []RoutingSummary{}, Tickets: []TicketSummary{}, Timers: []TimerSummary{}, Events: []WorkEvent{}}
	if err := s.historyWork(ctx, work, names, tickets); err != nil {
		return nil, err
	}
	return work, nil
}

// refreshTaskIndex brings the index up to date: the Tickets and handoffs
// that changed since the last read, the Tickets it holds as in hand, and in
// full now and then. The caller holds the index lock.
func (s *Service) refreshTaskIndex(ctx context.Context) error {
	index := &s.tasks
	now := s.now()
	if index.tickets == nil || now.Sub(index.builtAt) >= taskIndexRebuild {
		// Field by field: the lock is held.
		index.tickets, index.requests = map[string]*indexedTicket{}, map[string]indexedRequest{}
		index.timerTickets, index.handoffs = map[string]string{}, map[string][2]string{}
		index.ticketsSince, index.handoffsSince, index.builtAt = time.Time{}, time.Time{}, now
		index.groups, index.grouped = nil, false
	}
	changed, err := s.store.ListSuperAgentTicketsChangedSince(ctx, index.ticketsSince)
	if err != nil {
		return err
	}
	// A Ticket in hand is read again each time, so it is seen finishing
	// even when it was saved without a new update time.
	for id, ticket := range index.tickets {
		if ticket.status != core.SuperAgentTicketQueued && ticket.status != core.SuperAgentTicketRunning {
			continue
		}
		stored, err := s.store.GetSuperAgentTicket(ctx, id)
		if err != nil {
			return err
		}
		if stored == nil {
			delete(index.tickets, id)
			index.grouped = false
		} else {
			changed = append(changed, *stored)
		}
	}

	var missing []string
	for _, ticket := range changed {
		if _, known := index.requests[ticket.TriggerID]; ticket.TriggerID != "" && !known && !slices.Contains(missing, ticket.TriggerID) {
			missing = append(missing, ticket.TriggerID)
		}
	}
	found, err := s.store.ListSuperAgentTriggersByIDs(ctx, missing)
	if err != nil {
		return err
	}
	for _, trigger := range found {
		ticketID, timerID := "", ""
		if trigger.Kind != "" {
			ticketID, timerID = eventSubject(trigger)
		}
		index.requests[trigger.ID] = indexedRequest{
			actor: trigger.ActorName, text: truncateRunes(trigger.Text, taskRequestText), kind: trigger.Kind,
			ticketID: ticketID, timerID: timerID,
		}
	}
	for _, id := range missing {
		if _, known := index.requests[id]; !known {
			index.requests[id] = indexedRequest{}
		}
	}

	for _, ticket := range changed {
		request := index.requests[ticket.TriggerID]
		origin := request.ticketID
		if origin == "" && request.timerID != "" {
			ticketOf, known := index.timerTickets[request.timerID]
			if !known {
				timer, err := s.store.GetSuperAgentTimer(ctx, request.timerID)
				if err != nil {
					return err
				}
				if timer != nil {
					ticketOf = timer.TicketID
				}
				index.timerTickets[request.timerID] = ticketOf
			}
			origin = ticketOf
		}
		if origin == ticket.ID {
			origin = ""
		}
		entry := &indexedTicket{
			id: ticket.ID, agentID: ticket.SuperAgentID, triggerID: ticket.TriggerID, title: ticket.Title, status: ticket.Status,
			requester: firstNonEmpty(request.actor, ticket.Actor), asked: request.kind == "", originTicket: origin,
			base: ticket.BaseTicket, dependsOn: slices.Clone(ticket.DependsOn),
			created: firstNonZero(ticket.CreatedAt, ticket.UpdatedAt), ended: ticketTouched(ticket),
		}
		search := []string{ticket.Title, request.text, entry.requester, ticket.Worker.Label, ticket.Worker.AgentID, ticket.Worker.ID, ticket.ID}
		for _, helper := range ticket.Helpers {
			entry.helpers = append(entry.helpers, helper.Status)
			search = append(search, helper.Title, helper.WorkerID)
		}
		entry.search = strings.ToLower(strings.Join(search, "\n"))
		index.tickets[ticket.ID] = entry
		index.grouped = false
		if since := ticket.UpdatedAt.Add(-taskIndexOverlap); since.After(index.ticketsSince) {
			index.ticketsSince = since
		}
	}

	handed, err := s.store.ListSuperAgentTriggersWithDisposition(ctx, core.SuperAgentDispositionFollowUp, index.handoffsSince)
	if err != nil {
		return err
	}
	for _, trigger := range handed {
		if from, _ := eventSubject(trigger); from != "" && from != trigger.TicketID && trigger.TicketID != "" {
			if index.handoffs[trigger.ID] != [2]string{trigger.TicketID, from} {
				index.handoffs[trigger.ID] = [2]string{trigger.TicketID, from}
				index.grouped = false
			}
		}
		if since := trigger.UpdatedAt.Add(-taskIndexOverlap); since.After(index.handoffsSince) {
			index.handoffsSince = since
		}
	}
	return nil
}

// taskGroups sorts the indexed Tickets into tasks the way the Work page
// does: Tickets belong together when one came from, waits for, builds on or
// was sent the result of another, or when one event started both. The
// newest task comes first. The caller holds the index lock.
func (index *taskIndex) taskGroups() []taskGroup {
	if index.grouped {
		return index.groups
	}
	parent := make(map[string]string, len(index.tickets))
	for id := range index.tickets {
		parent[id] = id
	}
	var find func(string) string
	find = func(id string) string {
		if parent[id] != id {
			parent[id] = find(parent[id])
		}
		return parent[id]
	}
	join := func(a, b string) {
		if _, ok := parent[a]; !ok {
			return
		}
		if _, ok := parent[b]; !ok {
			return
		}
		parent[find(a)] = find(b)
	}
	firstOfEvent := map[string]string{}
	for id, ticket := range index.tickets {
		join(id, ticket.originTicket)
		join(id, ticket.base)
		for _, other := range ticket.dependsOn {
			join(id, other)
		}
		if ticket.triggerID == "" {
			continue
		}
		if first, seen := firstOfEvent[ticket.triggerID]; seen {
			join(id, first)
		} else {
			firstOfEvent[ticket.triggerID] = id
		}
	}
	for _, pair := range index.handoffs {
		join(pair[0], pair[1])
	}

	members := map[string][]*indexedTicket{}
	for id, ticket := range index.tickets {
		root := find(id)
		members[root] = append(members[root], ticket)
	}
	groups := make([]taskGroup, 0, len(members))
	for _, tickets := range members {
		slices.SortFunc(tickets, func(a, b *indexedTicket) int {
			if order := a.created.Compare(b.created); order != 0 {
				return order
			}
			return strings.Compare(a.id, b.id)
		})
		first := tickets[0]
		asked := first
		if index := slices.IndexFunc(tickets, func(ticket *indexedTicket) bool { return ticket.asked }); index >= 0 {
			asked = tickets[index]
		}
		group := taskGroup{row: TaskRow{
			Key: first.id, Title: first.title, Requester: asked.requester,
			SuperAgentID: first.agentID, StartedAt: first.created,
		}}
		var search []string
		for _, ticket := range tickets {
			group.tickets = append(group.tickets, ticket.id)
			search = append(search, ticket.search)
			if ticket.ended.After(group.row.EndedAt) {
				group.row.EndedAt = ticket.ended
			}
			group.row.Tally.count(ticket.status)
			for _, status := range ticket.helpers {
				group.row.Tally.count(status)
			}
		}
		group.active = group.row.Tally.Running+group.row.Tally.Queued > 0
		group.search = strings.Join(search, "\n")
		groups = append(groups, group)
	}
	slices.SortFunc(groups, func(a, b taskGroup) int {
		if order := b.row.StartedAt.Compare(a.row.StartedAt); order != 0 {
			return order
		}
		return strings.Compare(a.row.Key, b.row.Key)
	})
	index.groups, index.grouped = groups, true
	return groups
}

// count adds a worker in a state; a Ticket's ready and a helper's done are
// both done.
func (tally *TaskTally) count(status string) {
	tally.Total++
	switch status {
	case core.SuperAgentTicketRunning:
		tally.Running++
	case core.SuperAgentTicketQueued:
		tally.Queued++
	case core.SuperAgentTicketReady, "done":
		tally.Done++
	case core.SuperAgentTicketFailed:
		tally.Failed++
	case core.SuperAgentTicketStopped:
		tally.Stopped++
	}
}

func firstNonZero(values ...time.Time) time.Time {
	for _, value := range values {
		if !value.IsZero() {
			return value
		}
	}
	return time.Time{}
}
