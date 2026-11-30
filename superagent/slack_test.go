package superagent

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/wangning19940904/AgentMux/core"
)

type fakeSlackScopes struct {
	status SlackScopeStatus
	err    error
}

func (f *fakeSlackScopes) ScopeStatus(context.Context, string) (SlackScopeStatus, error) {
	return f.status, f.err
}

func slackHarness(t *testing.T, chatIDs string, actors []string) (*harness, *core.SuperAgent) {
	t.Helper()
	h := newHarness(t)
	h.service.channelHasAgent = func(context.Context, string) bool { return true }
	saved, err := h.service.Save(context.Background(), core.SuperAgent{
		ID: h.agent.ID, Name: "sa", RouterAgentID: "router", Enabled: true,
		Workers: h.agent.Workers,
		Sources: []core.SuperAgentSource{{
			ID:            "src_slack",
			Kind:          core.SuperAgentSourceSlackMessage,
			Enabled:       true,
			AllowedActors: actors,
			Config:        map[string]string{"channel_id": "sl1", "chat_ids": chatIDs},
		}},
	})
	if err != nil {
		t.Fatalf("Save slack super agent: %v", err)
	}
	stored, _ := h.store.GetSuperAgent(context.Background(), saved.ID)
	h.agent = *stored
	return h, stored
}

func TestSlackMessageIntakeDMThreadAttachmentsAndStatelessReactions(t *testing.T) {
	h, _ := slackHarness(t, "", []string{"*"})
	reacts := &reactorStub{replies: h.replies, live: map[string]string{}}
	h.service.reactor = reacts
	h.router.answer = func(req core.InvocationRequest) (string, error) {
		if !strings.Contains(req.Input, "/tmp/chart.png") {
			t.Errorf("router prompt missing attachment reference:\n%s", req.Input)
		}
		return "收到附件，已经看过了。", nil
	}

	// Slash commands (including Slack !help rewritten to /help) remain with the channel.
	if claimed, err := h.service.InterceptMessage(context.Background(), &core.Message{
		ID: "1700.1", ChannelID: "sl1", ChatID: "D1", ChatType: "dm", UserID: "U01ALICE", Text: "/help", Platform: "slack",
	}); err != nil || claimed {
		t.Fatalf("slash command claimed=%v err=%v", claimed, err)
	}

	// DM message with attachment is auto-addressed, claims message, reacts with stateless slackmsg ref, and replies.
	claimed, err := h.service.InterceptMessage(context.Background(), &core.Message{
		ID:              "1700.2",
		SourceMessageID: "1700.2",
		ChannelID:       "sl1",
		ChatID:          "D1",
		ChatType:        "dm",
		UserID:          "U01ALICE",
		Text:            "帮我看这张图",
		Attachments:     []core.AgentAttachment{{Kind: "image", Name: "chart.png", Path: "/tmp/chart.png"}},
		Platform:        "slack",
	})
	if err != nil || !claimed {
		t.Fatalf("DM intercept claimed=%v err=%v", claimed, err)
	}
	h.settle()

	if got := h.replies.sent(); len(got) != 1 || got[0] != "收到附件，已经看过了。" {
		t.Fatalf("replies = %q", got)
	}
	reacts.mu.Lock()
	events := append([]string(nil), reacts.events...)
	liveCount := len(reacts.live)
	reacts.mu.Unlock()
	if len(events) < 2 || events[0] != "add sl1/slackmsg:D1:1700.2" || liveCount != 0 {
		t.Fatalf("reaction events = %v, live=%d", events, liveCount)
	}

	triggers, _ := h.store.ListSuperAgentTriggers(context.Background(), h.agent.ID, 10)
	if len(triggers) != 1 || triggers[0].ThreadKey != "slack:sl1:D1:1700.2" {
		t.Fatalf("triggers = %+v", triggers)
	}
}

