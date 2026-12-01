package superagent

import (
	"context"
	"slices"
	"strings"

	"github.com/wangning19940904/AgentMux/core"
)

// NeedsYou gathers what waits on people across this machine's agents: plans
// waiting for approval, posts with questions, other questions the brain asked
// on behalf of a thread, and Tickets whose latest review says a person must
// decide. It reads the records each of those already keeps.
func (s *Service) NeedsYou(ctx context.Context) ([]core.NeedsYouItem, error) {
	agents, err := s.store.ListSuperAgents(ctx)
	if err != nil {
		return nil, err
	}
	out := []core.NeedsYouItem{}
	for _, agent := range agents {
		items, err := s.agentNeedsYou(ctx, agent)
		if err != nil {
			return nil, err
		}
		out = append(out, items...)
	}
	return out, nil
}

func (s *Service) agentNeedsYou(ctx context.Context, agent core.SuperAgent) ([]core.NeedsYouItem, error) {
	base := core.NeedsYouItem{AgentID: agent.ID, AgentName: agent.Name}
	var out []core.NeedsYouItem
	plans, err := s.Plans(ctx, agent.ID)
	if err != nil {
		return nil, err
	}
	for _, plan := range plans {
		if plan.Status != core.SuperAgentPlanPending {
			continue
		}
		item := base
		item.Kind, item.ID, item.Title, item.Detail = core.NeedsYouPlan, plan.ID, plan.Title, oneLine(plan.Summary, 400)
		item.Waiting = firstNonEmpty(plan.RequesterName, plan.Requester, agent.Name)
		item.Where, item.Since, item.Action = describeThread(plan.ThreadKey, "", nil), plan.CreatedAt, "approve"
		out = append(out, item)
	}
	s.asksMu.Lock()
	asks := s.loadAsks(agent.ID)
	s.asksMu.Unlock()
	for _, ask := range asks {
		item := base
		item.Waiting, item.Where, item.Since = describeThread(ask.FromThread, "", nil), ask.Place, ask.At
		if len(ask.Questions) > 0 {
			var open []string
			for _, question := range ask.Questions {
				if question.Answer == "" {
					open = append(open, question.Question)
				}
			}
			item.Kind, item.ID, item.Action = core.NeedsYouQuestions, ask.ID, "answer"
			item.Title, item.Detail = ask.Questions[0].Question, oneLine(strings.Join(open, " · "), 400)
		} else {
			item.Kind, item.Action = core.NeedsYouAsk, "reply"
			item.ID = ask.FromThread + "@" + ask.At.UTC().Format("20060102T150405.000")
			item.Title = oneLine(ask.Text, 160)
		}
		out = append(out, item)
	}
	tickets, err := s.store.ListSuperAgentTickets(ctx, agent.ID, ticketListLimit)
	if err != nil {
		return nil, err
	}
	for _, ticket := range tickets {
		if len(ticket.Reviews) == 0 || ticket.Status == core.SuperAgentTicketStopped || ticket.Status == core.SuperAgentTicketQueued || ticket.Status == core.SuperAgentTicketRunning {
			continue
		}
		review := ticket.Reviews[len(ticket.Reviews)-1]
		// A rework refused because the rounds ran out needs a person too.
		if review.Verdict != core.SuperAgentReviewNeedsUser && review.Refused == "" {
			continue
		}
		item := base
		item.Kind, item.ID, item.TicketID, item.Action = core.NeedsYouDecision, ticket.ID, ticket.ID, "reply"
		item.Title, item.Detail = ticket.Title, oneLine(firstNonEmpty(review.Note, review.Refused), 400)
		item.Waiting = firstNonEmpty(ticket.Actor, agent.Name)
		item.Where, item.Since = describeThread(ticket.ThreadKey, "", nil), review.At
		out = append(out, item)
	}
	slices.SortStableFunc(out, func(a, b core.NeedsYouItem) int { return a.Since.Compare(b.Since) })
	return out, nil
}
