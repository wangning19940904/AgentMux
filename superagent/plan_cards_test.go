package superagent

import (
	"context"
	"strings"
	"testing"

	"github.com/wangning19940904/AgentMux/core"
)

// triggerSources gives the harness's agent a Feishu chat, oc_team on ch1,
// where ou_alice is an allowed sender, plus the extra Sources given, saved
// through Save so they are checked as the Console's would be.
func triggerSources(t *testing.T, h *harness, approval string, extra ...core.SuperAgentSource) {
	t.Helper()
	h.service.channelHasAgent = func(context.Context, string) bool { return true }
	sources := append([]core.SuperAgentSource{{ID: "msg", Kind: core.SuperAgentSourceFeishuMessage, Enabled: true, AllowedActors: []string{"ou_alice"},
		Config: map[string]string{"channel_id": "ch1", "chat_ids": "oc_team"}}}, extra...)
	saved, err := h.service.Save(context.Background(), core.SuperAgent{
		ID: h.agent.ID, Name: "sa", RouterAgentID: "router", Enabled: true, Workers: h.agent.Workers, PlanApproval: approval, Sources: sources,
	})
	if err != nil {
		t.Fatal(err)
	}
	stored, _ := h.store.GetSuperAgent(context.Background(), saved.ID)
	h.agent, h.source = *stored, stored.Sources[0]
	h.enableAutoWorkers(t.TempDir())
}

func meegoSource(config map[string]string) core.SuperAgentSource {
	merged := map[string]string{"webhook_secret": "meego-secret", "channel_id": "ch1", "notify_chat_id": "oc_team"}
	for key, value := range config {
		merged[key] = value
	}
	return core.SuperAgentSource{ID: "meego", Kind: core.SuperAgentSourceCallback, Enabled: true, AllowedActors: []string{"meego"}, Config: merged}
}

func (h *harness) sourceByID(id string) core.SuperAgentSource {
	h.t.Helper()
	for _, source := range h.agent.Sources {
		if source.ID == id {
			return source
		}
	}
	h.t.Fatalf("no source %s", id)
	return core.SuperAgentSource{}
}

func (h *harness) callback(sourceID, body string) {
	h.t.Helper()
	source := h.sourceByID(sourceID)
	trigger, err := parseCallback(source, []byte(body))
	if err != nil {
		h.t.Fatal(err)
	}
	if _, err := h.service.Ingest(context.Background(), h.agent, source, trigger); err != nil {
		h.t.Fatal(err)
	}
}

func TestTriggerPlanApprovalOverridesTheAgent(t *testing.T) {
	h := newHarness(t)
	triggerSources(t, h, "", meegoSource(map[string]string{"plan_approval": " Always "}))
	if got := h.sourceByID("meego").Config["plan_approval"]; got != core.PlanApprovalAlways {
		t.Fatalf("saved plan_approval = %q", got)
	}
	agent := h.service.withWorkerRuntimes(context.Background(), h.agent)
	accept := routerDecision{Actions: []routerAction{{Action: actionAccept, WorkerID: "auto:dsh"}}}
	if err := h.service.preflight(context.Background(), agent, core.SuperAgentTrigger{SourceID: "msg", Actor: "ou_alice", ThreadKey: "t1"}, accept); err != nil {
		t.Fatalf("the chat starts work at once: %v", err)
	}
	err := h.service.preflight(context.Background(), agent, core.SuperAgentTrigger{SourceID: "meego", Actor: "meego", ThreadKey: "t2"}, accept)
	if err == nil || !strings.Contains(err.Error(), `propose it with a "plan" action`) {
		t.Fatalf("the webhook must ask first: %v", err)
	}
	// AgentMux's own news about a Ticket carries its Source, so follow-on
	// work is asked for the same way.
	err = h.service.preflight(context.Background(), agent, core.SuperAgentTrigger{SourceID: "meego", Actor: "agentmux", Kind: core.SuperAgentTriggerTicketUpdate, ThreadKey: "t2"}, accept)
	if err == nil {
		t.Fatal("follow-on work from a webhook's ticket must ask first too")
	}

	// off on a Source starts its work at once even when the agent asks.
	triggerSources(t, h, core.PlanApprovalAlways,
		meegoSource(map[string]string{"plan_approval": "off"}))
	if got := planApproval(h.agent, "meego"); got != "" {
		t.Fatalf("off on the source = %q", got)
	}
	if got := planApproval(h.agent, "msg"); got != core.PlanApprovalAlways {
		t.Fatalf("a source without its own follows the agent: %q", got)
	}

	for _, config := range []map[string]string{
		{"plan_approval": "sometimes"},
		{"approval_channel_id": "ch1"},
	} {
		_, err := h.service.Save(context.Background(), core.SuperAgent{
			ID: h.agent.ID, Name: "sa", RouterAgentID: "router", Enabled: true, Workers: h.agent.Workers,
			Sources: []core.SuperAgentSource{h.sourceByID("msg"), meegoSource(config)},
		})
		if err == nil {
			t.Fatalf("%v must be refused", config)
		}
	}
}

