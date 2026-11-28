package core

import "time"

// The Agent Network's controls (docs/architecture/agent-network.md §6): who
// may write to a party of another owner, how long agents of different owners
// may talk without a person, and what a message from another owner may
// cause.

// Block scopes. A block by an owner covers every party behind what it names.
const (
	// NetworkBlockHub names a hub by its id: every party on it.
	NetworkBlockHub = "hub"
	// NetworkBlockOwner names a remote owner as "<hub id>/<owner_ref>": every
	// card that owner publishes on that hub.
	NetworkBlockOwner = "owner"
	// NetworkBlockAddress names one mail address.
	NetworkBlockAddress = "address"
)

// NetworkBlockEveryone is the owner of a block an administrator set for every
// party on this hub.
const NetworkBlockEveryone = "*"

// NetworkBlock stops a hub, a remote owner or one address from writing to,
// or being written to by, the parties of the owner who set it.
type NetworkBlock struct {
	ID string `json:"id"`
	// Owner is the account the block protects; empty for the
	// administrators, NetworkBlockEveryone for every party on this hub.
	Owner     string    `json:"owner,omitempty"`
	Scope     string    `json:"scope"`
	Value     string    `json:"value"`
	Note      string    `json:"note,omitempty"`
	CreatedBy string    `json:"created_by,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

// NetworkThread is the state of one conversation between parties of
// different owners. A and B are in address order.
type NetworkThread struct {
	ID string `json:"id"`
	A  string `json:"a"`
	B  string `json:"b"`
	// Turns counts the messages agents of different owners traded in it;
	// ExtraTurns is what people granted on top of the limit.
	Turns      int        `json:"turns"`
	ExtraTurns int        `json:"extra_turns"`
	PausedAt   *time.Time `json:"paused_at,omitempty"`
	// PersonAt is when a person who owns one side last wrote to it.
	PersonAt  *time.Time `json:"person_at,omitempty"`
	LastAt    time.Time  `json:"last_at"`
	CreatedAt time.Time  `json:"created_at"`
}

// NetworkContactPolicy is what one owner allows the party on the other side
// of a contact: limits tighter than the levels above, and the grant its
// messages run with. Local is the owner's side.
type NetworkContactPolicy struct {
	Local     string        `json:"local"`
	Remote    string        `json:"remote"`
	Limits    NetworkLimits `json:"limits"`
	Grant     string        `json:"grant"`
	UpdatedBy string        `json:"updated_by,omitempty"`
	UpdatedAt time.Time     `json:"updated_at"`
}

// NetworkDaily is what one sender caused at one recipient on one day.
type NetworkDaily struct {
	Messages int   `json:"messages"`
	Turns    int   `json:"turns"`
	Tokens   int64 `json:"tokens"`
}

// MailOrigin marks a message whose sender has another owner than its
// recipient. The hub that admitted the message sets it; an agent's turn on
// it is restricted (design §6.5).
type MailOrigin struct {
	Name      string `json:"name,omitempty"`
	OwnerName string `json:"owner_name,omitempty"`
	// Verified is true for a party of this hub, and for a remote party whose
	// card was verified against its hub's key.
	Verified bool `json:"verified"`
	// Grant is GrantAsk or GrantDelegate.
	Grant string `json:"grant"`
	// Owners are the people who own the recipient, written the way the
	// recipient's machine sees addresses: the only people its turn may write
	// to besides the sender.
	Owners []string `json:"owners,omitempty"`
}
