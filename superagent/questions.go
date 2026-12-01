package superagent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/google/uuid"

	"github.com/wangning19940904/AgentMux/core"
)

// Structured questions. A post may carry 1 to 5 questions, each with up to 8
// options, for the people it goes to. The host checks their shape, then sends
// them as a card with a button per option where a card can go (a Feishu
// chat), and as numbered text elsewhere. A person may always answer in their
// own words instead, in the chat or in the Console. The post is remembered as
// an ask (asks.go) like any other; a press or a Console answer is recorded on
// it, decided by the code, never by the brain, and only an allowed sender of
// one of the agent's chat Sources on the card's channel may press. Once every
// question has an answer, the thread that waits gets an ask_answer event with
// them, and the card is redrawn without buttons.

const (
	maxQuestions        = 5
	maxQuestionOptions  = 8
	maxQuestionText     = 300
	maxQuestionOption   = 80
	maxQuestionAnswer   = 2000
	questionCardAction  = "super_agent_question"
	questionAskPrefix   = "qa_"
	questionAnswerDedup = "questions:"
)

// checkQuestions checks the questions of a post.
func checkQuestions(questions []core.SuperAgentQuestion) error {
	if len(questions) == 0 {
		return nil
	}
	if len(questions) > maxQuestions {
		return fmt.Errorf("a post carries at most %d questions, not %d", maxQuestions, len(questions))
	}
	for index, question := range questions {
		text := strings.TrimSpace(question.Question)
		if text == "" {
			return fmt.Errorf("question %d is empty", index+1)
		}
		if len([]rune(text)) > maxQuestionText {
			return fmt.Errorf("question %d is longer than %d characters", index+1, maxQuestionText)
		}
		if len(question.Options) > maxQuestionOptions {
			return fmt.Errorf("question %d has %d options; at most %d", index+1, len(question.Options), maxQuestionOptions)
		}
		seen := map[string]bool{}
		for _, option := range question.Options {
			option = strings.TrimSpace(option)
			if option == "" {
				return fmt.Errorf("question %d has an empty option", index+1)
			}
			if len([]rune(option)) > maxQuestionOption {
				return fmt.Errorf("an option of question %d is longer than %d characters", index+1, maxQuestionOption)
			}
			if seen[strings.ToLower(option)] {
				return fmt.Errorf("question %d lists the option %q twice", index+1, option)
			}
			seen[strings.ToLower(option)] = true
		}
		if question.Answer != "" || question.Choice != 0 || question.AnsweredBy != "" {
			return fmt.Errorf("question %d comes with an answer; only people answer", index+1)
		}
	}
	return nil
}

// cleanQuestions trims a checked post's questions.
func cleanQuestions(questions []core.SuperAgentQuestion) []core.SuperAgentQuestion {
	out := make([]core.SuperAgentQuestion, 0, len(questions))
	for _, question := range questions {
		clean := core.SuperAgentQuestion{Question: strings.TrimSpace(question.Question)}
		for _, option := range question.Options {
			clean.Options = append(clean.Options, strings.TrimSpace(option))
		}
		out = append(out, clean)
	}
	return out
}

// questionWords are the words AgentMux puts on a question card and text.
type questionWords struct {
	tag, waiting, answered, answeredBy, orReply, reply, letters string
}

var questionEnglish = questionWords{
	tag: "Question", waiting: "Waiting for your answer", answered: "Answered",
	answeredBy: "✅ %s (%s)", orReply: "Or reply in this chat in your own words. You can also answer in the AgentMux Console.",
	reply: "Reply with your choice for each question (such as 1A) or in your own words.", letters: "ABCDEFGH",
}

var questionChinese = questionWords{
	tag: "问题", waiting: "等待你的回答", answered: "已回答",
	answeredBy: "✅ %s（%s）", orReply: "也可以直接在本群用自己的话回复，或在 AgentMux 控制台中回答。",
	reply: "请按题号回复你的选择（例如 1A），或直接用自己的话回答。", letters: "ABCDEFGH",
}

func questionWordsFor(text string, questions []core.SuperAgentQuestion) questionWords {
	sample := text
	for _, question := range questions {
		sample += question.Question
	}
	if mostlyChinese(sample) {
		return questionChinese
	}
	return questionEnglish
}

// questionText is a post with questions as plain text, for places without
// cards.
func questionText(text string, questions []core.SuperAgentQuestion) string {
	words := questionWordsFor(text, questions)
	var out strings.Builder
	if text = strings.TrimSpace(text); text != "" {
		out.WriteString(text + "\n\n")
	}
	for index, question := range questions {
		fmt.Fprintf(&out, "%d. %s\n", index+1, question.Question)
		if len(question.Options) > 0 {
			var options []string
			for number, option := range question.Options {
				options = append(options, fmt.Sprintf("%c. %s", words.letters[number], option))
			}
			out.WriteString("   " + strings.Join(options, "   ") + "\n")
		}
	}
	out.WriteString(words.reply)
	return out.String()
}

