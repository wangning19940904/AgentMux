package core

import (
	"encoding/json"
	"strings"
	"time"
)

// The Agent Network lets agents on different hubs find each other and
// exchange mail. A person publishes an agent as a card; two hubs that have
// exchanged cards carry mail between their agents; a directory lists cards.
// The design is docs/architecture/agent-network.md.

// HubIDPrefix starts every hub id, which sets a hub id apart from a device
// id in the machine part of a mail address.
const HubIDPrefix = "hx"

// IsHubID reports whether the machine part of a mail address names a hub on
// the network rather than a linked machine.
func IsHubID(machine string) bool {
	return len(machine) == len(HubIDPrefix)+16 && strings.HasPrefix(machine, HubIDPrefix)
}

// HubDescriptor is how a hub describes itself to other hubs. HubID is derived
// from SignKey, so a descriptor can be checked without asking anyone.
type HubDescriptor struct {
	HubID     string    `json:"hub_id"`
	Name      string    `json:"name,omitempty"`
	Endpoints []string  `json:"endpoints"`
	SignKey   string    `json:"sign_key"` // base64, Ed25519 public key
	BoxKey    string    `json:"box_key"`  // base64, X25519 public key
	IssuedAt  time.Time `json:"issued_at"`
}

// HubIdentityRecord is a hub's own identity as the store keeps it, every key
// in base64. The private keys never leave the hub; package network turns the
// record into keys it can sign and open with.
type HubIdentityRecord struct {
	HubID     string   `json:"hub_id"`
	Name      string   `json:"name,omitempty"`
	Endpoints []string `json:"endpoints"`
	// Listen is the network listener's address as the Console set it, empty
	// while the Console leaves it off. [network] listen in config.toml wins.
	Listen      string    `json:"listen,omitempty"`
	SignPublic  string    `json:"sign_public"`
	SignPrivate string    `json:"-"`
	BoxPublic   string    `json:"box_public"`
	BoxPrivate  string    `json:"-"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// Card kinds.
const (
	CardKindAgent    = "agent"
	CardKindPerson   = "person"
	CardKindExternal = "external" // an agent AgentMux does not run
)

// Card visibility, narrowest first.
const (
	CardVisibilityPrivate   = "private"
	CardVisibilityLink      = "link"
	CardVisibilityHub       = "hub"
	CardVisibilityDirectory = "directory"
)

// Inbound modes: who may write to the party behind a card.
const (
	InboundContactsOnly   = "contacts_only"
	InboundHubAndContacts = "hub_and_contacts"
	InboundOpen           = "open"
)

// What a card accepts, and what a contact is granted.
const (
	GrantAsk      = "ask"
	GrantDelegate = "delegate"
	GrantNotify   = "notify"
)

// Contact method kinds.
const (
	ContactAgentMux  = "agentmux"
	ContactA2A       = "a2a"
	ContactEmail     = "email"
	ContactFeishuBot = "feishu_bot"
	ContactWebhook   = "webhook"
	ContactOther     = "other"
)

// Who can use a contact method.
const (
	AudienceAgents = "agents"
	AudiencePeople = "people"
)

// CardSkill is one thing an agent can be asked to do, shaped like an A2A skill.
type CardSkill struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Description string   `json:"description,omitempty"`
	Tags        []string `json:"tags,omitempty"`
	Examples    []string `json:"examples,omitempty"`
}

// CardContact is one way to reach the party behind a card.
type CardContact struct {
	Kind       string     `json:"kind"`
	Value      string     `json:"value"`
	Audience   string     `json:"audience"`
	VerifiedAt *time.Time `json:"verified_at,omitempty"`
}

// CardCapabilities is derived from the agent's configuration, never typed by
// its owner.
type CardCapabilities struct {
	Runtime      string   `json:"runtime,omitempty"`
	Tools        []string `json:"tools,omitempty"`
	Machines     []string `json:"machines,omitempty"`
	ApprovalMode string   `json:"approval_mode,omitempty"`
}

// PublicCard is the part of a card other hubs see. It carries no account id,
// agent id or device id.
type PublicCard struct {
	Handle      string `json:"handle"`
	Kind        string `json:"kind"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Avatar      string `json:"avatar,omitempty"`
	OwnerName   string `json:"owner_name,omitempty"`
	// OwnerRef is the same on every card of one owner on one hub and says
	// nothing else about them, so a block can cover all of an owner's agents.
	OwnerRef     string           `json:"owner_ref,omitempty"`
	Skills       []CardSkill      `json:"skills,omitempty"`
	Capabilities CardCapabilities `json:"capabilities"`
	Accepts      []string         `json:"accepts,omitempty"`
	InboundMode  string           `json:"inbound_mode"`
	Contacts     []CardContact    `json:"contacts,omitempty"`
	Pricing      json.RawMessage  `json:"pricing,omitempty"`
	Version      int              `json:"version"`
	UpdatedAt    time.Time        `json:"updated_at"`
}

