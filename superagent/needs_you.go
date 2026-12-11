package superagent

import (
	"context"
	"regexp"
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

// needsYouNames are the chat and people names an agent's chat Sources know,
// so the list shows a group's name and a person's instead of their ids.
type needsYouNames struct {
	chats  map[string]string
	people map[string]string
}

func (s *Service) needsYouNames(ctx context.Context, agent core.SuperAgent) needsYouNames {
	names := needsYouNames{chats: map[string]string{}, people: map[string]string{}}
	for _, source := range agent.Sources {
		if !source.Enabled || (source.Kind != core.SuperAgentSourceFeishuMessage && source.Kind != core.SuperAgentSourceSlackMessage) {
			continue
		}
		places := s.feishuPlacesFor(ctx, strings.TrimSpace(source.Config["channel_id"]), splitList(source.Config["chat_ids"]))
		for id, name := range places.names {
			if name != "" {
				names.chats[id] = name
			}
		}
		for _, people := range places.people {
			for _, person := range people {
				for _, id := range []string{person.OpenID, person.UserID} {
					if id != "" && person.Name != "" {
						names.people[id] = person.Name
					}
				}
			}
		}
	}
	return names
}

// person names an actor by name when a Source knows the id.
func (n needsYouNames) person(id string) string {
	if name := n.people[id]; name != "" {
		return name
	}
	return id
}

var (
	feishuMention     = regexp.MustCompile(`<at (?:user_)?id="?([^">]+)"?>([^<]*)</at>`)
	slackMention      = regexp.MustCompile(`<@([A-Z0-9]+)>`)
	needsYouOpenIDish = regexp.MustCompile(`^(ou|on|u)_[0-9a-f]{16,}$`)
)

// plain turns chat mention markup into @Name, as a person reads it.
func (n needsYouNames) plain(text string) string {
	text = feishuMention.ReplaceAllStringFunc(text, func(match string) string {
		parts := feishuMention.FindStringSubmatch(match)
		if name := strings.TrimSpace(parts[2]); name != "" {
			return "@" + name
		}
		return "@" + n.person(parts[1])
	})
	return slackMention.ReplaceAllStringFunc(text, func(match string) string {
		return "@" + n.person(slackMention.FindStringSubmatch(match)[1])
	})
}

// place says what kind of place a thread (or an ask's chat:<channel>:<chat>
// place) is in and its name, for a view that words it in the person's
// language.
func (n needsYouNames) place(threadKey string) (kind, name string) {
	switch {
	case strings.HasPrefix(threadKey, "feishu:"), strings.HasPrefix(threadKey, "slack:"):
		kind, rest, _ := strings.Cut(threadKey, ":")
		parts := strings.SplitN(rest, ":", 3)
		if len(parts) != 3 {
			return kind, ""
		}
		return kind, n.chats[parts[1]]
	case strings.HasPrefix(threadKey, "chat:"):
		// A place an ask was posted in: chat:<channel>:<chat>.
		parts := strings.SplitN(strings.TrimPrefix(threadKey, "chat:"), ":", 2)
		if len(parts) != 2 {
			return "chat", ""
		}
		return "chat", n.chats[parts[1]]
	case strings.HasPrefix(threadKey, "github:"):
		return "github", strings.TrimPrefix(threadKey, "github:")
	case strings.HasPrefix(threadKey, "email:"):
		return "email", ""
	case strings.HasPrefix(threadKey, "console:"):
		return "console", ""
	}
	return "", ""
}

func (s *Service) agentNeedsYou(ctx context.Context, agent core.SuperAgent) ([]core.NeedsYouItem, error) {
	base := core.NeedsYouItem{AgentID: agent.ID, AgentName: agent.Name}
	names := s.needsYouNames(ctx, agent)
	at := func(item *core.NeedsYouItem, threadKey string) {
		item.Where = describeThread(threadKey, "", names.chats)
		item.PlaceKind, item.PlaceName = names.place(threadKey)
	}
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
		item.Kind, item.ID, item.Title, item.Detail = core.NeedsYouPlan, plan.ID, names.plain(plan.Title), oneLine(names.plain(plan.Summary), 400)
		item.Waiting = firstNonEmpty(plan.RequesterName, names.person(plan.Requester), agent.Name)
		at(&item, plan.ThreadKey)
		item.Since, item.Action = plan.CreatedAt, "approve"
		out = append(out, item)
	}
	s.asksMu.Lock()
	asks := s.loadAsks(agent.ID)
	s.asksMu.Unlock()
	for _, ask := range asks {
		item := base
		item.Waiting, item.Where, item.Since = describeThread(ask.FromThread, "", names.chats), ask.Place, ask.At
		item.PlaceKind, item.PlaceName = names.place(ask.Place)
		if len(ask.Questions) > 0 {
			var open []string
			for _, question := range ask.Questions {
				if question.Answer == "" {
					open = append(open, names.plain(question.Question))
				}
			}
			item.Kind, item.ID, item.Action = core.NeedsYouQuestions, ask.ID, "answer"
			item.Title, item.Detail = names.plain(ask.Questions[0].Question), oneLine(strings.Join(open, " · "), 400)
		} else {
			item.Kind, item.Action = core.NeedsYouAsk, "reply"
			item.ID = ask.FromThread + "@" + ask.At.UTC().Format("20060102T150405.000")
			item.Title = oneLine(names.plain(ask.Text), 160)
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
		item.Title, item.Detail = names.plain(ticket.Title), oneLine(names.plain(firstNonEmpty(review.Note, review.Refused)), 400)
		item.Waiting = s.ticketRequester(ctx, ticket, names, agent.Name)
		at(&item, ticket.ThreadKey)
		item.Since = review.At
		item.TicketStatus, item.TicketAsk = ticket.Status, oneLine(names.plain(ticket.Instructions), 280)
		item.Worker = firstNonEmpty(ticket.Worker.Label, ticket.Worker.ID)
		out = append(out, item)
	}
	slices.SortStableFunc(out, func(a, b core.NeedsYouItem) int { return a.Since.Compare(b.Since) })
	return out, nil
}

// ticketRequester names who asked for a Ticket's work: the name its Trigger
// recorded, else the name a Source knows for its actor's id. An actor that is
// still a bare chat id reads as the agent waiting instead.
func (s *Service) ticketRequester(ctx context.Context, ticket core.SuperAgentTicket, names needsYouNames, agentName string) string {
	actor := names.person(ticket.Actor)
	if actor != "" && !needsYouOpenIDish.MatchString(actor) {
		return actor
	}
	if ticket.TriggerID != "" {
		if trigger, err := s.store.GetSuperAgentTrigger(ctx, ticket.TriggerID); err == nil && trigger != nil && trigger.ActorName != "" {
			return trigger.ActorName
		}
	}
	return agentName
}