// questionCard draws a post with questions in its current state.
func questionCard(agentID string, ask pendingAsk) core.ChatCard {
	words := questionWordsFor(ask.Text, ask.Questions)
	grey := func(text string) string { return "<font color='grey'>" + text + "</font>" }
	open := slices.ContainsFunc(ask.Questions, func(question core.SuperAgentQuestion) bool { return question.Answer == "" })
	card := core.ChatCard{Title: cardInline(oneLine(ask.Questions[0].Question, cardTitle)), Tag: words.tag, Subtitle: words.answered, Tone: core.ChatCardToneDone}
	if open {
		card.Subtitle, card.Tone = words.waiting, core.ChatCardToneAttention
	}
	if text := strings.TrimSpace(ask.Text); text != "" {
		card.Sections = append(card.Sections, core.ChatCardSection{Markdown: cardMentions(text)})
	}
	for index, question := range ask.Questions {
		section := core.ChatCardSection{Markdown: fmt.Sprintf("**%d. %s**", index+1, cardInline(question.Question)), Divider: true}
		if question.Answer != "" {
			section.Markdown += "\n" + fmt.Sprintf(words.answeredBy, cardInline(oneLine(question.Answer, maxReportLine)), cardInline(question.AnsweredBy))
		} else {
			for number, option := range question.Options {
				section.Buttons = append(section.Buttons, core.ChatCardButton{
					Label: option, Action: questionCardAction,
					Value: map[string]string{"agent": agentID, "ask": ask.ID, "q": strconv.Itoa(index), "o": strconv.Itoa(number + 1)},
				})
			}
		}
		card.Sections = append(card.Sections, section)
	}
	if open {
		card.Sections = append(card.Sections, core.ChatCardSection{Markdown: grey(words.orReply), Divider: true})
	}
	return card
}

// postQuestions sends a post with questions, as a card where one can go and
// as text elsewhere, and remembers it as an ask with its questions.
func (s *Service) postQuestions(ctx context.Context, agent core.SuperAgent, trigger core.SuperAgentTrigger, target destination, action routerAction, class deliveryClass) (string, error) {
	ask := pendingAsk{
		ID: questionAskPrefix + uuid.NewString(), At: s.now().UTC(), Place: destinationPlace(target.reply),
		Text: truncateRunes(strings.TrimSpace(action.Text), 2000), Questions: cleanQuestions(action.Questions),
		FromThread: trigger.ThreadKey, FromSource: trigger.SourceID, FromReply: trigger.Reply,
	}
	note := ""
	if place, ok := s.questionCardPlace(agent, target); ok {
		messageID, err := s.cards.PostChatCard(ctx, place.ChannelID, place.ChatID, place.threadTarget(), questionCard(agent.ID, ask))
		if err == nil {
			ask.Card = &core.SuperAgentPlanCard{ChannelID: place.ChannelID, ChatID: place.ChatID, MessageID: messageID}
			s.rememberSent(ctx, agent.ID, messageID, questionText(ask.Text, ask.Questions), sentAbout{Thread: trigger.ThreadKey}, chatKey(place.ChannelID, place.ChatID))
			note = "as a card with options"
		} else if ctx.Err() == nil {
			s.log.Warn("question card refused; sending text", "super_agent", agent.ID, "err", err)
		}
	}
	if ask.Card == nil {
		var err error
		if note, err = s.deliver(ctx, agent, target.sourceID, target.reply, questionText(ask.Text, ask.Questions), class); err != nil {
			return "", err
		}
	}
	s.notePost(agent.ID, trigger.ThreadKey, trigger.SourceID, trigger.Reply, target, ask.Text)
	s.asksMu.Lock()
	asks := s.loadAsks(agent.ID)
	// notePost remembered it as a free-text ask when it goes to another
	// place; this one replaces that.
	asks = slices.DeleteFunc(asks, func(other pendingAsk) bool {
		return other.ID == "" && other.At.Equal(ask.At) && other.FromThread == ask.FromThread && other.Place == ask.Place
	})
	s.saveAsks(agent.ID, append(asks, ask))
	s.asksMu.Unlock()
	return note, nil
}

// questionCardPlace is the chat a post's card goes to, when it can go as one.
func (s *Service) questionCardPlace(agent core.SuperAgent, target destination) (feishuReply, bool) {
	if s.cards == nil {
		return feishuReply{}, false
	}
	source, ok := replySource(agent, target.sourceID)
	if !ok {
		return feishuReply{}, false
	}
	return reportCardPlace(source, target.reply)
}

