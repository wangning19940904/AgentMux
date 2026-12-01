package superagent

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/wangning19940904/AgentMux/core"
)

const questionPost = `I asked the team.
<agentmux-action>{"action":"post","to":"chat:oc_team","text":"Two choices for the export:","questions":[{"question":"Which format?","options":["CSV","JSON"]},{"question":"Who signs off?"}]}</agentmux-action>`

func TestQuestionShapeIsCheckedByTheHost(t *testing.T) {
	many := strings.Repeat(`{"question":"q?"},`, 6)
	for name, block := range map[string]string{
		"six questions":  `{"action":"post","to":"chat:x","questions":[` + strings.TrimSuffix(many, ",") + `]}`,
		"nine options":   `{"action":"post","to":"chat:x","questions":[{"question":"q?","options":["1","2","3","4","5","6","7","8","9"]}]}`,
		"empty question": `{"action":"post","to":"chat:x","questions":[{"question":" "}]}`,
		"empty option":   `{"action":"post","to":"chat:x","questions":[{"question":"q?","options":["a",""]}]}`,
		"twice":          `{"action":"post","to":"chat:x","questions":[{"question":"q?","options":["Yes","yes"]}]}`,
		"pre-answered":   `{"action":"post","to":"chat:x","questions":[{"question":"q?","answer":"yes"}]}`,
		"long option":    `{"action":"post","to":"chat:x","questions":[{"question":"q?","options":["` + strings.Repeat("x", 81) + `"]}]}`,
	} {
		if _, err := parseRouterDecision(actionOpen + block + actionClose); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	if _, err := parseRouterDecision(actionOpen + `{"action":"post","to":"chat:x","questions":[{"question":"q?","options":["a","b"]}]}` + actionClose); err != nil {
		t.Fatalf("questions without text: %v", err)
	}
}

func TestQuestionsGoAsACardAndAnswersComeBackToTheThread(t *testing.T) {
	h := newHarness(t)
	github := h.source
	triggerSources(t, h, "", github)
	cards := &cardStub{}
	h.service.cards = cards
	var answerPrompt string
	h.router.answer = func(req core.InvocationRequest) (string, error) {
		if strings.Contains(req.Input, `"kind": "`+core.SuperAgentTriggerAskAnswer+`"`) {
			answerPrompt = req.Input
			return "", nil
		}
		return questionPost, nil
	}
	trigger := core.SuperAgentTrigger{DedupeKey: "gh-1", ThreadKey: "github:o/r#1", Actor: "alice", Addressed: true, Text: "build the export",
		Reply: json.RawMessage(`{"repo":"o/r","number":1}`)}
	if _, err := h.service.Ingest(context.Background(), h.agent, github, trigger); err != nil {
		t.Fatal(err)
	}
	h.settle()

	if len(cards.posted) != 1 || cards.chats[0] != "ch1/oc_team" {
		t.Fatalf("cards = %+v", cards)
	}
	card := cards.posted[0]
	text := cardText(card)
	for _, want := range []string{"Which format?\n", "Two choices for the export:", "**1. Which format?**", "[CSV]\n[JSON]", "**2. Who signs off?**", "in your own words"} {
		if !strings.Contains(text, want) {
			t.Fatalf("card lacks %q:\n%s", want, text)
		}
	}
	asks, err := h.service.QuestionAsks(context.Background(), h.agent.ID)
	if err != nil || len(asks) != 1 || asks[0].Place != "chat:ch1:oc_team" || len(asks[0].Questions) != 2 {
		t.Fatalf("asks = %+v, %v", asks, err)
	}
	// The question shows where the answer may come in words.
	if view := h.service.asksIn(h.agent.ID, "feishu:ch1:oc_team:om_x", nil); len(view) != 1 || !strings.Contains(strings.Join(view[0].Questions, "\n"), "1. Which format? [A. CSV; B. JSON]") {
		t.Fatalf("asks in the chat = %+v", view)
	}

	buttons := cardButtons(card)
	h.pressCard("ou_mallory", buttons[1])
	if asks, _ := h.service.QuestionAsks(context.Background(), h.agent.ID); asks[0].Questions[0].Answer != "" {
		t.Fatalf("a stranger answered: %+v", asks[0])
	}
	h.pressCard("ou_alice", buttons[1])
	asks, _ = h.service.QuestionAsks(context.Background(), h.agent.ID)
	if got := asks[0].Questions[0]; got.Answer != "JSON" || got.Choice != 2 || got.AnsweredBy != "ou_alice" {
		t.Fatalf("first answer = %+v", got)
	}
	updated := cards.updated[len(cards.updated)-1]
	if len(cardButtons(updated)) != 0 || !strings.Contains(cardText(updated), "✅ JSON (ou_alice)") || updated.Tone != core.ChatCardToneAttention {
		t.Fatalf("card after one answer:\n%s", cardText(updated))
	}
	h.settle()
	if answerPrompt != "" {
		t.Fatal("the brain was told before every question had an answer")
	}
	if _, err := h.service.AnswerQuestions(context.Background(), h.agent.ID, asks[0].ID, []QuestionAnswer{{Index: 0, Choice: 1}}, "Bob"); !errors.Is(err, ErrConflict) {
		t.Fatalf("a second answer to the same question: %v", err)
	}
	if _, err := h.service.AnswerQuestions(context.Background(), h.agent.ID, asks[0].ID, []QuestionAnswer{{Index: 1}}, "Bob"); err == nil {
		t.Fatal("an empty answer was taken")
	}
	if _, err := h.service.AnswerQuestions(context.Background(), h.agent.ID, asks[0].ID, []QuestionAnswer{{Index: 1, Text: "Dana, the export owner"}}, "Bob"); err != nil {
		t.Fatal(err)
	}
	h.settle()
	if asks, _ := h.service.QuestionAsks(context.Background(), h.agent.ID); len(asks) != 0 {
		t.Fatalf("a settled post still waits: %+v", asks)
	}
	if !strings.Contains(answerPrompt, `"kind": "ask_answer"`) || !strings.Contains(answerPrompt, "Answer: JSON (option B, by ou_alice)") ||
		!strings.Contains(answerPrompt, "Answer: Dana, the export owner (in their own words, by Bob)") {
		t.Fatalf("the brain heard:\n%s", answerPrompt)
	}
	if done := cards.updated[len(cards.updated)-1]; done.Tone != core.ChatCardToneDone || strings.Contains(cardText(done), "own words") {
		t.Fatalf("settled card:\n%s", cardText(done))
	}
	h.store.mu.Lock()
	last := h.store.triggers[len(h.store.triggers)-1]
	h.store.mu.Unlock()
	if last.ThreadKey != "github:o/r#1" || last.SourceID != github.ID || string(last.Reply) != `{"repo":"o/r","number":1}` {
		t.Fatalf("answer event = %+v", last)
	}
}

func TestQuestionsWithoutACardGoAsNumberedText(t *testing.T) {
	text := questionText("Pick one:", []core.SuperAgentQuestion{{Question: "Which format?", Options: []string{"CSV", "JSON"}}, {Question: "Who signs off?"}})
	want := "Pick one:\n\n1. Which format?\n   A. CSV   B. JSON\n2. Who signs off?\nReply with your choice for each question (such as 1A) or in your own words."
	if text != want {
		t.Fatalf("text:\n%s", text)
	}
	if zh := questionText("", []core.SuperAgentQuestion{{Question: "用哪种格式？", Options: []string{"CSV"}}}); !strings.Contains(zh, "例如 1A") {
		t.Fatalf("text:\n%s", zh)
	}
}

func TestQuestionsPostedToAThreadWithoutCardsAreRemembered(t *testing.T) {
	h := newHarness(t)
	h.router.answer = func(core.InvocationRequest) (string, error) {
		return `<agentmux-action>{"action":"post","to":"github:o/r#2","questions":[{"question":"Ship today?","options":["Yes","No"]}]}</agentmux-action>`, nil
	}
	h.ingest("alice", "github:o/r#1", "can we ship?", true)
	h.settle()
	sent := h.replies.sentTo(`{"repo":"o/r","number":2}`)
	if len(sent) != 1 || !strings.Contains(sent[0], "1. Ship today?\n   A. Yes   B. No") {
		t.Fatalf("sent = %q", h.replies.sent())
	}
	asks, _ := h.service.QuestionAsks(context.Background(), h.agent.ID)
	if len(asks) != 1 || asks[0].Place != "github:o/r#2" {
		t.Fatalf("asks = %+v", asks)
	}
	h.service.asksMu.Lock()
	stored := h.service.loadAsks(h.agent.ID)
	h.service.asksMu.Unlock()
	if len(stored) != 1 || stored[0].ID == "" {
		t.Fatalf("the post is remembered once, with its questions: %+v", stored)
	}
}
