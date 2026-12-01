package core

import "time"

// Rooms of the Agent Network: one conversation with several members, people
// and agents, where a person's post wakes the right agents and every agent
// turn traces to a person's request. The design is
// docs/architecture/agent-rooms.md.

// Reply modes: whom a person's post that mentions no agent wakes.
const (
	RoomReplyDefault  = "default"  // the room's default agent
	RoomReplyAll      = "all"      // every active agent member
	RoomReplyMentions = "mentions" // nobody
)

// Member kinds and states.
const (
	RoomMemberPerson = "person"
	RoomMemberAgent  = "agent"

	RoomMemberActive = "active"
	RoomMemberMuted  = "muted"
	RoomMemberLeft   = "left"
	// RoomMemberInvited is an agent of another hub whose owner has not
	// answered the invitation yet.
	RoomMemberInvited = "invited"
)

// Post kinds.
const (
	RoomPostPerson   = "post"     // a person wrote it
	RoomPostReply    = "reply"    // an agent wrote it on its turn
	RoomPostNotice   = "notice"   // the host wrote it
	RoomPostDecision = "decision" // a person recorded a decision
)

// Why an agent was woken.
const (
	RoomWakeMention  = "mention"
	RoomWakeEveryone = "everyone"
	RoomWakeDefault  = "default"
	RoomWakeAll      = "all"
	RoomWakeHandoff  = "handoff" // another agent mentioned it
)

// Turn states.
const (
	RoomTurnPending   = "pending"
	RoomTurnDelivered = "delivered"
	RoomTurnReplied   = "replied"
	RoomTurnCanceled  = "canceled" // stopped before it was delivered
	RoomTurnDropped   = "dropped"  // its reply came after a Stop
	RoomTurnRefused   = "refused"  // a limit refused it, or it could not be delivered
)

// Why a request ended.
const (
	RoomRequestStopped = "stopped"
	RoomRequestTurns   = "turns"
	RoomRequestExpired = "expired"
)

// Room defaults and bounds.
const (
	RoomDefaultRequestTurns = 8
	RoomMaxRequestTurns     = 50
	RoomDefaultHourlyTurns  = 30
	RoomMaxHourlyTurns      = 500
	// RoomRequestLifetime is how long a request may cause turns.
	RoomRequestLifetime = 24 * time.Hour
	// RoomTurnPosts and RoomTurnChars cap what one turn is sent.
	RoomTurnPosts = 40
	RoomTurnChars = 24000
	// RoomMaxRoleRunes bounds a member's role.
	RoomMaxRoleRunes = 2000
)

// Room is one room as its hub keeps it.
type Room struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	ReplyMode   string `json:"reply_mode"`
	// DefaultMember is the member id of the default agent, or "".
	DefaultMember string `json:"default_member,omitempty"`
	RequestTurns  int    `json:"request_turns"`
	HourlyTurns   int    `json:"hourly_turns"`
	// ShareHistory lets a member read what was said before it joined.
	ShareHistory bool `json:"share_history"`
	// CreatedBy is the person address of the room's manager.
	CreatedBy string `json:"created_by"`
	// OwnerKey is the creator's owner; empty for an administrator.
	OwnerKey    string     `json:"-"`
	LastSeq     int64      `json:"last_seq"`
	PausedAt    *time.Time `json:"paused_at,omitempty"`
	PauseReason string     `json:"pause_reason,omitempty"`
	// BudgetFrom is when the last extend started a fresh hour of budget.
	BudgetFrom *time.Time `json:"budget_from,omitempty"`
	CreatedAt  time.Time  `json:"created_at"`
	UpdatedAt  time.Time  `json:"updated_at"`
}

