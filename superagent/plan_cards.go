package superagent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/wangning19940904/AgentMux/core"
)

// Plan cards.
//
// A plan waiting for approval goes to a Feishu chat as a card with Approve and
// Decline buttons, where one can take it: the Source's approval chat when it
// has one, otherwise the chat the event came from. A press is decided by the
// code, never by the brain, so text inside an event cannot approve its own
// plan, and only an allowed sender of one of the agent's Feishu message
// Sources on the card's channel may press. A decision, here or in the
// Console, redraws the card without its buttons. Where no card can go, the
// thread gets the plan as text, as before. When the card goes to the event's
// own chat, the brain's reply to the event is its first line instead of a
// message of its own, so a plan costs the person one message.

// planCardAction names a plan card's buttons in their callbacks.
const planCardAction = "super_agent_plan"

const (
	planVerdictApprove = "approve"
	planVerdictDecline = "decline"
)

// planCardPlace is the Feishu chat a plan from an event is sent to.
func planCardPlace(agent core.SuperAgent, trigger core.SuperAgentTrigger) (feishuReply, bool) {
	source, ok := replySource(agent, trigger.SourceID)
	if !ok {
		return feishuReply{}, false
	}
	if channel, chat := strings.TrimSpace(source.Config[approvalChannelKey]), strings.TrimSpace(source.Config[approvalChatKey]); channel != "" && chat != "" {
		return feishuReply{ChannelID: channel, ChatID: chat}, true
	}
	return reportCardPlace(source, trigger.Reply)
}

// planChatOnThread reports whether a chat is the one an event's own replies go
// to.
func planChatOnThread(agent core.SuperAgent, trigger core.SuperAgentTrigger, channelID, chatID string) bool {
	source, ok := replySource(agent, trigger.SourceID)
	if !ok {
		return false
	}
	own, ok := reportCardPlace(source, trigger.Reply)
	return ok && own.ChannelID == channelID && own.ChatID == chatID
}

// planDelivery says how a plan from an event reaches people, for the brain:
// as a card or as text, and the chat it goes to when that is not the event's
// own thread ("" when it is).
func (s *Service) planDelivery(agent core.SuperAgent, trigger core.SuperAgentTrigger) (card bool, elsewhere string) {
	place, ok := planCardPlace(agent, trigger)
	if !ok || s.cards == nil {
		return false, ""
	}
	if planChatOnThread(agent, trigger, place.ChannelID, place.ChatID) {
		return true, ""
	}
	return true, "the approval chat set on this trigger"
}

var replyMention = regexp.MustCompile(`<at user_id="([^"]+)">[^<]*</at>`)

// cardMentions turns the mentions of a chat message into a card's.
func cardMentions(text string) string {
	return replyMention.ReplaceAllString(text, "<at id=$1></at>")
}

// planWords are the words AgentMux puts on a plan card.
type planWords struct {
	tag, waiting, requestedBy, tier, after       string
	approve, decline, orConsole                  string
	approved, partly, declined, expired, decided string
}

var planEnglish = planWords{
	tag: "Plan", waiting: "Waiting for your approval", requestedBy: "asked by %s", tier: "%s tier", after: "after %s",
	approve: "Approve", decline: "Decline", orConsole: "You can also decide in the AgentMux Console.",
	approved: "✅ Approved by %s: started %d tickets.", partly: "Not all of it started: %s",
	declined: "🚫 Declined by %s: nothing was started.", expired: "⌛ Nobody decided in time: nothing was started.",
	decided: "Decided",
}

var planChinese = planWords{
	tag: "计划", waiting: "等待你的批准", requestedBy: "来自 %s", tier: "%s 档", after: "在 %s 之后",
	approve: "批准", decline: "拒绝", orConsole: "也可以在 AgentMux 控制台中处理。",
	approved: "✅ %s 已批准：启动了 %d 个任务。", partly: "有部分未能启动：%s",
	declined: "🚫 %s 已拒绝：没有启动任何任务。", expired: "⌛ 无人及时处理：没有启动任何任务。",
	decided: "已处理",
}

