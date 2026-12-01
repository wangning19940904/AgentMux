package superagent

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/wangning19940904/AgentMux/core"
)

// Worker asks. A worker that needs an answer it cannot find itself asks the
// brain without ending its turn: `amux ask "<question>"` blocks while the
// brain gets a worker_ask event on the Ticket's thread, and prints its
// answer. The host keeps every rule:
//
//   - the call carries the Ticket's token (dispatch.go), so it acts for that
//     Ticket only, and the Ticket's turn must be running;
//   - one question waits at a time, and at most maxAsksPerTurn are asked in
//     one turn;
//   - the worker waits defaultAskWait, or what it asks for up to maxAskWait,
//     then is told nobody answered and to carry on or end its turn with
//     DECISION NEEDED;
//   - the brain's reply to the event goes to the worker, never to the
//     thread. When it decides a person must answer, it asks them through the
//     usual post (asks.go) and the worker is told to end its turn;
//   - an answer that comes after the worker stopped waiting reaches it as a
//     note on the Ticket, like attach;
//   - a question still waiting when the turn ends is closed.

const (
	WorkerAskStartPath       = "/api/v1/super-agents/ask/start"
	WorkerAskReadPath        = "/api/v1/super-agents/ask/read"
	WorkerAskUplinkStartPath = "/uplink/v1/ask/start"
	WorkerAskUplinkReadPath  = "/uplink/v1/ask/read"

	WorkerAskCallStart = "start"
	WorkerAskCallRead  = "read"

	defaultAskWait   = 10 * time.Minute
	maxAskWait       = 30 * time.Minute
	maxAskPoll       = 30 * time.Second
	maxAsksPerTurn   = 3
	maxAskQuestion   = 4000
	maxAskAnswer     = 8000
	maxTicketAsks    = 30
	workerAskPrefix  = "ask_"
	actionAnswer     = "answer"
	workerAskDedupe  = "ask:"
	askEscalatedNote = "A person must answer this. Finish what does not depend on it, then end your turn with DECISION NEEDED: the question, the options and your recommendation. Their answer will reach you as a new message on this Ticket."
	askNoAnswerNote  = "Carry on with what does not depend on it, or end your turn with DECISION NEEDED: the question, the options and your recommendation."
)

// WorkerAskRequest is a worker's call. Start carries the Question and how
// long the worker will wait (WaitSeconds); read names the ask by ID and may
// wait up to 30 seconds for it to change (PollSeconds).
type WorkerAskRequest struct {
	Token       string `json:"token"`
	Question    string `json:"question,omitempty"`
	WaitSeconds int    `json:"wait_seconds,omitempty"`
	ID          string `json:"id,omitempty"`
	PollSeconds int    `json:"poll_seconds,omitempty"`
}

// WorkerAskResult is an ask as its worker sees it. Message is what the
// worker should read: the answer, or what to do without one.
type WorkerAskResult struct {
	ID       string    `json:"id"`
	Status   string    `json:"status"`
	Answer   string    `json:"answer,omitempty"`
	Message  string    `json:"message"`
	AskedAt  time.Time `json:"asked_at"`
	Deadline time.Time `json:"deadline"`
	// AsksLeft is how many more questions the worker may ask this turn.
	AsksLeft int `json:"asks_left"`
}

// workerAsks wakes the callers waiting to read an ask when it changes.
type workerAsks struct {
	mu      sync.Mutex
	changed map[string]chan struct{}
}

func (w *workerAsks) wait(id string) <-chan struct{} {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.changed == nil {
		w.changed = map[string]chan struct{}{}
	}
	ch, ok := w.changed[id]
	if !ok {
		ch = make(chan struct{})
		w.changed[id] = ch
	}
	return ch
}

func (w *workerAsks) signal(id string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if ch, ok := w.changed[id]; ok {
		close(ch)
		delete(w.changed, id)
	}
}