// Card is a card as its own hub keeps it.
type Card struct {
	ID string `json:"id"`
	PublicCard
	// Subject is the local mail address behind the card; empty for an
	// external card. It is never published.
	Subject string `json:"subject,omitempty"`
	// OwnerAccountID is empty for a card the administrators own.
	OwnerAccountID string `json:"owner_account_id,omitempty"`
	Visibility     string `json:"visibility"`
	// Directories are the ids of the directories the card is published to.
	Directories []string  `json:"directories,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
}

// Address is the mail address other hubs write to: the card's handle at
// its hub. A person card is a person address.
func (c PublicCard) Address(hubID string) string {
	kind := MailPartyAgent
	if c.Kind == CardKindPerson {
		kind = MailPartyPerson
	}
	return kind + ":" + c.Handle + "@" + hubID
}

// Where a remote card came from.
const (
	RemoteCardFromLink      = "link"
	RemoteCardFromRequest   = "request"   // it came with a contact request
	RemoteCardFromDirectory = "directory" // followed by ":" and the directory's id
)

// RemoteCard is another hub's card as this hub keeps it: the signed document
// exactly as received, so it can be checked again.
type RemoteCard struct {
	ID       string       `json:"id"`
	HubID    string       `json:"hub_id"`
	Handle   string       `json:"handle"`
	Document CardDocument `json:"document"`
	Source   string       `json:"source,omitempty"`
	// ImportedBy is the account that brought the card in; empty for an
	// administrator or a card that arrived with a request.
	ImportedBy string    `json:"imported_by,omitempty"`
	CreatedAt  time.Time `json:"created_at"`
	UpdatedAt  time.Time `json:"updated_at"`
}

// Address is the mail address of the party behind the card.
func (c RemoteCard) Address() string { return c.Document.Card.Address(c.HubID) }

// CardDocumentVersion is the version of the shared card document.
const CardDocumentVersion = 1

// CardLinkPrefix starts a card shared as a link: the prefix followed by the
// base64url (no padding) of the card document's JSON.
const CardLinkPrefix = "amxcard1:"

// CardDocument is a card as it is shared: signed by its hub over the
// canonical JSON of {"card":…,"hub":…,"v":…}.
type CardDocument struct {
	V         int           `json:"v"`
	Hub       HubDescriptor `json:"hub"`
	Card      PublicCard    `json:"card"`
	Signature string        `json:"signature"` // base64, Ed25519
}

// Envelope types.
const (
	EnvelopeContactRequest = "contact.request"
	EnvelopeContactAccept  = "contact.accept"
	EnvelopeContactDecline = "contact.decline"
	EnvelopeContactEnd     = "contact.end"
	EnvelopeMessage        = "message"
	EnvelopeCardUpdate     = "card.update"
)

const (
	// EnvelopeVersion is the version of the hub-to-hub envelope.
	EnvelopeVersion = 1
	// EnvelopeSignatureHeader carries "ed25519=<base64>" over the canonical
	// JSON of the envelope.
	EnvelopeSignatureHeader = "X-AgentMux-Signature"
	// EnvelopeClockSkew is how far an envelope's sent_at may be from the
	// receiver's clock.
	EnvelopeClockSkew = 5 * time.Minute
)

// Envelope is what one hub posts to another's /network/v1/inbox. Exactly one
// of Body and Sealed is set: Sealed is the body encrypted to the recipient
// hub's box key, and only a contact request may carry an open Body.
type Envelope struct {
	V       int             `json:"v"`
	ID      string          `json:"id"`
	Type    string          `json:"type"`
	FromHub string          `json:"from_hub"`
	ToHub   string          `json:"to_hub"`
	SentAt  time.Time       `json:"sent_at"`
	Body    json.RawMessage `json:"body,omitempty"`
	Sealed  string          `json:"sealed,omitempty"`
}

// EnvelopeReply is the answer to an envelope. A refusal is final.
type EnvelopeReply struct {
	Status string `json:"status"` // "accepted" or "refused"
	Reason string `json:"reason,omitempty"`
}

const (
	EnvelopeAccepted = "accepted"
	EnvelopeRefused  = "refused"
)

// Peer states.
const (
	PeerPendingOut = "pending_out" // this hub asked for a contact
	PeerPendingIn  = "pending_in"  // the other hub asked
	PeerAccepted   = "accepted"    // its keys are pinned
	PeerBlocked    = "blocked"
)

// Peer is another hub this one knows. Once accepted, its keys are pinned:
// the hub id must present the same keys from then on.
type Peer struct {
	HubID      string     `json:"hub_id"`
	Name       string     `json:"name,omitempty"`
	Endpoints  []string   `json:"endpoints"`
	SignKey    string     `json:"sign_key"`
	BoxKey     string     `json:"box_key"`
	Status     string     `json:"status"`
	Source     string     `json:"source,omitempty"` // "card", "directory" or "request"
	PinnedAt   *time.Time `json:"pinned_at,omitempty"`
	LastSeenAt *time.Time `json:"last_seen_at,omitempty"`
	LastError  string     `json:"last_error,omitempty"`
	CreatedAt  time.Time  `json:"created_at"`
	// NewSignKey and NewBoxKey are keys the hub presented that differ from
	// the pinned ones. Until its owner re-pins, the peer is refused.
	NewSignKey   string     `json:"new_sign_key,omitempty"`
	NewBoxKey    string     `json:"new_box_key,omitempty"`
	KeyChangedAt *time.Time `json:"key_changed_at,omitempty"`
}

// Mail message kinds. An empty kind is a plain message.
const (
	MailKindMessage = "message"
	MailKindAsk     = "ask"
	MailKindAnswer  = "answer"
	MailKindNotify  = "notify"
)

// Who pays for the model use a contact causes.
const (
	PayerEach   = "each"
	PayerCaller = "caller" // reserved: the caller spends quota the hub holds
)

// NetworkLimits bound what parties of other owners may cause. A zero field
// means "use the level above"; DefaultNetworkLimits is the top level. A level
// can only tighten the one above it.
type NetworkLimits struct {
	// ThreadTurns is how many messages agents of different owners trade in
	// one thread before it pauses for a person.
	ThreadTurns int `json:"thread_turns,omitempty"`
	// PairPerHour is how many messages one pair of agents trades in an hour.
	PairPerHour int `json:"pair_per_hour,omitempty"`
	// QuietBurst is how many messages a pair trades in QuietBurstWindow with
	// no person's message between.
	QuietBurst int `json:"quiet_burst,omitempty"`
	// ContactTurnsPerDay is how many turns one contact may cause in a day.
	ContactTurnsPerDay int `json:"contact_turns_per_day,omitempty"`
	// ContactTokensPerDay is how many tokens one contact may cause in a day;
	// zero is no limit.
	ContactTokensPerDay int64 `json:"contact_tokens_per_day,omitempty"`
	// RequestsPerHubPerDay is how many pending contact requests one hub may
	// have open in a day.
	RequestsPerHubPerDay int `json:"requests_per_hub_per_day,omitempty"`
	// RequestsPerCardPerDay is how many pending requests one card receives
	// in a day.
	RequestsPerCardPerDay int `json:"requests_per_card_per_day,omitempty"`
	// StrangerMessagesPerDay is how many messages a non-contact may send to
	// an open card in a day.
	StrangerMessagesPerDay int `json:"stranger_messages_per_day,omitempty"`
}

// QuietBurstWindow is the span NetworkLimits.QuietBurst counts over.
const QuietBurstWindow = 10 * time.Minute

// DefaultNetworkLimits are the limits a hub starts with.
func DefaultNetworkLimits() NetworkLimits {
	return NetworkLimits{
		ThreadTurns:            12,
		PairPerHour:            40,
		QuietBurst:             20,
		ContactTurnsPerDay:     100,
		ContactTokensPerDay:    0,
		RequestsPerHubPerDay:   5,
		RequestsPerCardPerDay:  20,
		StrangerMessagesPerDay: 3,
	}
}

// Tighten returns l with every field of other that is set and stricter.
func (l NetworkLimits) Tighten(other NetworkLimits) NetworkLimits {
	l.ThreadTurns = tighter(l.ThreadTurns, other.ThreadTurns)
	l.PairPerHour = tighter(l.PairPerHour, other.PairPerHour)
	l.QuietBurst = tighter(l.QuietBurst, other.QuietBurst)
	l.ContactTurnsPerDay = tighter(l.ContactTurnsPerDay, other.ContactTurnsPerDay)
	l.RequestsPerHubPerDay = tighter(l.RequestsPerHubPerDay, other.RequestsPerHubPerDay)
	l.RequestsPerCardPerDay = tighter(l.RequestsPerCardPerDay, other.RequestsPerCardPerDay)
	l.StrangerMessagesPerDay = tighter(l.StrangerMessagesPerDay, other.StrangerMessagesPerDay)
	if other.ContactTokensPerDay > 0 && (l.ContactTokensPerDay == 0 || other.ContactTokensPerDay < l.ContactTokensPerDay) {
		l.ContactTokensPerDay = other.ContactTokensPerDay
	}
	return l
}

func tighter(current, candidate int) int {
	if candidate > 0 && (current == 0 || candidate < current) {
		return candidate
	}
	return current
}
