package core

import "time"

// SuperAgentTicketStop is why a Ticket's worker turn ended without the work
// moving on as it should, as AgentMux saw it: a fixed Reason, what it saw
// (Detail), and when the brain was told (WokeAt). ID is stable for the turn
// and reason, so seeing the same end again records and sends nothing new.
type SuperAgentTicketStop struct {
	ID     string    `json:"id"`
	Reason string    `json:"reason"`
	Detail string    `json:"detail,omitempty"`
	At     time.Time `json:"at"`
	WokeAt time.Time `json:"woke_at,omitzero"`
}

// Stop reasons. Each rests on something AgentMux saw, never on silence alone:
// a worker that only goes quiet is stalled (a supervision signal), not
// exited.
const (
	// SuperAgentStopFinishedWithoutReport is a turn that ended without error
	// and without a final message.
	SuperAgentStopFinishedWithoutReport = "finished_without_report"
	// SuperAgentStopErrored is a turn that failed with an error.
	SuperAgentStopErrored = "errored"
	// SuperAgentStopNeedsInput is a turn that ended waiting for a decision:
	// its report says DECISION NEEDED, or the brain told it a person must
	// answer its question.
	SuperAgentStopNeedsInput = "needs_input"
	// SuperAgentStopExited is a turn whose worker process exited, as its
	// error says.
	SuperAgentStopExited = "exited"
	// SuperAgentStopLost is a turn AgentMux had running that its worker no
	// longer has, such as one that did not survive a restart.
	SuperAgentStopLost = "lost"
	// SuperAgentStopStartUnconfirmed is a turn that failed before its worker
	// showed any sign of starting.
	SuperAgentStopStartUnconfirmed = "start_unconfirmed"
	// SuperAgentStopUsageLimit is a turn that ended at the framework's usage
	// limit.
	SuperAgentStopUsageLimit = "usage_limit"
)