// workerAskBrief tells a Ticket's worker how to ask the brain.
func workerAskBrief(ticket core.SuperAgentTicket, host DispatchHost, token string) string {
	var brief strings.Builder
	brief.WriteString("ASK THE ROUTER: when you need an answer you cannot find yourself (which of two approaches people want, where something is, what was decided before), ask your router and wait for its answer instead of ending your turn.\n")
	command := "amux"
	if ticket.Worker.HostID == "" {
		command = host.Command
	}
	switch {
	case command != "":
		addr := ""
		if ticket.Worker.HostID == "" && host.Addr != "" {
			addr = " --addr " + host.Addr
		}
		fmt.Fprintf(&brief, "- %s ask%s --token %s \"<your question>\"\n", command, addr, token)
		fmt.Fprintf(&brief, "  It waits for the answer and prints it: %d minutes by default, or --wait up to %dm.\n", int(defaultAskWait.Minutes()), int(maxAskWait.Minutes()))
		if ticket.Worker.HostID != "" {
			brief.WriteString("  amux is AgentMux's command on your machine; if it is not on your PATH, it is ~/.agentmux/bin/amux.\n")
		}
	default:
		fmt.Fprintf(&brief, "- Ask: curl -s -X POST http://%s%s -H 'Content-Type: application/json' -d '{\"token\":\"%s\",\"question\":\"<your question>\"}'\n", host.Addr, WorkerAskStartPath, token)
		fmt.Fprintf(&brief, "- Then read the answer, repeating while status is waiting: curl -s -X POST http://%s%s -H 'Content-Type: application/json' -d '{\"token\":\"%s\",\"id\":\"<ask id>\",\"poll_seconds\":30}'\n", host.Addr, WorkerAskReadPath, token)
		brief.WriteString("  The answer's message says what to do.\n")
	}
	fmt.Fprintf(&brief, "The router does not see your conversation: ask one self-contained question, with the options you see and your recommendation. At most %d questions a turn, one at a time. If the answer says a person must decide, or no answer comes in time, finish what does not depend on it and end your turn with DECISION NEEDED.", maxAsksPerTurn)
	return brief.String()
}

// WorkerAsk carries out a worker's call: WorkerAskCallStart or
// WorkerAskCallRead.
func (s *Service) WorkerAsk(ctx context.Context, call string, request WorkerAskRequest) (WorkerAskResult, error) {
	switch call {
	case WorkerAskCallStart:
		return s.startWorkerAsk(ctx, request)
	case WorkerAskCallRead:
		return s.readWorkerAsk(ctx, request)
	}
	return WorkerAskResult{}, dispatchRefusal(http.StatusNotFound, "unknown ask call %q", call)
}

// askWait is how long a worker waits for an answer.
func askWait(seconds int) time.Duration {
	if seconds <= 0 {
		return defaultAskWait
	}
	return min(time.Duration(seconds)*time.Second, maxAskWait)
}

