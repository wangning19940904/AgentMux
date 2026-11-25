package superagent

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/wangning19940904/AgentMux/core"
)

// WorkHistory is a page of finished work on this machine, newest first, in
// the shape Work has, so a page can show it the way it shows the work in
// hand. Next reads the page after this one; it is empty after the last.
type WorkHistory struct {
	Work
	Next string `json:"next,omitempty"`
}

const (
	// DefaultHistoryPage and maxHistoryPage are how many finished Tickets a
	// page of history starts from; the Tickets their chains need join them.
	DefaultHistoryPage = 20
	maxHistoryPage     = 100
	// historyRequestLead is how long before its first Ticket the events of
	// a page are read from, for the requests that started them.
	historyRequestLead = time.Hour
	maxHistoryTimers   = 200
)

// ErrBadHistoryCursor is returned for a cursor WorkHistory did not write.
var ErrBadHistoryCursor = errors.New("invalid history cursor")

// WorkHistory lists the Tickets of every agent here that are no longer in
// hand, the newest first, a page at a time: after is the Next of the page
// before, or empty for the first. Each Ticket comes with its request, what
// reached its worker later, the follow-ups set for it and the Tickets its
// chain needs, which may include some in hand.
func (s *Service) WorkHistory(ctx context.Context, after string, limit int) (*WorkHistory, error) {
	if limit <= 0 {
		limit = DefaultHistoryPage
	}
	limit = min(limit, maxHistoryPage)
	afterCreated, afterID, err := parseHistoryCursor(after)
	if err != nil {
		return nil, err
	}
	history := &WorkHistory{Work: Work{Routing: []RoutingSummary{}, Tickets: []TicketSummary{}, Timers: []TimerSummary{}, Events: []WorkEvent{}}}
	agents, err := s.store.ListSuperAgents(ctx)
	if err != nil || len(agents) == 0 {
		return history, err
	}
	names := make(map[string]string, len(agents))
	for _, agent := range agents {
		names[agent.ID] = agent.Name
	}

	page, err := s.store.ListFinishedSuperAgentTickets(ctx, afterCreated, afterID, limit+1)
	if err != nil {
		return nil, err
	}
	if len(page) > limit {
		page = page[:limit]
		last := page[len(page)-1]
		history.Next = formatHistoryCursor(last.CreatedAt, last.ID)
	}

	// Where on the clock each agent's Tickets on this page lie.
	type span struct{ from, to time.Time }
	spans := map[string]span{}
	tickets := map[string]core.SuperAgentTicket{}
	for _, ticket := range page {
		if _, known := names[ticket.SuperAgentID]; !known {
			continue
		}
		tickets[ticket.ID] = ticket
		at, found := spans[ticket.SuperAgentID]
		if !found || ticket.CreatedAt.Before(at.from) {
			at.from = ticket.CreatedAt
		}
		if touched := ticketTouched(ticket); touched.After(at.to) {
			at.to = touched
		}
		spans[ticket.SuperAgentID] = at
	}

	events := map[string]core.SuperAgentTrigger{}
	var timerList []core.SuperAgentTimer
	for agentID, at := range spans {
		triggers, err := s.store.ListSuperAgentTriggersBetween(ctx, agentID, at.from.Add(-historyRequestLead), at.to, eventLookback)
		if err != nil {
			return nil, err
		}
		for _, trigger := range triggers {
			events[trigger.ID] = trigger
		}
		// A follow-up set for a Ticket on this page, or by its router
		// while it worked on one.
		timers, err := s.store.ListSuperAgentTimersCreatedBetween(ctx, agentID, at.from, at.to, maxHistoryTimers)
		if err != nil {
			return nil, err
		}
		for _, timer := range timers {
			if _, shown := tickets[timer.TicketID]; shown || timer.TicketID == "" {
				timerList = append(timerList, timer)
			}
		}
	}
	// A request older than the events read is read on its own.
	for _, ticket := range tickets {
		if _, found := events[ticket.TriggerID]; found || ticket.TriggerID == "" {
			continue
		}
		trigger, err := s.store.GetSuperAgentTrigger(ctx, ticket.TriggerID)
		if err != nil {
			return nil, err
		}
		if trigger != nil {
			events[trigger.ID] = *trigger
		}
	}

	if err := s.assembleWork(ctx, &history.Work, names, tickets, timerList, events); err != nil {
		return nil, err
	}
	// A follow-up set on a thread with no Ticket on this page belongs to
	// none of them.
	kept := history.Timers[:0]
	for _, timer := range history.Timers {
		if _, shown := tickets[firstNonEmpty(timer.TicketID, timer.FromTicketID)]; shown {
			kept = append(kept, timer)
		}
	}
	history.Timers = kept
	return history, nil
}

func formatHistoryCursor(created time.Time, id string) string {
	return created.UTC().Format(time.RFC3339Nano) + "|" + id
}

func parseHistoryCursor(cursor string) (time.Time, string, error) {
	if cursor == "" {
		return time.Time{}, "", nil
	}
	at, id, found := strings.Cut(cursor, "|")
	if !found || id == "" {
		return time.Time{}, "", ErrBadHistoryCursor
	}
	created, err := time.Parse(time.RFC3339Nano, at)
	if err != nil {
		return time.Time{}, "", ErrBadHistoryCursor
	}
	return created, id, nil
}