func planWordsFor(plan core.SuperAgentPlan) planWords {
	sample := plan.Title + plan.Summary
	for _, item := range plan.Tickets {
		sample += item.Title
	}
	if mostlyChinese(sample) {
		return planChinese
	}
	return planEnglish
}

// planCard draws a plan in its current state.
func planCard(plan core.SuperAgentPlan) core.ChatCard {
	w := planWordsFor(plan)
	grey := func(text string) string { return "<font color='grey'>" + text + "</font>" }
	card := core.ChatCard{Title: cardInline(oneLine(plan.Title, cardTitle)), Tag: w.tag}
	subtitle := []string{}
	if plan.Status == core.SuperAgentPlanPending {
		subtitle = append(subtitle, w.waiting)
		card.Tone = core.ChatCardToneAttention
	} else {
		subtitle = append(subtitle, w.decided)
	}
	if plan.Tier != "" {
		subtitle = append(subtitle, fmt.Sprintf(w.tier, plan.Tier))
	}
	if name := firstNonEmpty(plan.RequesterName, plan.Requester); name != "" {
		subtitle = append(subtitle, fmt.Sprintf(w.requestedBy, name))
	}
	card.Subtitle = strings.Join(subtitle, " · ")
	if plan.Reply != "" {
		card.Sections = append(card.Sections, core.ChatCardSection{Markdown: cardMentions(plan.Reply)})
	}
	if plan.Summary != "" {
		card.Sections = append(card.Sections, core.ChatCardSection{Markdown: oneLine(plan.Summary, maxPlanSummary)})
	}
	var lines strings.Builder
	for index, item := range plan.Tickets {
		worker := firstNonEmpty(item.PlacedWorkerID, item.WorkerID)
		detail := []string{worker}
		if item.Where != "" {
			detail = append(detail, item.Where)
		}
		if item.Tier != "" {
			detail = append(detail, fmt.Sprintf(w.tier, item.Tier))
		}
		if len(item.DependsOn) > 0 {
			detail = append(detail, fmt.Sprintf(w.after, strings.Join(item.DependsOn, ", ")))
		}
		fmt.Fprintf(&lines, "%d. **%s**  %s\n", index+1, cardInline(oneLine(item.Title, cardTitle)), grey(cardInline(strings.Join(detail, " · "))))
	}
	if lines.Len() > 0 {
		card.Sections = append(card.Sections, core.ChatCardSection{Markdown: strings.TrimSpace(lines.String()), Divider: true})
	}
	decision := core.ChatCardSection{Divider: true}
	switch plan.Status {
	case core.SuperAgentPlanPending:
		value := func(verdict string) map[string]string {
			return map[string]string{"agent": plan.SuperAgentID, "plan": plan.ID, "verdict": verdict}
		}
		decision.Markdown = grey(w.orConsole)
		decision.Buttons = []core.ChatCardButton{
			{Label: w.approve, Style: "primary", Action: planCardAction, Value: value(planVerdictApprove)},
			{Label: w.decline, Style: "danger", Action: planCardAction, Value: value(planVerdictDecline)},
		}
	case core.SuperAgentPlanApproved:
		card.Tone = core.ChatCardToneDone
		decision.Markdown = fmt.Sprintf(w.approved, cardInline(plan.DecidedBy), len(plan.TicketIDs))
		if plan.Note != "" {
			decision.Markdown += "\n" + grey(cardInline(fmt.Sprintf(w.partly, oneLine(plan.Note, maxReportLine))))
		}
	case core.SuperAgentPlanDeclined:
		decision.Markdown = fmt.Sprintf(w.declined, cardInline(plan.DecidedBy))
		if plan.Note != "" {
			decision.Markdown += "\n" + grey(cardInline(oneLine(plan.Note, maxReportLine)))
		}
	default:
		decision.Markdown = w.expired
	}
	card.Sections = append(card.Sections, decision)
	return card
}