// startWorkerAsk records the question on the Ticket and wakes the brain.
func (s *Service) startWorkerAsk(ctx context.Context, request WorkerAskRequest) (WorkerAskResult, error) {
	ticket, agent, err := s.tokenTicket(ctx, request.Token)
	if err != nil {
		return WorkerAskResult{}, err
	}
	question := strings.TrimSpace(request.Question)
	if question == "" {
		return WorkerAskResult{}, dispatchRefusal(http.StatusBadRequest, "the question is empty")
	}
	if len([]rune(question)) > maxAskQuestion {
		return WorkerAskResult{}, dispatchRefusal(http.StatusBadRequest, "the question is longer than %d characters", maxAskQuestion)
	}
	s.mu.Lock()
	_, turnRunning := s.running[agent.ID+"|"+ticket.ID]
	turnStart := s.turnStarts[ticket.ID]
	s.mu.Unlock()
	if !turnRunning {
		return WorkerAskResult{}, dispatchRefusal(http.StatusConflict, "the Ticket is not running; ask only during your turn")
	}
	now := s.now().UTC()
	ask := core.SuperAgentWorkerAsk{
		ID: workerAskPrefix + uuid.NewString(), Question: question, Status: core.SuperAgentWorkerAskWaiting,
		AskedAt: now, Deadline: now.Add(askWait(request.WaitSeconds)), TurnStart: turnStart,
	}
	var refused error
	var saved core.SuperAgentTicket
	err = s.quietlyMutateTicket(ctx, ticket.ID, func(current *core.SuperAgentTicket) bool {
		if current.Status != core.SuperAgentTicketRunning {
			refused = dispatchRefusal(http.StatusConflict, "the Ticket is not running")
			return false
		}
		asked := 0
		for _, earlier := range current.WorkerAsks {
			if earlier.Status == core.SuperAgentWorkerAskWaiting && now.Before(earlier.Deadline) {
				refused = dispatchRefusal(http.StatusConflict, "your question %s is still waiting for an answer; read it before asking another", earlier.ID)
				return false
			}
			if earlier.TurnStart.Equal(turnStart) {
				asked++
			}
		}
		if asked >= maxAsksPerTurn {
			refused = dispatchRefusal(http.StatusTooManyRequests, "you already asked %d questions this turn, the most you may; carry on, or end your turn with DECISION NEEDED", maxAsksPerTurn)
			return false
		}
		current.WorkerAsks = append(slices.Clone(current.WorkerAsks), ask)
		if len(current.WorkerAsks) > maxTicketAsks {
			current.WorkerAsks = current.WorkerAsks[len(current.WorkerAsks)-maxTicketAsks:]
		}
		saved = *current
		return true
	})
	if err == nil {
		err = refused
	}
	if err != nil {
		return WorkerAskResult{}, err
	}
	if err := s.insertAgentMuxEvent(ctx, *agent, saved, core.SuperAgentTriggerWorkerAsk, "Question from a worker: "+saved.Title,
		workerAskEventText(saved, ask, s.now()), saved.Reply, workerAskDedupe+ask.ID); err != nil {
		s.settleWorkerAsk(ticket.ID, ask.ID, core.SuperAgentWorkerAskExpired, "", false)
		return WorkerAskResult{}, err
	}
	s.appendProgress(saved, "asked the router: "+oneLine(question, 200))
	return s.workerAskResult(saved, ask), nil
}

// workerAskEventText is the worker_ask event the brain reads.
func workerAskEventText(ticket core.SuperAgentTicket, ask core.SuperAgentWorkerAsk, now time.Time) string {
	var text strings.Builder
	fmt.Fprintf(&text, "The worker of ticket %s %q asks you a question in the middle of its turn and is waiting for your answer, for %s more:\n\n%s\n\n",
		ticket.ID, ticket.Title, shortDuration(ask.Deadline.Sub(now)), ask.Question)
	text.WriteString("Your reply to this event is not sent to anyone: AgentMux gives it to the worker as your answer. Answer from what you know: the ticket's instructions, your memory, decisions made, other tickets and their files. Keep it short and concrete.\n")
	fmt.Fprintf(&text, "If only a person can decide, ask that person with post, in the place they will see it (AgentMux remembers it as a question you asked), and add {\"action\":\"answer\",\"ticket_id\":%q,\"escalate\":true,\"text\":\"<whom you asked and what>\"}: the worker is then told to end its turn with DECISION NEEDED, and you attach the person's answer to the ticket when it comes. An empty reply tells the worker you have no answer.\n", ticket.ID)
	return text.String()
}