// RoomMember is one member of a room.
type RoomMember struct {
	ID     string `json:"id"`
	RoomID string `json:"room_id"`
	Kind   string `json:"kind"`
	// Address is the member's local mail address.
	Address string `json:"address"`
	CardID  string `json:"card_id,omitempty"`
	// Handle is what members mention it by; unique in the room.
	Handle      string `json:"handle"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	OwnerKey    string `json:"-"`
	OwnerName   string `json:"owner_name,omitempty"`
	// Role is what a person wrote about this member's part in the room.
	Role string `json:"role,omitempty"`
	// Grant is GrantAsk or GrantDelegate, for an agent's restricted turns.
	Grant     string     `json:"grant,omitempty"`
	State     string     `json:"state"`
	JoinedSeq int64      `json:"joined_seq"`
	SeenSeq   int64      `json:"seen_seq"`
	AddedBy   string     `json:"added_by,omitempty"`
	JoinedAt  time.Time  `json:"joined_at"`
	LeftAt    *time.Time `json:"left_at,omitempty"`
}

// RoomWake is one agent a post woke, and why.
type RoomWake struct {
	Member string `json:"member"`
	Reason string `json:"reason"`
}

// RoomIgnoredMention is a mention that woke nobody.
type RoomIgnoredMention struct {
	Name   string `json:"name"`
	Reason string `json:"reason"`
}

// RoomPost is one post, in the order the hub gave it.
type RoomPost struct {
	RoomID        string               `json:"room_id"`
	Seq           int64                `json:"seq"`
	ID            string               `json:"id"`
	Kind          string               `json:"kind"`
	Author        string               `json:"author,omitempty"`
	AuthorAddress string               `json:"author_address,omitempty"`
	AuthorName    string               `json:"author_name,omitempty"`
	Text          string               `json:"text"`
	RequestID     string               `json:"request_id,omitempty"`
	TurnID        string               `json:"turn_id,omitempty"`
	Mentions      []string             `json:"mentions,omitempty"`
	Woke          []RoomWake           `json:"woke,omitempty"`
	Ignored       []RoomIgnoredMention `json:"ignored,omitempty"`
	CreatedAt     time.Time            `json:"created_at"`
}

// RoomRequest is a person's post that woke agents: every agent turn it
// causes, directly or by hand-off, belongs to it.
type RoomRequest struct {
	ID          string     `json:"id"`
	RoomID      string     `json:"room_id"`
	Seq         int64      `json:"seq"`
	ByAddress   string     `json:"by_address"`
	ByName      string     `json:"by_name,omitempty"`
	Turns       int        `json:"turns"`
	StoppedAt   *time.Time `json:"stopped_at,omitempty"`
	StoppedBy   string     `json:"stopped_by,omitempty"`
	EndedReason string     `json:"ended_reason,omitempty"`
	CreatedAt   time.Time  `json:"created_at"`
}

// RoomTurn is one agent turn: a wake, and its delivery.
type RoomTurn struct {
	ID           string     `json:"id"`
	RoomID       string     `json:"room_id"`
	RequestID    string     `json:"request_id"`
	MemberID     string     `json:"member_id"`
	Reason       string     `json:"reason"`
	CauseSeq     int64      `json:"cause_seq"`
	CauseAddress string     `json:"cause_address"`
	State        string     `json:"state"`
	ThroughSeq   int64      `json:"through_seq,omitempty"`
	Attempts     int        `json:"attempts,omitempty"`
	Error        string     `json:"error,omitempty"`
	CreatedAt    time.Time  `json:"created_at"`
	DeliveredAt  *time.Time `json:"delivered_at,omitempty"`
	FinishedAt   *time.Time `json:"finished_at,omitempty"`
}

// RoomDecision is one entry of a room's decision log.
type RoomDecision struct {
	ID        string `json:"id"`
	RoomID    string `json:"room_id"`
	Seq       int64  `json:"seq,omitempty"`
	Text      string `json:"text"`
	ByAddress string `json:"by_address"`
	ByName    string `json:"by_name,omitempty"`
	// Proposed marks a decision an agent wrote; a person has not recorded it.
	Proposed   bool       `json:"proposed"`
	CreatedAt  time.Time  `json:"created_at"`
	DigestedAt *time.Time `json:"digested_at,omitempty"`
}

// MailRoomTurn marks a mail message that carries a room turn to an agent,
// or an agent's reply to one. The reply names the turn, so the room's hub
// places it.
type MailRoomTurn struct {
	RoomID   string `json:"room_id"`
	TurnID   string `json:"turn_id"`
	RoomName string `json:"room_name,omitempty"`
}

// MailKindRoom is the kind of a mail message that carries a room turn.
const MailKindRoom = "room"

// Room envelopes between the hub that orders a room (the host) and the hub
// of an agent member (the member hub); agent-rooms.md §9.2.
const (
	EnvelopeRoomInvite  = "room.invite"
	EnvelopeRoomJoin    = "room.join"
	EnvelopeRoomDecline = "room.decline"
	EnvelopeRoomLeave   = "room.leave"
	EnvelopeRoomTurn    = "room.turn"
	EnvelopeRoomReply   = "room.reply"
	EnvelopeRoomStop    = "room.stop"
)

// IsRoomEnvelope reports whether an envelope type belongs to rooms.
func IsRoomEnvelope(kind string) bool {
	switch kind {
	case EnvelopeRoomInvite, EnvelopeRoomJoin, EnvelopeRoomDecline, EnvelopeRoomLeave, EnvelopeRoomTurn, EnvelopeRoomReply, EnvelopeRoomStop:
		return true
	}
	return false
}

// RoomInviteBody asks the owner of a card on the member hub to let its
// agent join a room.
type RoomInviteBody struct {
	RoomID      string `json:"room_id"`
	RoomName    string `json:"room_name"`
	Description string `json:"description,omitempty"`
	// Handle is the invited card's handle on the member hub.
	Handle string `json:"handle"`
	Role   string `json:"role,omitempty"`
	// InviterName and InviterCard are the person who invited and the card
	// of the host hub whose contact the invitation goes through
	// (agent:<handle>@<host hub>).
	InviterName string `json:"inviter_name,omitempty"`
	InviterCard string `json:"inviter_card"`
}

// RoomMemberBody names a member hub's card in a room: room.join,
// room.decline and room.leave.
type RoomMemberBody struct {
	RoomID string `json:"room_id"`
	Handle string `json:"handle"`
}

// RoomTurnBody carries one turn to an agent on a member hub.
type RoomTurnBody struct {
	RoomID    string `json:"room_id"`
	RoomName  string `json:"room_name"`
	TurnID    string `json:"turn_id"`
	RequestID string `json:"request_id"`
	Handle    string `json:"handle"`
	CauseName string `json:"cause_name,omitempty"`
	Text      string `json:"text"`
}

// RoomReplyBody carries an agent's reply back to the host.
type RoomReplyBody struct {
	TurnID string `json:"turn_id"`
	Text   string `json:"text"`
}

// RoomStopBody tells a member hub that a request was stopped.
type RoomStopBody struct {
	RoomID    string   `json:"room_id"`
	RequestID string   `json:"request_id"`
	TurnIDs   []string `json:"turn_ids,omitempty"`
}

// States of a membership as the member hub keeps it.
const (
	RoomRemoteInvited  = "invited"
	RoomRemoteJoined   = "joined"
	RoomRemoteDeclined = "declined"
	RoomRemoteLeft     = "left"
)

// RoomRemote is, on a member hub, one of its agents' places in a room that
// another hub orders: an invitation, then a membership.
type RoomRemote struct {
	ID          string `json:"id"`
	HostHub     string `json:"host_hub"`
	HostName    string `json:"host_name,omitempty"`
	RoomID      string `json:"room_id"`
	RoomName    string `json:"room_name"`
	Description string `json:"description,omitempty"`
	CardID      string `json:"card_id"`
	Handle      string `json:"handle"`
	// AgentAddress is the local address behind the card.
	AgentAddress string    `json:"agent_address"`
	AgentName    string    `json:"agent_name,omitempty"`
	InviterName  string    `json:"inviter_name,omitempty"`
	InviterCard  string    `json:"inviter_card"`
	Role         string    `json:"role,omitempty"`
	Grant        string    `json:"grant"`
	State        string    `json:"state"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
}

// RoomRemoteTurn is, on a member hub, a turn its agent got from a room on
// another hub, and what it answered.
type RoomRemoteTurn struct {
	TurnID      string     `json:"turn_id"`
	RemoteID    string     `json:"remote_id"`
	RequestID   string     `json:"request_id"`
	CauseName   string     `json:"cause_name,omitempty"`
	Text        string     `json:"text"`
	ReceivedAt  time.Time  `json:"received_at"`
	DeliveredAt *time.Time `json:"delivered_at,omitempty"`
	Reply       string     `json:"reply,omitempty"`
	RepliedAt   *time.Time `json:"replied_at,omitempty"`
	StoppedAt   *time.Time `json:"stopped_at,omitempty"`
}
