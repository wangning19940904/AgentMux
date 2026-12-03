package core

import (
	"encoding/json"
	"time"
)

// Contacts between hubs (docs/architecture/agent-network.md §5.2). A contact
// joins one of this hub's cards to a card on another hub. Each hub keeps its
// own record of it under its own id; the two records share the request id
// the asking hub chose.

// Which hub asked for a contact.
const (
	NetworkContactOut = "out" // this hub asked
	NetworkContactIn  = "in"  // the other hub asked
)

// Contact states.
const (
	NetworkContactPending  = "pending"
	NetworkContactAccepted = "accepted"
	NetworkContactDeclined = "declined"
	NetworkContactEnded    = "ended"
	// NetworkContactExpired is never stored: an outgoing request with no
	// answer after NetworkContactRequestExpiry is shown so, since the other
	// hub drops some requests without a word (its limits). A late
	// acceptance still makes it a contact.
	NetworkContactExpired = "expired"
)

// NetworkContactRequestExpiry is how long an outgoing contact request is
// shown as waiting.
const NetworkContactRequestExpiry = 14 * 24 * time.Hour

// NetworkContact is a contact between a card of this hub and a card of
// another. Once accepted it is also a mail contact between the card's
// subject and the remote address, which is what lets mail through.
type NetworkContact struct {
	ID        string `json:"id"`
	RequestID string `json:"request_id"`
	Direction string `json:"direction"`
	Status    string `json:"status"`
	// The local side: the card, its handle and the address behind it.
	LocalCardID  string `json:"local_card_id"`
	LocalHandle  string `json:"local_handle"`
	LocalAddress string `json:"local_address"`
	// OwnerAccountID owns the local card; empty for the administrators.
	OwnerAccountID string `json:"-"`
	// The remote side, addressed as agent:<handle>@<hub id>.
	RemoteHubID   string `json:"remote_hub_id"`
	RemoteHandle  string `json:"remote_handle"`
	RemoteCardID  string `json:"remote_card_id,omitempty"`
	RemoteAddress string `json:"remote_address"`
	// What the remote card says about itself, filled in when listed.
	RemoteName      string `json:"remote_name,omitempty"`
	RemoteOwnerName string `json:"remote_owner_name,omitempty"`
	RemoteHubName   string `json:"remote_hub_name,omitempty"`
	// Note is the asker's text. It is shown to the owner and never handed
	// to an agent.
	Note          string `json:"note,omitempty"`
	RequestedBy   string `json:"requested_by,omitempty"`
	MailContactID string `json:"mail_contact_id,omitempty"`
	// Problem is why the other hub refused this hub's request.
	Problem     string     `json:"problem,omitempty"`
	RequestedAt time.Time  `json:"requested_at"`
	DecidedAt   *time.Time `json:"decided_at,omitempty"`
	CreatedAt   time.Time  `json:"created_at"`
}

// NetworkOutboxItem is an envelope a hub still has to deliver to a peer. The
// envelope id stays the same on every attempt, so the peer does its work once.
type NetworkOutboxItem struct {
	ID        string          `json:"id"`
	HubID     string          `json:"hub_id"`
	Type      string          `json:"type"`
	Body      json.RawMessage `json:"body"`
	CreatedAt time.Time       `json:"created_at"`
	Attempts  int             `json:"attempts"`
	LastError string          `json:"last_error,omitempty"`
}

// NetworkIngressProcessing marks an envelope this hub is working on. A copy
// that arrives meanwhile is asked to come back later.
const NetworkIngressProcessing = "processing"