// readWorkerAsk returns one of the token's Ticket's asks, waiting a while
// for a waiting one to change when asked to.
func (s *Service) readWorkerAsk(ctx context.Context, request WorkerAskRequest) (WorkerAskResult, error) {
	ticket, _, err := s.tokenTicket(ctx, request.Token)
	if err != nil {
		return WorkerAskResult{}, err
	}
	id := strings.TrimSpace(request.ID)
	ask, ok := findWorkerAsk(*ticket, id)
	if !ok {
		return WorkerAskResult{}, dispatchRefusal(http.StatusNotFound, "this Ticket has no question %q", id)
	}
	if ask.Status == core.SuperAgentWorkerAskWaiting && request.PollSeconds > 0 {
		changed := s.workerAsks.wait(id)
		// Read again: it may have changed before the wait was set up.
		if current, err := s.store.GetSuperAgentTicket(ctx, ticket.ID); err == nil && current != nil {
			ticket = current
			ask, _ = findWorkerAsk(*ticket, id)
		}
		if ask.Status == core.SuperAgentWorkerAskWaiting {
			wait := min(time.Duration(request.PollSeconds)*time.Second, maxAskPoll, max(ask.Deadline.Sub(s.now()), 0))
			timer := time.NewTimer(wait)
			select {
			case <-changed:
			case <-timer.C:
			case <-ctx.Done():
			}
			timer.Stop()
			if current, err := s.store.GetSuperAgentTicket(ctx, ticket.ID); err == nil && current != nil {
				ticket = current
				ask, _ = findWorkerAsk(*ticket, id)
			}
		}
	}
	if ask.Status == core.SuperAgentWorkerAskWaiting && !s.now().Before(ask.Deadline) {
		s.settleWorkerAsk(ticket.ID, id, core.SuperAgentWorkerAskExpired, "", false)
		if current, err := s.store.GetSuperAgentTicket(ctx, ticket.ID); err == nil && current != nil {
			ticket = current
			ask, _ = findWorkerAsk(*ticket, id)
		}
	}
	return s.workerAskResult(*ticket, ask), nil
}

func findWorkerAsk(ticket core.SuperAgentTicket, id string) (core.SuperAgentWorkerAsk, bool) {
	index := slices.IndexFunc(ticket.WorkerAsks, func(ask core.SuperAgentWorkerAsk) bool { return ask.ID == id })
	if id == "" || index < 0 {
		return core.SuperAgentWorkerAsk{}, false
	}
	return ticket.WorkerAsks[index], true
}

func (s *Service) workerAskResult(ticket core.SuperAgentTicket, ask core.SuperAgentWorkerAsk) WorkerAskResult {
	asked := 0
	for _, earlier := range ticket.WorkerAsks {
		if earlier.TurnStart.Equal(ask.TurnStart) {
			asked++
		}
	}
	return WorkerAskResult{
		ID: ask.ID, Status: ask.Status, Answer: ask.Answer, Message: workerAskMessage(ask),
		AskedAt: ask.AskedAt, Deadline: ask.Deadline, AsksLeft: max(maxAsksPerTurn-asked, 0),
	}
}

// workerAskMessage is what the worker is told about its question.
func workerAskMessage(ask core.SuperAgentWorkerAsk) string {
	switch ask.Status {
	case core.SuperAgentWorkerAskWaiting:
		return "Waiting for the router's answer."
	case core.SuperAgentWorkerAskAnswered:
		return ask.Answer
	case core.SuperAgentWorkerAskEscalated:
		return strings.TrimSpace(ask.Answer + "\n\n" + askEscalatedNote)
	case core.SuperAgentWorkerAskClosed:
		return "Your turn ended before the router answered."
	}
	if ask.Answer != "" {
		return ask.Answer + "\n\n" + askNoAnswerNote
	}
	if !ask.AnsweredAt.IsZero() {
		return "The router had no answer. " + askNoAnswerNote
	}
	return fmt.Sprintf("No answer came within %s. %s", shortDuration(ask.Deadline.Sub(ask.AskedAt)), askNoAnswerNote)
}