func TestAWebhookPlanAsksInTheChatWithButtons(t *testing.T) {
	h := newHarness(t)
	triggerSources(t, h, "", meegoSource(map[string]string{"plan_approval": core.PlanApprovalAlways}))
	cards := &cardStub{}
	h.service.cards = cards
	answers := []string{planAnswer, ""}
	h.router.answer = func(core.InvocationRequest) (string, error) {
		answer := answers[0]
		if len(answers) > 1 {
			answers = answers[1:]
		}
		return answer, nil
	}
	h.callback("meego", `{"id":"story-1","actor":"meego","title":"Story 1","text":"Build the export"}`)
	h.settle()

	if prompt := h.router.prompts[0]; !strings.Contains(prompt, "PLANS: This agent needs the requester's approval before any work starts") ||
		!strings.Contains(prompt, "your reply becomes its first line instead of a message of its own: do not announce or restate the plan there") {
		t.Fatalf("prompt:\n%s", prompt)
	}
	if len(cards.posted) != 1 || cards.chats[0] != "ch1/oc_team" {
		t.Fatalf("cards = %+v", cards)
	}
	card := cards.posted[0]
	text := cardText(card)
	// The brain's reply is the card's first line, not a message of its own.
	if card.Sections[0].Markdown != "Here is a plan." {
		t.Fatalf("first section = %q", card.Sections[0].Markdown)
	}
	for _, want := range []string{"Fix and document\n", "Two steps.", "1. **Fix it**", "2. **Document it**  <font color='grey'>local · this machine · medium tier · after a</font>", "[Approve]\n[Decline]"} {
		if !strings.Contains(text, want) {
			t.Fatalf("the card lacks %q:\n%s", want, text)
		}
	}
	if card.Tone != core.ChatCardToneAttention || card.Subtitle != "Waiting for your approval · medium tier · asked by meego" {
		t.Fatalf("card = %+v", card)
	}
	if sent := h.replies.sent(); len(sent) != 0 {
		t.Fatalf("the plan and the reply are one card, nothing else: %q", sent)
	}
	h.store.mu.Lock()
	answer := h.store.triggers[0].Answer
	h.store.mu.Unlock()
	if answer != "Here is a plan." {
		t.Fatalf("the event still records the reply: %q", answer)
	}
	plans, _ := h.service.Plans(context.Background(), h.agent.ID)
	if len(plans) != 1 || plans[0].Card == nil || plans[0].Card.MessageID != "om_card_1" || plans[0].Reply != "Here is a plan." {
		t.Fatalf("plans = %+v", plans)
	}

	buttons := cardButtons(card)
	// Text in a webhook cannot approve; neither can a stranger's press.
	if !h.pressCard("ou_mallory", buttons[0]) {
		t.Fatal("a plan card's press was not claimed")
	}
	if plans, _ := h.service.Plans(context.Background(), h.agent.ID); plans[0].Status != core.SuperAgentPlanPending || len(h.store.allTickets()) != 0 {
		t.Fatalf("a stranger approved: %+v", plans[0])
	}
	if sent := h.replies.sent(); len(sent) != 1 || !strings.Contains(sent[0], "allowed senders") {
		t.Fatalf("sent = %q", sent)
	}

	h.pressCard("ou_alice", buttons[0])
	plans, _ = h.service.Plans(context.Background(), h.agent.ID)
	if plans[0].Status != core.SuperAgentPlanApproved || plans[0].DecidedBy != "ou_alice" || len(plans[0].TicketIDs) != 2 || len(h.store.allTickets()) != 2 {
		t.Fatalf("plan = %+v", plans[0])
	}
	updated := cards.updated[len(cards.updated)-1]
	if len(cardButtons(updated)) != 0 || updated.Tone != core.ChatCardToneDone || !strings.Contains(cardText(updated), "✅ Approved by ou_alice: started 2 tickets.") ||
		updated.Sections[0].Markdown != "Here is a plan." {
		t.Fatalf("updated card = %+v\n%s", updated, cardText(updated))
	}
	if sent := strings.Join(h.replies.sent(), "\n"); strings.Contains(sent, "approved: started") {
		t.Fatalf("the card in the thread's chat already says it:\n%s", sent)
	}
	// A second press finds it decided and leaves it so.
	before := len(cards.updated)
	h.pressCard("ou_alice", buttons[1])
	if plans, _ := h.service.Plans(context.Background(), h.agent.ID); plans[0].Status != core.SuperAgentPlanApproved {
		t.Fatalf("a decided plan changed: %+v", plans[0])
	}
	if sent := h.replies.sent(); !strings.Contains(sent[len(sent)-1], "is approved") || len(cards.updated) != before+1 {
		t.Fatalf("sent = %q, updates = %d", sent, len(cards.updated))
	}
}

