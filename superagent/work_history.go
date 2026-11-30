package superagent

import (
	"context"
	"time"

	"github.com/wangning19940904/AgentMux/core"
)

const (
	// historyRequestLead is how long before its first Ticket the events of
	// a finished task are read from, for the requests that started them.
	historyRequestLead = time.Hour
	maxHistoryTimers   = 200
)

// historyWork fills a page with finished Tickets: each one's request, what
// reached its worker later, the follow-ups set for it and the Tickets its
// chain needs.
func (s *Service) historyWork(ctx context.Context, work *Work, names map[string]string, tickets map[string]core.SuperAgentTicket) error {
	// Where on the clock each agent's Tickets lie.
	type span struct{ from, to time.Time }
	spans := map[string]span{}
	for _, ticket := range tickets {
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
			return err
		}
		for _, trigger := range triggers {
			events[trigger.ID] = trigger
		}
		// A follow-up set for a Ticket on this page, or by its router
		// while it worked on one.
		timers, err := s.store.ListSuperAgentTimersCreatedBetween(ctx, agentID, at.from, at.to, maxHistoryTimers)
		if err != nil {
			return err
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
			return err
		}
		if trigger != nil {
			events[trigger.ID] = *trigger
		}
	}

	if err := s.assembleWork(ctx, work, names, tickets, timerList, events); err != nil {
		return err
	}
	// A follow-up set on a thread with no Ticket here belongs to none of them.
	kept := work.Timers[:0]
	for _, timer := range work.Timers {
		if _, shown := tickets[firstNonEmpty(timer.TicketID, timer.FromTicketID)]; shown {
			kept = append(kept, timer)
		}
	}
	work.Timers = kept
	return nil
}