// settleWorkerAsk records how a waiting ask ended and wakes whoever reads
// it. It reports whether the ask was still waiting.
func (s *Service) settleWorkerAsk(ticketID, askID, status, answer string, answered bool) bool {
	ctx, cancel := context.WithTimeout(context.Background(), helperRecordTimeout)
	defer cancel()
	now := s.now().UTC()
	settled := false
	err := s.quietlyMutateTicket(ctx, ticketID, func(ticket *core.SuperAgentTicket) bool {
		index := slices.IndexFunc(ticket.WorkerAsks, func(ask core.SuperAgentWorkerAsk) bool { return ask.ID == askID })
		if index < 0 || ticket.WorkerAsks[index].Status != core.SuperAgentWorkerAskWaiting {
			return false
		}
		ticket.WorkerAsks = slices.Clone(ticket.WorkerAsks)
		ask := &ticket.WorkerAsks[index]
		ask.Status, ask.Answer = status, truncateRunes(strings.TrimSpace(answer), maxAskAnswer)
		if answered {
			ask.AnsweredAt = now
		}
		settled = true
		return true
	})
	if err != nil {
		s.log.Warn("record a worker's question", "ticket", ticketID, "ask", askID, "err", err)
	}
	s.workerAsks.signal(askID)
	return settled
}

// endWorkerAsks closes a Ticket's waiting asks when its turn ends.
func (s *Service) endWorkerAsks(ticketID string) {
	ctx, cancel := context.WithTimeout(context.Background(), helperRecordTimeout)
	defer cancel()
	var closed []string
	err := s.quietlyMutateTicket(ctx, ticketID, func(ticket *core.SuperAgentTicket) bool {
		for index := range ticket.WorkerAsks {
			if ticket.WorkerAsks[index].Status == core.SuperAgentWorkerAskWaiting {
				if closed == nil {
					ticket.WorkerAsks = slices.Clone(ticket.WorkerAsks)
				}
				ticket.WorkerAsks[index].Status = core.SuperAgentWorkerAskClosed
				closed = append(closed, ticket.WorkerAsks[index].ID)
			}
		}
		return len(closed) > 0
	})
	if err != nil {
		s.log.Warn("close a ticket's questions", "ticket", ticketID, "err", err)
	}
	for _, id := range closed {
		s.workerAsks.signal(id)
	}
}

// askIDOf is the ask a worker_ask event is about.
func askIDOf(trigger core.SuperAgentTrigger) string {
	id, _ := strings.CutPrefix(trigger.DedupeKey, workerAskDedupe)
	return id
}

// takeWorkerAnswer reads the brain's answer to a worker_ask event: an answer
// action for the event's Ticket, or else its reply. Either way the reply is
// not sent to the thread. Answer actions for other Tickets stay for apply.
func (s *Service) takeWorkerAnswer(ctx context.Context, agent core.SuperAgent, trigger core.SuperAgentTrigger, decision routerDecision) (routerDecision, []string) {
	ticketID := trigger.SubjectTicketID
	var answer *routerAction
	kept := decision.Actions[:0:0]
	for _, action := range decision.Actions {
		if action.Action == actionAnswer && answer == nil && (strings.TrimSpace(action.TicketID) == "" || strings.TrimSpace(action.TicketID) == ticketID) {
			answer = &action
			continue
		}
		kept = append(kept, action)
	}
	reply := strings.TrimSpace(decision.Reply)
	decision.Actions, decision.Reply = kept, ""
	text, escalate := reply, false
	if answer != nil {
		text, escalate = firstNonEmpty(strings.TrimSpace(answer.Text), reply), answer.Escalate
		if answer.Reason != "" {
			decision.Reason = strings.TrimPrefix(decision.Reason+"; "+answer.Reason, "; ")
		}
	}
	note, err := s.answerWorkerAsk(ctx, agent, trigger, ticketID, askIDOf(trigger), text, escalate)
	if err != nil {
		return decision, []string{"answer: " + err.Error()}
	}
	return decision, []string{note}
}

