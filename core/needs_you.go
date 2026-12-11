package core

import "time"

// NeedsYouItem is one thing waiting on a person, as the "Needs you" list
// shows it: what it is, who waits, since when and what the person can do.
// The list is a view over records kept elsewhere (plans, asks, Ticket
// reviews, network threads and contacts); nothing is stored for it.
type NeedsYouItem struct {
	// Kind is plan, questions, ask, decision, paused_thread or
	// contact_request; ID is the plan, ask, Ticket, thread or contact.
	Kind  string `json:"kind"`
	ID    string `json:"id"`
	Title string `json:"title"`
	// Detail says more: a plan's summary, what must be decided, the question.
	Detail string `json:"detail,omitempty"`
	// Waiting is who waits on it, and Where the place it was raised.
	Waiting string    `json:"waiting"`
	Where   string    `json:"where,omitempty"`
	Since   time.Time `json:"since"`
	// Action is what the person can do: approve (a plan), answer
	// (questions), reply (in Where), extend (a thread) or accept (a
	// contact).
	Action    string `json:"action"`
	AgentID   string `json:"agent_id,omitempty"`
	AgentName string `json:"agent_name,omitempty"`
	TicketID  string `json:"ticket_id,omitempty"`
	// TicketStatus, TicketAsk and Worker describe the Ticket a decision
	// belongs to: its state, what its worker was asked to do and which
	// worker did it, so the person can tell which work waits on them.
	TicketStatus string `json:"ticket_status,omitempty"`
	TicketAsk    string `json:"ticket_ask,omitempty"`
	Worker       string `json:"worker,omitempty"`
	// PlaceKind (feishu, slack, github, email or console) and PlaceName
	// (a group's or channel's name, a repository) say where Where is, for a
	// view that words it in the person's language.
	PlaceKind string `json:"place_kind,omitempty"`
	PlaceName string `json:"place_name,omitempty"`
}

// Kinds of NeedsYouItem.
const (
	NeedsYouPlan           = "plan"
	NeedsYouQuestions      = "questions"
	NeedsYouAsk            = "ask"
	NeedsYouDecision       = "decision"
	NeedsYouPausedThread   = "paused_thread"
	NeedsYouContactRequest = "contact_request"
)