// sendPlanCard posts a pending plan's card and keeps where it went. reply is
// the brain's reply to the event not yet sent, which the card carries when it
// goes to the event's own chat. It reports whether the card went out, and
// whether it carries the reply; when it did not go out, the thread gets the
// plan as text.
func (s *Service) sendPlanCard(ctx context.Context, agent core.SuperAgent, trigger core.SuperAgentTrigger, plan core.SuperAgentPlan, reply string) (sent, replied bool) {
	if s.cards == nil || plan.Status != core.SuperAgentPlanPending {
		return false, false
	}
	place, ok := planCardPlace(agent, trigger)
	if !ok {
		return false, false
	}
	if reply = strings.TrimSpace(reply); reply != "" && planChatOnThread(agent, trigger, place.ChannelID, place.ChatID) {
		plan.Reply = reply
	}
	messageID, err := s.cards.PostChatCard(ctx, place.ChannelID, place.ChatID, place.threadTarget(), planCard(plan))
	if err != nil {
		if ctx.Err() == nil {
			s.log.Warn("plan card refused; sending text", "super_agent", agent.ID, "plan", plan.ID, "err", err)
		}
		return false, false
	}
	// A reply to the card is about the plan's thread, and the next events
	// here see what the card said.
	said := "Plan for approval: " + plan.Title
	if plan.Reply != "" {
		said = plan.Reply + "\n" + said
	}
	s.rememberSent(ctx, agent.ID, messageID, said, sentAbout{Thread: trigger.ThreadKey}, chatKey(place.ChannelID, place.ChatID))
	s.plansMu.Lock()
	defer s.plansMu.Unlock()
	plans, err := s.loadPlans(ctx, agent.ID)
	if err == nil {
		if index := slices.IndexFunc(plans, func(stored core.SuperAgentPlan) bool { return stored.ID == plan.ID }); index >= 0 {
			plans[index].Card = &core.SuperAgentPlanCard{ChannelID: place.ChannelID, ChatID: place.ChatID, MessageID: messageID}
			plans[index].Reply = plan.Reply
			err = s.savePlans(ctx, agent.ID, plans)
		}
	}
	if err != nil {
		s.log.Warn("keep a plan card", "super_agent", agent.ID, "plan", plan.ID, "err", err)
	}
	return true, plan.Reply != ""
}

// refreshPlanCard redraws a plan's card after a decision. It reports whether
// the card now shows it.
func (s *Service) refreshPlanCard(ctx context.Context, agentID string, plan core.SuperAgentPlan) bool {
	if s.cards == nil || plan.Card == nil || plan.Card.MessageID == "" {
		return false
	}
	if err := s.cards.UpdateChatCard(ctx, plan.Card.ChannelID, plan.Card.MessageID, planCard(plan)); err != nil {
		if ctx.Err() == nil {
			s.log.Warn("update plan card", "super_agent", agentID, "plan", plan.ID, "err", err)
		}
		return false
	}
	return true
}

// redrawPlanCard redraws a plan's card in its stored state, such as a plan
// that expired or was decided elsewhere while its card still had buttons.
func (s *Service) redrawPlanCard(ctx context.Context, agentID, planID string) {
	s.plansMu.Lock()
	plans, err := s.loadPlans(ctx, agentID)
	s.plansMu.Unlock()
	if err != nil {
		return
	}
	if index := slices.IndexFunc(plans, func(plan core.SuperAgentPlan) bool { return plan.ID == planID }); index >= 0 {
		s.refreshPlanCard(ctx, agentID, plans[index])
	}
}

// planCardPress is a pressed button of a plan card.
type planCardPress struct {
	Action  string `json:"agentmux_action"`
	Agent   string `json:"agent"`
	Plan    string `json:"plan"`
	Verdict string `json:"verdict"`
}