func TestSlackRepliedToMatchesEncodedMessageRefAndPlanCardAuth(t *testing.T) {
	h, agent := slackHarness(t, "C_ENG", []string{"U01ALICE"})
	cards := &cardStub{}
	h.service.cards = cards

	// Remember a bot message with Slack's encoded ref; thread reply carries raw ts in RootID.
	h.service.rememberSent(context.Background(), agent.ID, "slackmsg:C_ENG:1700.10", "Ticket done", sentAbout{
		Thread: "slack:sl1:C_ENG:1700.5", Tickets: []string{"tkt_1"},
	}, chatKey("sl1", "C_ENG"))
	replied := h.service.repliedTo(context.Background(), agent.ID, &core.Message{
		ID: "1700.11", ChannelID: "sl1", ChatID: "C_ENG", RootID: "1700.10", ThreadID: "1700.10",
	})
	if replied == nil || replied.ThreadKey != "slack:sl1:C_ENG:1700.5" || len(replied.TicketIDs) != 1 || replied.TicketIDs[0] != "tkt_1" {
		t.Fatalf("repliedTo = %+v", replied)
	}

	// Plan approval card posted to Slack accepts allowed Slack user and rejects strangers.
	h.agent.PlanApproval = core.PlanApprovalAlways
	saved, err := h.service.Save(context.Background(), h.agent)
	if err != nil {
		t.Fatal(err)
	}
	h.agent = saved
	workerID := h.agent.Workers[0].ID
	planAnswer := "我会按两步处理。\n<agentmux-action>\n{\"action\":\"plan\",\"title\":\"Fix Slack\",\"text\":\"Two steps\",\"tickets\":[{\"ref\":\"a\",\"worker_id\":\"" + workerID + "\",\"title\":\"Step 1\",\"instructions\":\"do step 1\"}]}\n</agentmux-action>"
	answers := []string{planAnswer, ""}
	h.router.answer = func(core.InvocationRequest) (string, error) {
		out := answers[0]
		if len(answers) > 1 {
			answers = answers[1:]
		}
		return out, nil
	}
	claimed, err := h.service.InterceptMessage(context.Background(), &core.Message{
		ID: "1700.20", SourceMessageID: "1700.20", ChannelID: "sl1", ChatID: "C_ENG", ChatType: "group",
		UserID: "U01ALICE", Text: "修一下测试", MentionedBot: true, Platform: "slack",
	})
	if err != nil || !claimed {
		t.Fatalf("claimed=%v err=%v", claimed, err)
	}
	h.settle()
	if len(cards.posted) != 1 || cards.chats[0] != "sl1/C_ENG" {
		t.Fatalf("plan cards = %+v chats=%v", cards.posted, cards.chats)
	}
	approveBtn := cardButtons(cards.posted[0])[0]
	payload := map[string]string{core.ChatCardActionKey: approveBtn.Action}
	for key, val := range approveBtn.Value {
		payload[key] = val
	}
	rawAction, _ := json.Marshal(payload)

	// Unauthorized Slack user is rejected.
	if !h.service.handlePlanCard(context.Background(), &core.Message{
		ChannelID: "sl1", ChatID: "C_ENG", InteractionMessageID: "1700.21", UserID: "U99MALLORY",
		Callback: &core.CallbackEvent{ActionValue: string(rawAction)},
	}) {
		t.Fatal("expected plan card callback to be handled")
	}
	if len(h.store.allTickets()) != 0 {
		t.Fatalf("unauthorized user must not start tickets: %+v", h.store.allTickets())
	}

	// Allowed Slack user approves and starts the ticket.
	if !h.service.handlePlanCard(context.Background(), &core.Message{
		ChannelID: "sl1", ChatID: "C_ENG", InteractionMessageID: "1700.21", UserID: "U01ALICE", UserName: "Alice",
		Callback: &core.CallbackEvent{ActionValue: string(rawAction)},
	}) {
		t.Fatal("expected plan card approval to be handled")
	}
	if len(h.store.allTickets()) != 1 {
		t.Fatalf("expected 1 started ticket after approval, got %+v", h.store.allTickets())
	}
}