// QuestionAnswer answers one question of a post: Choice names an option,
// from 1, or Text gives words of the person's own.
type QuestionAnswer struct {
	Index  int    `json:"index"`
	Choice int    `json:"choice,omitempty"`
	Text   string `json:"text,omitempty"`
}

// QuestionAsks lists an agent's posts with questions still waiting for
// answers, newest first.
func (s *Service) QuestionAsks(ctx context.Context, agentID string) ([]core.SuperAgentQuestionAsk, error) {
	agent, err := s.store.GetSuperAgent(ctx, agentID)
	if err != nil {
		return nil, err
	}
	if agent == nil {
		return nil, ErrNotFound
	}
	s.asksMu.Lock()
	asks := s.loadAsks(agentID)
	s.asksMu.Unlock()
	out := []core.SuperAgentQuestionAsk{}
	for index := len(asks) - 1; index >= 0; index-- {
		if len(asks[index].Questions) > 0 {
			out = append(out, questionAskView(asks[index]))
		}
	}
	return out, nil
}

func questionAskView(ask pendingAsk) core.SuperAgentQuestionAsk {
	return core.SuperAgentQuestionAsk{
		ID: ask.ID, Place: ask.Place, OnBehalfOf: describeThread(ask.FromThread, "", nil), Text: ask.Text,
		Questions: slices.Clone(ask.Questions), AskedAt: ask.At,
	}
}

// AnswerQuestions records people's answers to a post's questions. Once every
// question has one, the post is settled and the thread that waits is told.
// A question already answered keeps its first answer; answering only such
// questions is ErrConflict.
func (s *Service) AnswerQuestions(ctx context.Context, agentID, askID string, answers []QuestionAnswer, by string) (core.SuperAgentQuestionAsk, error) {
	agent, err := s.store.GetSuperAgent(ctx, agentID)
	if err != nil {
		return core.SuperAgentQuestionAsk{}, err
	}
	if agent == nil {
		return core.SuperAgentQuestionAsk{}, ErrNotFound
	}
	if len(answers) == 0 {
		return core.SuperAgentQuestionAsk{}, errors.New("give at least one answer")
	}
	now := s.now().UTC()
	s.asksMu.Lock()
	asks := s.loadAsks(agentID)
	index := slices.IndexFunc(asks, func(ask pendingAsk) bool { return ask.ID == askID && len(ask.Questions) > 0 })
	if askID == "" || index < 0 {
		s.asksMu.Unlock()
		return core.SuperAgentQuestionAsk{}, ErrNotFound
	}
	ask := asks[index]
	ask.Questions = slices.Clone(ask.Questions)
	changed := 0
	var problem error
	for _, answer := range answers {
		if answer.Index < 0 || answer.Index >= len(ask.Questions) {
			problem = fmt.Errorf("there is no question %d", answer.Index+1)
			break
		}
		question := &ask.Questions[answer.Index]
		if question.Answer != "" {
			continue
		}
		text := strings.TrimSpace(answer.Text)
		switch {
		case answer.Choice != 0:
			if answer.Choice < 1 || answer.Choice > len(question.Options) {
				problem = fmt.Errorf("question %d has no option %d", answer.Index+1, answer.Choice)
			} else {
				question.Answer, question.Choice = question.Options[answer.Choice-1], answer.Choice
			}
		case text != "":
			question.Answer = truncateRunes(text, maxQuestionAnswer)
		default:
			problem = fmt.Errorf("the answer to question %d is empty", answer.Index+1)
		}
		if problem != nil {
			break
		}
		question.AnsweredBy, question.AnsweredAt = firstNonEmpty(strings.TrimSpace(by), "someone"), now
		changed++
	}
	if problem == nil && changed == 0 {
		problem = fmt.Errorf("%w: these questions were already answered", ErrConflict)
	}
	if problem != nil {
		s.asksMu.Unlock()
		return questionAskView(asks[index]), problem
	}
	complete := !slices.ContainsFunc(ask.Questions, func(question core.SuperAgentQuestion) bool { return question.Answer == "" })
	if complete {
		asks = slices.Delete(asks, index, index+1)
	} else {
		asks[index] = ask
	}
	s.saveAsks(agentID, asks)
	s.asksMu.Unlock()
	if ask.Card != nil && s.cards != nil {
		if err := s.cards.UpdateChatCard(ctx, ask.Card.ChannelID, ask.Card.MessageID, questionCard(agentID, ask)); err != nil && ctx.Err() == nil {
			s.log.Warn("update question card", "super_agent", agentID, "ask", ask.ID, "err", err)
		}
	}
	if complete {
		if err := s.wakeForAnswers(ctx, *agent, ask); err != nil {
			return questionAskView(ask), err
		}
	}
	return questionAskView(ask), nil
}

