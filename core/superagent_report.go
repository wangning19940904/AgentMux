package core

import "time"

// SuperAgentTriggerReportFeedback tells the brain that a person rejected a
// memory it had saved, which its daily report listed. It comes from
// AgentMux, on the agent's report thread, and nobody waits for an answer.
const SuperAgentTriggerReportFeedback = "report_feedback"

// Statuses of a task in a daily report.
const (
	SuperAgentReportTaskDone       = "done"
	SuperAgentReportTaskInProgress = "in_progress"
	SuperAgentReportTaskWaiting    = "waiting"
	SuperAgentReportTaskFailed     = "failed"
	SuperAgentReportTaskStopped    = "stopped"
)

// States of a lesson in a daily report. A proposed lesson is in nobody's
// memory yet; a saved one is already in the brain's memory. A person confirms
// or rejects either.
const (
	SuperAgentLessonProposed  = "proposed"
	SuperAgentLessonSaved     = "saved"
	SuperAgentLessonConfirmed = "confirmed"
	SuperAgentLessonRejected  = "rejected"
)

// SuperAgentReport is one daily report of an agent, as AgentMux keeps it: the
// brain's account of the time From to To in parts a card and the Console can
// show, and what people decided about its lessons.
type SuperAgentReport struct {
	ID           string    `json:"id"`
	SuperAgentID string    `json:"super_agent_id"`
	TriggerID    string    `json:"trigger_id,omitempty"`
	Title        string    `json:"title"`
	From         time.Time `json:"from"`
	To           time.Time `json:"to"`
	// Zone is the time zone the report's times are written in.
	Zone      string    `json:"zone,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	// Pending is set until the brain has written the report or failed to;
	// until then only the Tasks AgentMux recorded are there.
	Pending bool `json:"pending,omitempty"`

	Summary        string                      `json:"summary,omitempty"`
	Tasks          []SuperAgentReportTask      `json:"tasks,omitempty"`
	Lessons        []SuperAgentReportLesson    `json:"lessons,omitempty"`
	NeedsAttention []SuperAgentReportAttention `json:"needs_attention,omitempty"`
	Other          []string                    `json:"other,omitempty"`
	// Text is the report as plain text: what was sent where a card cannot
	// go, and the whole report when the brain wrote it without parts.
	Text string `json:"text,omitempty"`
	// Facts says the brain could not write the report, so Text is what
	// AgentMux recorded.
	Facts bool `json:"facts,omitempty"`

	// SentTo is the place the report went to, empty when it stayed in the
	// activity. SendError says why it could not be sent.
	SentTo    string `json:"sent_to,omitempty"`
	SendError string `json:"send_error,omitempty"`
	// Card is the chat card that shows the report, kept so that a decision
	// made anywhere shows on it.
	Card *SuperAgentReportCard `json:"card,omitempty"`
}

// SuperAgentReportCard names a report's card in a chat.
type SuperAgentReportCard struct {
	SourceID  string `json:"source_id,omitempty"`
	ChannelID string `json:"channel_id"`
	ChatID    string `json:"chat_id"`
	MessageID string `json:"message_id"`
}

// SuperAgentReportTask is one piece of work in a report and where it stands.
type SuperAgentReportTask struct {
	Title  string `json:"title"`
	Status string `json:"status"`
	// Detail is what came of it, or where it stands; Next what happens next.
	Detail    string   `json:"detail,omitempty"`
	Next      string   `json:"next,omitempty"`
	TicketIDs []string `json:"ticket_ids,omitempty"`
	// Recorded marks a task AgentMux added from its own records because the
	// brain's report left the Ticket out.
	Recorded bool `json:"recorded,omitempty"`
}

// SuperAgentReportLesson is a rule, procedure or other lesson the day taught
// the agent, written so that someone who was not there can follow it.
type SuperAgentReportLesson struct {
	ID string `json:"id"`
	// Kind is rule, procedure, preference, fact or lesson.
	Kind  string `json:"kind,omitempty"`
	Title string `json:"title"`
	// Title is the rule itself in a sentence, When the situation it applies
	// to, Detail what to do then, and Why the reason.
	When   string `json:"when,omitempty"`
	Detail string `json:"detail,omitempty"`
	Why    string `json:"why,omitempty"`
	// Source is who taught it and when, in the brain's words.
	Source string `json:"source,omitempty"`
	// File is the memory file that holds it: the brain's own for a saved
	// lesson, the one AgentMux wrote for a confirmed one.
	File      string    `json:"file,omitempty"`
	Status    string    `json:"status"`
	DecidedBy string    `json:"decided_by,omitempty"`
	DecidedAt time.Time `json:"decided_at,omitzero"`
}

// SuperAgentReportAttention is something that waits for a person.
type SuperAgentReportAttention struct {
	Title string `json:"title"`
	// Who must act, Detail why and since when, Action what they should do.
	Who       string   `json:"who,omitempty"`
	Detail    string   `json:"detail,omitempty"`
	Action    string   `json:"action,omitempty"`
	TicketIDs []string `json:"ticket_ids,omitempty"`
}