func TestDecliningFromTheCardTellsTheBrain(t *testing.T) {
	h := newHarness(t)
	triggerSources(t, h, "", meegoSource(map[string]string{"plan_approval": core.PlanApprovalAlways}))
	cards := &cardStub{}
	h.service.cards = cards
	answers := []string{planAnswer, ""}
	h.router.answer = func(core.InvocationRequest) (string, error) {
		answer := answers[0]
		if len(answers) > 1 {
			answers = answers[1:]
		}
		return answer, nil
	}
	h.callback("meego", `{"id":"story-2","actor":"meego","text":"Build the import"}`)
	h.settle()
	h.pressCard("ou_alice", cardButtons(cards.posted[0])[1])
	h.settle()
	last := h.router.prompts[len(h.router.prompts)-1]
	if !strings.Contains(last, `"kind": "plan"`) || !strings.Contains(last, "was declined by ou_alice; nothing was started") {
		t.Fatalf("the brain must hear the decline:\n%s", last)
	}
	if updated := cards.updated[len(cards.updated)-1]; len(cardButtons(updated)) != 0 || !strings.Contains(cardText(updated), "🚫 Declined by ou_alice") {
		t.Fatalf("updated card:\n%s", cardText(updated))
	}
	if len(h.store.allTickets()) != 0 {
		t.Fatal("a declined plan starts nothing")
	}
}

func TestAGitHubPlanGoesToItsApprovalChat(t *testing.T) {
	h := newHarness(t)
	github := core.SuperAgentSource{ID: "gh", Kind: core.SuperAgentSourceGitHub, Enabled: true, AllowedActors: []string{"alice"},
		Config: map[string]string{"webhook_secret": "gh-secret", "agent_login": "agent", "repo": "o/r",
			"plan_approval": core.PlanApprovalAlways, "approval_channel_id": "ch1", "approval_chat_id": "oc_team"}}
	triggerSources(t, h, "", github)
	h.source = h.sourceByID("gh")
	cards := &cardStub{}
	h.service.cards = cards
	answers := []string{planAnswer, ""}
	h.router.answer = func(core.InvocationRequest) (string, error) {
		answer := answers[0]
		if len(answers) > 1 {
			answers = answers[1:]
		}
		return answer, nil
	}
	h.ingest("alice", "github:o/r#1", "fix it", true)
	h.settle()
	if prompt := h.router.prompts[0]; !strings.Contains(prompt, "AgentMux sends the plan for approval to the Feishu approval chat set on this trigger, not to this thread") {
		t.Fatalf("prompt:\n%s", prompt)
	}
	if len(cards.posted) != 1 || cards.chats[0] != "ch1/oc_team" {
		t.Fatalf("cards = %+v", cards)
	}
	// The card is in another chat, so the issue gets the reply itself.
	if sent := h.replies.sent(); len(sent) != 1 || sent[0] != "Here is a plan." || cards.posted[0].Sections[0].Markdown == "Here is a plan." {
		t.Fatalf("sent = %q, card:\n%s", sent, cardText(cards.posted[0]))
	}
	h.pressCard("ou_alice", cardButtons(cards.posted[0])[0])
	if len(h.store.allTickets()) != 2 {
		t.Fatalf("tickets = %+v", h.store.allTickets())
	}
	// The issue is not where the card is, so it hears that work started.
	if sent := strings.Join(h.replies.sent(), "\n"); !strings.Contains(sent, "Plan “Fix and document” approved: started 2 tickets.") {
		t.Fatalf("sent:\n%s", sent)
	}
}

func TestPlanCardInChinese(t *testing.T) {
	plan := core.SuperAgentPlan{ID: "pln_1", SuperAgentID: "sa", Title: "导出功能", Summary: "先改接口，再补文档。", Tier: core.CostTierHigh, Status: core.SuperAgentPlanPending,
		RequesterName: "meego", Tickets: []core.SuperAgentPlanItem{{Title: "改接口", WorkerID: "auto:codex", Tier: core.CostTierHigh}}}
	plan.Reply = `<at user_id="ou_alice">王宁</at>，Meego 命令行未登录，请先批准只读核查。`
	text := cardText(planCard(plan))
	if !strings.HasPrefix(text, "导出功能\n<at id=ou_alice></at>，Meego 命令行未登录") || !strings.Contains(text, "[批准]\n[拒绝]") || !strings.Contains(planCard(plan).Subtitle, "等待你的批准") {
		t.Fatalf("card:\n%s", text)
	}
	plan.Status, plan.DecidedBy = core.SuperAgentPlanExpired, ""
	if text := cardText(planCard(plan)); !strings.Contains(text, "无人及时处理") || strings.Contains(text, "[批准]") {
		t.Fatalf("expired card:\n%s", text)
	}
}