// handlePlanCard takes a press on a plan card: it approves or declines the
// plan when the person who pressed may decide for the agent. It reports
// whether the press was a plan card's.
func (s *Service) handlePlanCard(ctx context.Context, msg *core.Message) bool {
	if msg.Callback == nil || !strings.Contains(msg.Callback.ActionValue, planCardAction) {
		return false
	}
	var press planCardPress
	if json.Unmarshal([]byte(msg.Callback.ActionValue), &press) != nil || press.Action != planCardAction {
		return false
	}
	agent, err := s.store.GetSuperAgent(ctx, press.Agent)
	if err != nil || agent == nil {
		s.log.Warn("plan card for an unknown agent", "super_agent", press.Agent, "err", err)
		return true
	}
	say := func(text string) { s.answerCardPress(ctx, agent.ID, msg, text) }
	if !feishuDecider(*agent, msg.ChannelID, msg.UserID) {
		s.log.Warn("plan card pressed by someone who is not an allowed sender", "super_agent", agent.ID, "actor", msg.UserID)
		say("Only people on this agent's allowed senders list can approve or decline its plans.")
		return true
	}
	by := s.cardPresser(ctx, msg)
	switch press.Verdict {
	case planVerdictApprove:
		_, err = s.ApprovePlan(ctx, agent.ID, press.Plan, false, by)
	case planVerdictDecline:
		_, err = s.DeclinePlan(ctx, agent.ID, press.Plan, "", by)
	default:
		return true
	}
	if err != nil {
		s.log.Warn("decide a plan from its card", "super_agent", agent.ID, "plan", press.Plan, "err", err)
		switch {
		case errors.Is(err, ErrConflict):
			// Decided in the Console, or expired: show that instead of
			// buttons that no longer work.
			s.redrawPlanCard(ctx, agent.ID, press.Plan)
			say(strings.ToUpper(err.Error()[:1]) + err.Error()[1:] + ".")
		case errors.Is(err, ErrNotFound):
			say("AgentMux no longer keeps this plan.")
		default:
			say("That could not be done: " + oneLine(err.Error(), maxReportLine))
		}
	}
	return true
}

// feishuDecider reports whether a chat user may decide for an agent from a
// card in a chat of a channel: an allowed sender of one of its enabled chat
// message Sources on that channel.
func feishuDecider(agent core.SuperAgent, channelID, userID string) bool {
	for _, source := range agent.Sources {
		if source.Enabled && isChatMessageSource(source.Kind) && strings.TrimSpace(source.Config["channel_id"]) == channelID && actorAllowed(source, userID) {
			return true
		}
	}
	return false
}

// cardPresser is the name of the person who pressed a card's button.
func (s *Service) cardPresser(ctx context.Context, msg *core.Message) string {
	by := firstNonEmpty(msg.UserName, msg.UserID)
	if entry, ok := s.feishuPeople(ctx, msg.ChannelID, msg.ChatID, []string{msg.UserID})[msg.UserID]; ok && entry.name != "" {
		by = entry.name
	}
	return by
}

// answerCardPress replies to a card's message with why a press did nothing.
func (s *Service) answerCardPress(ctx context.Context, agentID string, msg *core.Message, text string) {
	if s.replies == nil || msg.ChatID == "" {
		return
	}
	threadID := firstNonEmpty(msg.RootID, msg.ThreadID)
	if threadID == msg.InteractionMessageID {
		threadID = ""
	}
	reply, _ := json.Marshal(feishuReply{ChannelID: msg.ChannelID, ChatID: msg.ChatID, MessageID: msg.InteractionMessageID, ThreadID: threadID})
	source := core.SuperAgentSource{Kind: core.SuperAgentSourceFeishuMessage, Config: map[string]string{"channel_id": msg.ChannelID}}
	if _, err := s.replies.Send(ctx, source, reply, text); err != nil && ctx.Err() == nil {
		s.log.Warn("answer a card press", "super_agent", agentID, "err", err)
	}
}