// answerWorkerAsk gives the worker of a Ticket the brain's answer to its
// question: askID, or the latest one waiting. An answer that comes after the
// worker stopped waiting is passed to the Ticket as a note.
func (s *Service) answerWorkerAsk(ctx context.Context, agent core.SuperAgent, trigger core.SuperAgentTrigger, ticketID, askID, text string, escalate bool) (string, error) {
	ticket, err := s.agentTicket(ctx, agent.ID, ticketID)
	if err != nil {
		return "", err
	}
	if askID == "" {
		for index := len(ticket.WorkerAsks) - 1; index >= 0; index-- {
			if ticket.WorkerAsks[index].Status == core.SuperAgentWorkerAskWaiting {
				askID = ticket.WorkerAsks[index].ID
				break
			}
		}
	}
	ask, ok := findWorkerAsk(*ticket, askID)
	if !ok {
		if strings.TrimSpace(text) == "" {
			return "", fmt.Errorf("ticket %s has no question waiting", ticketID)
		}
		ask = core.SuperAgentWorkerAsk{Status: core.SuperAgentWorkerAskClosed}
	}
	text = strings.TrimSpace(text)
	if ask.Status == core.SuperAgentWorkerAskWaiting && s.now().Before(ask.Deadline) {
		status := core.SuperAgentWorkerAskAnswered
		switch {
		case escalate:
			status = core.SuperAgentWorkerAskEscalated
		case text == "":
			status = core.SuperAgentWorkerAskExpired
		}
		if s.settleWorkerAsk(ticketID, askID, status, text, true) {
			switch status {
			case core.SuperAgentWorkerAskEscalated:
				return "told the worker of " + ticketID + " a person must answer its question", nil
			case core.SuperAgentWorkerAskExpired:
				return "had no answer for the worker of " + ticketID, nil
			}
			return "answered the worker of " + ticketID, nil
		}
		if current, err := s.agentTicket(ctx, agent.ID, ticketID); err == nil {
			ask, _ = findWorkerAsk(*current, askID)
		}
	}
	if ask.Status == core.SuperAgentWorkerAskWaiting {
		s.settleWorkerAsk(ticketID, askID, core.SuperAgentWorkerAskExpired, "", false)
	}
	if text == "" {
		return "had no answer for the worker of " + ticketID + ", which no longer waited", nil
	}
	// The worker stopped waiting: the answer reaches it like attach.
	var note strings.Builder
	note.WriteString("Answer to the question you asked the router earlier, which came after you stopped waiting")
	if ask.Question != "" {
		note.WriteString(" (" + oneLine(ask.Question, 300) + ")")
	}
	note.WriteString(":\n" + text)
	if escalate {
		note.WriteString("\n\nThe router asked a person to decide; their answer will reach you as a new message.")
	}
	if err := s.attach(ctx, agent, ticketID, trigger, note.String()); err != nil {
		return "", err
	}
	return "passed a late answer to " + ticketID, nil
}

// failWorkerAsk tells a waiting worker the brain could not answer.
func (s *Service) failWorkerAsk(trigger core.SuperAgentTrigger) {
	if id := askIDOf(trigger); id != "" {
		s.settleWorkerAsk(trigger.SubjectTicketID, id, core.SuperAgentWorkerAskExpired, "The router could not answer.", true)
	}
}

// askProgress is the time a waiting question counts as progress, so a worker
// waiting for the brain is not taken for a stalled one.
func askProgress(ticket core.SuperAgentTicket, now time.Time) time.Time {
	var latest time.Time
	for _, ask := range ticket.WorkerAsks {
		switch {
		case ask.Status == core.SuperAgentWorkerAskWaiting && now.Before(ask.Deadline):
			return now
		case ask.AnsweredAt.After(latest):
			latest = ask.AnsweredAt
		case ask.AskedAt.After(latest):
			latest = ask.AskedAt
		}
	}
	return latest
}

// ForwardWorkerAsk passes an ask call for a Ticket on another machine up this
// machine's hub link, and returns the answer as it came.
func (s *Service) ForwardWorkerAsk(ctx context.Context, call, home string, body []byte) (int, []byte, error) {
	switch call {
	case WorkerAskCallStart:
		return s.forwardTicketCall(ctx, home, WorkerAskStartPath, WorkerAskUplinkStartPath, body)
	case WorkerAskCallRead:
		return s.forwardTicketCall(ctx, home, WorkerAskReadPath, WorkerAskUplinkReadPath, body)
	}
	return 0, nil, fmt.Errorf("unknown ask call %q", call)
}