func TestSlackScopeWarningCoordinationAndCrossChatAsks(t *testing.T) {
	h, agent := slackHarness(t, "C_ENG", []string{"*"})
	h.service.slackScopes = &fakeSlackScopes{
		status: SlackScopeStatus{Granted: []string{"chat:write"}, Missing: []string{"channels:history", "groups:history"}},
	}
	h.service.checkChatScopes(context.Background(), agent.Sources[0])
	act, err := h.service.Activity(context.Background(), agent.ID)
	if err != nil {
		t.Fatal(err)
	}
	health := act.Sources[agent.Sources[0].ID]
	if !strings.Contains(health.Warning, "channels:history") {
		t.Fatalf("expected Slack scope warning, got %+v", health)
	}

	if got := describeThread("slack:sl1:C_ENG:1700.1", "1700.1", map[string]string{"C_ENG": "engineering"}); got != "Slack channel #engineering, a new message" {
		t.Fatalf("describeThread channel = %q", got)
	}
	if got := describeThread("slack:sl1:D999:1700.2", "1700.1", nil); got != "Slack DM D999, a thread" {
		t.Fatalf("describeThread DM = %q", got)
	}

	// Cross-place asks normalize Slack and Feishu to chat:<channel>:<chat>.
	if got := eventPlace("slack:sl1:C_ENG:1700.1"); got != "chat:sl1:C_ENG" {
		t.Fatalf("eventPlace(slack) = %q", got)
	}
	if got := eventPlace("feishu:fs1:oc_team:om_1"); got != "chat:fs1:oc_team" {
		t.Fatalf("eventPlace(feishu) = %q", got)
	}
	targetReply, _ := json.Marshal(feishuReply{ChannelID: "sl1", ChatID: "C_OPS"})
	if got := destinationPlace(targetReply); got != "chat:sl1:C_OPS" {
		t.Fatalf("destinationPlace = %q", got)
	}

	// Resolve chat:C_ENG destination to the Slack source.
	dest, err := h.service.resolveDestination(context.Background(), *agent, "chat:C_ENG", nil)
	if err != nil || dest.sourceID != "src_slack" {
		t.Fatalf("resolveDestination = %+v, %v", dest, err)
	}
}

type threadCapturingChatSender struct {
	channelID, chatID, messageID, text string
}

func (c *threadCapturingChatSender) ReplyToChat(_ context.Context, channelID, chatID, messageID, text string) (string, error) {
	c.channelID, c.chatID, c.messageID, c.text = channelID, chatID, messageID, text
	return "slackmsg:" + chatID + ":1700.99", nil
}

func TestSlackThreadReplyUsesRootTimestampAndReactsToChildMessage(t *testing.T) {
	h, _ := slackHarness(t, "C_ENG", []string{"U01ALICE"})
	reacts := &reactorStub{replies: h.replies, live: map[string]string{}}
	h.service.reactor = reacts
	chatSender := &threadCapturingChatSender{}
	h.service.replies = &Replies{Chats: chatSender}
	h.router.answer = func(core.InvocationRequest) (string, error) { return "已处理线程回复", nil }

	claimed, err := h.service.InterceptMessage(context.Background(), &core.Message{
		ID:              "1700.2",
		SourceMessageID: "1700.2",
		RootID:          "1700.1",
		ThreadID:        "1700.1",
		ChannelID:       "sl1",
		ChatID:          "C_ENG",
		ChatType:        "group",
		UserID:          "U01ALICE",
		Text:            "继续跟进一下",
		MentionedBot:    true,
		Platform:        "slack",
	})
	if err != nil || !claimed {
		t.Fatalf("InterceptMessage claimed=%v err=%v", claimed, err)
	}
	h.settle()

	if chatSender.messageID != "1700.1" || chatSender.chatID != "C_ENG" {
		t.Fatalf("outbound reply target = %+v, want thread root 1700.1", chatSender)
	}
	reacts.mu.Lock()
	events := append([]string(nil), reacts.events...)
	reacts.mu.Unlock()
	if len(events) < 2 || events[0] != "add sl1/slackmsg:C_ENG:1700.2" {
		t.Fatalf("reaction events = %v, want reaction on child message 1700.2", events)
	}
}