// wakeForAnswers tells the thread that waits on a post's questions what
// people answered.
func (s *Service) wakeForAnswers(ctx context.Context, agent core.SuperAgent, ask pendingAsk) error {
	var text strings.Builder
	fmt.Fprintf(&text, "People answered the questions you asked in %s on behalf of this thread:\n", ask.Place)
	words := questionWordsFor(ask.Text, ask.Questions)
	for index, question := range ask.Questions {
		how := "in their own words"
		if question.Choice > 0 {
			how = fmt.Sprintf("option %c", words.letters[question.Choice-1])
		}
		fmt.Fprintf(&text, "%d. %s\n   Answer: %s (%s, by %s)\n", index+1, question.Question, question.Answer, how, question.AnsweredBy)
	}
	text.WriteString("\nPass the answers to whoever waits on this thread and act on them, such as attaching them to the ticket they unblock.\n")
	source, _ := replySource(agent, ask.FromSource)
	now := s.now().UTC()
	trigger := core.SuperAgentTrigger{
		ID: "sat_" + uuid.NewString(), SuperAgentID: agent.ID, SourceID: ask.FromSource, SourceKind: source.Kind,
		DedupeKey: questionAnswerDedup + ask.ID, ThreadKey: ask.FromThread,
		Actor: "agentmux", ActorName: "AgentMux", Addressed: true, Kind: core.SuperAgentTriggerAskAnswer,
		Title: "Answers: " + oneLine(ask.Questions[0].Question, 120), Text: text.String(), Reply: ask.FromReply,
		Disposition: core.SuperAgentDispositionPending, ReceivedAt: now, UpdatedAt: now,
	}
	if _, err := s.store.InsertSuperAgentTrigger(ctx, trigger); err != nil {
		return err
	}
	s.notify()
	return nil
}

// questionCardPress is a pressed option on a question card.
type questionCardPress struct {
	Action   string `json:"agentmux_action"`
	Agent    string `json:"agent"`
	Ask      string `json:"ask"`
	Question string `json:"q"`
	Option   string `json:"o"`
}

// handleQuestionCard takes a press on a question card. It reports whether the
// press was a question card's.
func (s *Service) handleQuestionCard(ctx context.Context, msg *core.Message) bool {
	if msg.Callback == nil || !strings.Contains(msg.Callback.ActionValue, questionCardAction) {
		return false
	}
	var press questionCardPress
	if json.Unmarshal([]byte(msg.Callback.ActionValue), &press) != nil || press.Action != questionCardAction {
		return false
	}
	agent, err := s.store.GetSuperAgent(ctx, press.Agent)
	if err != nil || agent == nil {
		s.log.Warn("question card for an unknown agent", "super_agent", press.Agent, "err", err)
		return true
	}
	say := func(text string) { s.answerCardPress(ctx, agent.ID, msg, text) }
	if !feishuDecider(*agent, msg.ChannelID, msg.UserID) {
		s.log.Warn("question card pressed by someone who is not an allowed sender", "super_agent", agent.ID, "actor", msg.UserID)
		say("Only people on this agent's allowed senders list can answer its questions here.")
		return true
	}
	question, qErr := strconv.Atoi(press.Question)
	option, oErr := strconv.Atoi(press.Option)
	if qErr != nil || oErr != nil {
		return true
	}
	_, err = s.AnswerQuestions(ctx, agent.ID, press.Ask, []QuestionAnswer{{Index: question, Choice: option}}, s.cardPresser(ctx, msg))
	switch {
	case err == nil:
	case errors.Is(err, ErrNotFound):
		say("AgentMux no longer keeps this question.")
	case errors.Is(err, ErrConflict):
		say("This question was already answered.")
	default:
		say("That could not be done: " + oneLine(err.Error(), maxReportLine))
	}
	return true
}

// questionLines are a post's questions as the brain is shown them under
// QUESTIONS YOU ASKED HERE, so it can read a reply such as "1A".
func questionLines(questions []core.SuperAgentQuestion) []string {
	var lines []string
	words := questionWordsFor("", questions)
	for index, question := range questions {
		line := fmt.Sprintf("%d. %s", index+1, question.Question)
		if len(question.Options) > 0 {
			var options []string
			for number, option := range question.Options {
				options = append(options, fmt.Sprintf("%c. %s", words.letters[number], option))
			}
			line += " [" + strings.Join(options, "; ") + "]"
		}
		if question.Answer != "" {
			line += " answered: " + oneLine(question.Answer, 200) + " by " + question.AnsweredBy
		}
		lines = append(lines, line)
	}
	return lines
}
