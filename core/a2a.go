package core

import (
	"strings"
	"time"
)

// A2A gateway (docs/architecture/agent-network.md §9). An agent whose
// SuperAgent.A2A is on is served over the A2A protocol at its card's handle
// on the hub's network listener. A caller authenticates with a key the card's
// owner issued. Each key stands for one caller: a mail party of its own,
// agent:<key id>, with an accepted contact to the card's subject, so the
// mailbox's rules and the network's controls apply to it as to any other
// party of another owner. A request becomes mail from that party, and the
// agent's reply to it becomes the A2A task's result.

// A2ACallerPrefix starts the id of an A2A key, and so the mail address of the
// caller it stands for. No agent id starts with it.
const A2ACallerPrefix = "a2a_"

// A2APath is where the gateway serves a card's agent on the network
// listener: A2APath + handle is the agent's A2A URL, and its Agent Card is
// at that URL + A2AAgentCardPath.
const (
	A2APath          = "/a2a/"
	A2AAgentCardPath = "/.well-known/agent-card.json"
)

// IsA2ACaller reports whether a mail address names an A2A caller of this
// hub, written the way the hub sees addresses.
func IsA2ACaller(address string) bool {
	parsed, ok := ParseMailAddress(address)
	return ok && parsed.Kind == MailPartyAgent && parsed.Machine == "" && strings.HasPrefix(parsed.ID, A2ACallerPrefix)
}

// A2AKey lets one caller reach one card's agent over A2A. Only a digest of
// its secret is kept; the secret is shown once, when the key is issued.
type A2AKey struct {
	ID     string `json:"id"`
	CardID string `json:"card_id"`
	// Name says who the key is for; the agent sees it as the sender's name.
	Name string `json:"name"`
	// Grant is GrantAsk or GrantDelegate: what the caller's messages may
	// make the agent do (design §6.5).
	Grant      string     `json:"grant"`
	SecretHash string     `json:"-"`
	Hint       string     `json:"hint"`
	CreatedBy  string     `json:"created_by,omitempty"`
	CreatedAt  time.Time  `json:"created_at"`
	LastUsedAt *time.Time `json:"last_used_at,omitempty"`
	RevokedAt  *time.Time `json:"revoked_at,omitempty"`
}

// Address is the mail address of the caller the key stands for.
func (k A2AKey) Address() string { return MailPartyAgent + ":" + k.ID }

// A2A task states, as the protocol names them.
const (
	A2AStateSubmitted = "submitted"
	A2AStateWorking   = "working"
	A2AStateCompleted = "completed"
	A2AStateCanceled  = "canceled"
	A2AStateFailed    = "failed"
	A2AStateRejected  = "rejected"
)

// A2ATaskFinal reports whether a task is in a state it does not leave.
func A2ATaskFinal(state string) bool {
	switch state {
	case A2AStateCompleted, A2AStateCanceled, A2AStateFailed, A2AStateRejected:
		return true
	}
	return false
}

// A2ATask is one request a caller sent and what came of it.
type A2ATask struct {
	ID        string `json:"id"`
	ContextID string `json:"context_id"`
	KeyID     string `json:"key_id"`
	CardID    string `json:"card_id"`
	State     string `json:"state"`
	// Reason says why a task failed or was rejected.
	Reason string `json:"reason,omitempty"`
	// MailID is the message that carried the request to the agent.
	MailID    string       `json:"mail_id,omitempty"`
	History   []A2AMessage `json:"history"`
	CreatedAt time.Time    `json:"created_at"`
	UpdatedAt time.Time    `json:"updated_at"`
}

// A2AMessage is one turn of a task: the caller's ("user") or the agent's.
type A2AMessage struct {
	Role      string    `json:"role"`
	MessageID string    `json:"message_id"`
	Text      string    `json:"text"`
	At        time.Time `json:"at"`
}

// A2A message roles.
const (
	A2ARoleUser  = "user"
	A2ARoleAgent = "agent"
)
