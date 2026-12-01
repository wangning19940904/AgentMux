package mailbox

// Rooms of the Agent Network (docs/architecture/agent-rooms.md): one
// conversation with several members, where a person's post wakes the right
// agents, each agent is sent only what it has not seen, and every agent
// turn traces to a person's live request. This hub orders its rooms: it
// gives every post its sequence number and holds the requests, the turns
// and the budget. The rest of this file is membership and settings;
// room_wake.go is posting and the limits, room_turn.go delivery.

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/wangning19940904/AgentMux/core"
	"github.com/wangning19940904/AgentMux/network"
)

// RoomStore is the part of the store rooms are kept in.
type RoomStore interface {
	CreateRoom(ctx context.Context, room core.Room, creator core.RoomMember) error
	GetRoom(ctx context.Context, id string) (*core.Room, error)
	ListRooms(ctx context.Context) ([]core.Room, error)
	UpdateRoom(ctx context.Context, room core.Room) error
	PauseRoom(ctx context.Context, id, reason string, at time.Time) (bool, error)
	ExtendRoom(ctx context.Context, id string, at time.Time) error

	AddRoomMember(ctx context.Context, member core.RoomMember) error
	UpdateRoomMember(ctx context.Context, member core.RoomMember) error
	ListRoomMembers(ctx context.Context, roomID string) ([]core.RoomMember, error)
	SetRoomMemberSeen(ctx context.Context, memberID string, seq int64) error

	AppendRoomPost(ctx context.Context, post core.RoomPost, request *core.RoomRequest, turns []core.RoomTurn) (core.RoomPost, []core.RoomTurn, error)
	ListRoomPosts(ctx context.Context, roomID string, after, through int64, limit int) ([]core.RoomPost, error)
	LatestRoomPosts(ctx context.Context, roomID string, after int64, limit int) ([]core.RoomPost, error)
	RoomTurnPosted(ctx context.Context, turnID, text string) (bool, error)

	GetRoomRequest(ctx context.Context, id string) (*core.RoomRequest, error)
	ListRoomRequests(ctx context.Context, roomID string, since time.Time) ([]core.RoomRequest, error)
	EndRoomRequest(ctx context.Context, id, reason, by string, at time.Time) (bool, error)

	GetRoomTurn(ctx context.Context, id string) (*core.RoomTurn, error)
	ListPendingRoomTurns(ctx context.Context, limit int) ([]core.RoomTurn, error)
	ListRoomTurns(ctx context.Context, roomID string, limit int) ([]core.RoomTurn, error)
	UpdateRoomTurn(ctx context.Context, turn core.RoomTurn, from ...string) (bool, error)
	CancelRoomTurns(ctx context.Context, roomID, requestID, memberID string, at time.Time) (int, error)
	CountRoomTurnsDelivered(ctx context.Context, roomID string, since time.Time) (int, error)

	AddRoomDecision(ctx context.Context, decision core.RoomDecision) error
	ListRoomDecisions(ctx context.Context, roomID string, undigested bool) ([]core.RoomDecision, error)
	MarkRoomDecisionsDigested(ctx context.Context, ids []string, at time.Time) error
}

const (
	roomDispatchInterval = 5 * time.Second
	roomDigestInterval   = time.Hour
	// roomGiveUp is how long a turn its machine cannot take is retried.
	roomGiveUp      = time.Hour
	roomPendingScan = 200
	roomPostsPage   = 200
	roomTurnsPage   = 100
	roomMaxName     = 120
	roomMaxAbout    = 4000
)

// RoomOptions holds the rooms' collaborators.
type RoomOptions struct {
	Store RoomStore
	// Cards returns the card service, or nil while there is none.
	Cards func() network.CardBook
	// Contacts lists the hub's network contacts, through which agents of
	// other hubs are invited (room_remote.go); nil means none.
	Contacts func(ctx context.Context) ([]core.NetworkContact, error)
}

// Rooms is this hub's rooms. One lock orders every change, so a post's
// sequence number, the turns it wakes and the request's count agree.
type Rooms struct {
	mail  *Service
	store RoomStore
	cards func() network.CardBook
	log   *slog.Logger
	wake  chan struct{}

	contacts func(ctx context.Context) ([]core.NetworkContact, error)

	mu         sync.Mutex
	lastDigest time.Time

	peerMu sync.Mutex
	peers  RoomPeers
}

// NewRooms makes the rooms of a hub's mailbox and connects them to it, so
// agents' replies find their room.
func NewRooms(mail *Service, options RoomOptions) *Rooms {
	cards := options.Cards
	if cards == nil {
		cards = func() network.CardBook { return nil }
	}
	r := &Rooms{mail: mail, store: options.Store, cards: cards, contacts: options.Contacts, log: mail.log, wake: make(chan struct{}, 1)}
	mail.mu.Lock()
	mail.rooms = r
	mail.mu.Unlock()
	return r
}

func (s *Service) roomService() *Rooms {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.rooms
}

func (r *Rooms) now() time.Time { return r.mail.now().UTC() }

// Wake delivers pending turns soon.
func (r *Rooms) Wake() {
	select {
	case r.wake <- struct{}{}:
	default:
	}
}

// Run delivers pending turns and sends the decision digests until ctx ends.
func (r *Rooms) Run(ctx context.Context) {
	ticker := time.NewTicker(roomDispatchInterval)
	defer ticker.Stop()
	for {
		r.DeliverPending(ctx)
		if r.now().Sub(r.lastDigest) >= roomDigestInterval {
			if r.lastDigest.IsZero() {
				r.lastDigest = r.now()
			} else {
				r.Digest(ctx)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		case <-r.wake:
		}
	}
}

// RoomView is a room as one person sees it.
type RoomView struct {
	core.Room
	Members      []core.RoomMember  `json:"members"`
	LiveRequests []core.RoomRequest `json:"live_requests"`
	// Me is the viewer's own member id, when they are a member.
	Me  string          `json:"me,omitempty"`
	Can RoomPermissions `json:"can"`
	// Owned are the members the viewer answers for: themself and their
	// agents. Only they set an agent's grant.
	Owned []string `json:"owned"`
	// Candidates are agents the viewer owns that are not members, and, for
	// the room's manager, people of this hub who are not members.
	Candidates []core.MailParty `json:"candidates,omitempty"`
}

// RoomPermissions is what the viewer may do in a room.
type RoomPermissions struct {
	Manage bool `json:"manage"`
	Post   bool `json:"post"`
}

// roomState is a room with its members, read under the lock.
type roomState struct {
	room    core.Room
	members []core.RoomMember
}

func (st roomState) member(id string) (core.RoomMember, bool) {
	for _, m := range st.members {
		if m.ID == id {
			return m, true
		}
	}
	return core.RoomMember{}, false
}

func (st roomState) byAddress(address string) (core.RoomMember, bool) {
	for _, m := range st.members {
		if m.Address == address {
			return m, true
		}
	}
	return core.RoomMember{}, false
}

// person is the viewer's active person membership.
func (st roomState) person(viewer Viewer) (core.RoomMember, bool) {
	m, ok := st.byAddress(viewer.Address)
	return m, ok && m.Kind == core.RoomMemberPerson && m.State != core.RoomMemberLeft
}

func (st roomState) manager(viewer Viewer) bool {
	return viewer.Admin || st.room.CreatedBy == viewer.Address
}

// visibleFrom is the sequence number after which a viewer reads the room,
// or -1 when they may not read it at all: from their own joining, or from
// their agent's, unless the room shares its history.
func (st roomState) visibleFrom(viewer Viewer) int64 {
	if viewer.Admin {
		return 0
	}
	from := int64(-1)
	for _, m := range st.members {
		mine := m.Address == viewer.Address && m.Kind == core.RoomMemberPerson && m.State != core.RoomMemberLeft
		owned := m.Kind == core.RoomMemberAgent && m.State != core.RoomMemberLeft && m.OwnerKey != "" && m.OwnerKey == viewer.Owner
		if mine || owned {
			if from < 0 || m.JoinedSeq < from {
				from = m.JoinedSeq
			}
		}
	}
	if from >= 0 && st.room.ShareHistory {
		return 0
	}
	return from
}

func (r *Rooms) load(ctx context.Context, id string) (roomState, error) {
	room, err := r.store.GetRoom(ctx, id)
	if err != nil {
		return roomState{}, err
	}
	if room == nil {
		return roomState{}, Refuse("there is no room %q", id)
	}
	members, err := r.store.ListRoomMembers(ctx, id)
	if err != nil {
		return roomState{}, err
	}
	return roomState{room: *room, members: members}, nil
}

// readable loads a room the viewer may read.
func (r *Rooms) readable(ctx context.Context, viewer Viewer, id string) (roomState, int64, error) {
	st, err := r.load(ctx, id)
	if err != nil {
		return st, 0, err
	}
	from := st.visibleFrom(viewer)
	if from < 0 {
		return st, 0, ErrForbidden
	}
	return st, from, nil
}

// List returns the rooms a person can read.
func (r *Rooms) List(ctx context.Context, viewer Viewer) ([]RoomView, error) {
	rooms, err := r.store.ListRooms(ctx)
	if err != nil {
		return nil, err
	}
	out := []RoomView{}
	for _, room := range rooms {
		members, err := r.store.ListRoomMembers(ctx, room.ID)
		if err != nil {
			return nil, err
		}
		st := roomState{room: room, members: members}
		if st.visibleFrom(viewer) < 0 {
			continue
		}
		view, err := r.view(ctx, viewer, st, false)
		if err != nil {
			return nil, err
		}
		out = append(out, view)
	}
	return out, nil
}

// Get returns one room as the viewer sees it, with what they could add.
func (r *Rooms) Get(ctx context.Context, viewer Viewer, id string) (RoomView, error) {
	st, _, err := r.readable(ctx, viewer, id)
	if err != nil {
		return RoomView{}, err
	}
	return r.view(ctx, viewer, st, true)
}

func (r *Rooms) view(ctx context.Context, viewer Viewer, st roomState, candidates bool) (RoomView, error) {
	view := RoomView{Room: st.room, Members: st.members, Can: RoomPermissions{Manage: st.manager(viewer)}, Owned: []string{}}
	for _, m := range st.members {
		if m.State != core.RoomMemberLeft && r.owns(ctx, viewer, m) {
			view.Owned = append(view.Owned, m.ID)
		}
	}
	if me, ok := st.person(viewer); ok {
		view.Me, view.Can.Post = me.ID, me.State == core.RoomMemberActive
	}
	live, err := r.liveRequests(ctx, st.room.ID)
	if err != nil {
		return view, err
	}
	view.LiveRequests = live
	if !candidates {
		return view, nil
	}
	parties, err := r.mail.parties(ctx)
	if err != nil {
		return view, err
	}
	for _, party := range parties {
		if m, ok := st.byAddress(party.Address); ok && m.State != core.RoomMemberLeft {
			continue
		}
		if remoteHub(party.Address) != "" {
			continue
		}
		switch party.Kind {
		case core.MailPartyAgent:
			if viewer.controls(party) && (view.Can.Post || viewer.Admin) {
				view.Candidates = append(view.Candidates, party)
			}
		case core.MailPartyPerson:
			if view.Can.Manage {
				view.Candidates = append(view.Candidates, party)
			}
		}
	}
	if view.Can.Post || viewer.Admin {
		view.Candidates = append(view.Candidates, r.remoteCandidates(ctx, viewer, st)...)
	}
	sortParties(view.Candidates)
	return view, nil
}

// liveRequests are a room's requests that may still cause turns.
func (r *Rooms) liveRequests(ctx context.Context, roomID string) ([]core.RoomRequest, error) {
	requests, err := r.store.ListRoomRequests(ctx, roomID, r.now().Add(-core.RoomRequestLifetime))
	if err != nil {
		return nil, err
	}
	out := []core.RoomRequest{}
	for _, request := range requests {
		if request.EndedReason == "" {
			out = append(out, request)
		}
	}
	return out, nil
}

// RoomSettings is what a room's manager sets. A nil field is unchanged.
type RoomSettings struct {
	Name          *string `json:"name,omitempty"`
	Description   *string `json:"description,omitempty"`
	ReplyMode     *string `json:"reply_mode,omitempty"`
	DefaultMember *string `json:"default_member,omitempty"`
	RequestTurns  *int    `json:"request_turns,omitempty"`
	HourlyTurns   *int    `json:"hourly_turns,omitempty"`
	ShareHistory  *bool   `json:"share_history,omitempty"`
}

func (settings RoomSettings) apply(st roomState) (core.Room, error) {
	room := st.room
	if settings.Name != nil {
		name := strings.TrimSpace(*settings.Name)
		if name == "" || utf8.RuneCountInString(name) > roomMaxName {
			return room, Refuse("a room needs a name of at most %d characters", roomMaxName)
		}
		room.Name = name
	}
	if settings.Description != nil {
		about := strings.TrimSpace(*settings.Description)
		if utf8.RuneCountInString(about) > roomMaxAbout {
			return room, Refuse("a room's description is at most %d characters", roomMaxAbout)
		}
		room.Description = about
	}
	if settings.ReplyMode != nil {
		switch *settings.ReplyMode {
		case core.RoomReplyDefault, core.RoomReplyAll, core.RoomReplyMentions:
			room.ReplyMode = *settings.ReplyMode
		default:
			return room, Refuse("the reply mode is default, all or mentions")
		}
	}
	if settings.DefaultMember != nil {
		id := *settings.DefaultMember
		if id != "" {
			m, ok := st.member(id)
			if !ok || m.Kind != core.RoomMemberAgent || m.State == core.RoomMemberLeft {
				return room, Refuse("the default agent must be an agent member of the room")
			}
		}
		room.DefaultMember = id
	}
	if settings.RequestTurns != nil {
		if *settings.RequestTurns < 1 || *settings.RequestTurns > core.RoomMaxRequestTurns {
			return room, Refuse("turns per request are 1 to %d", core.RoomMaxRequestTurns)
		}
		room.RequestTurns = *settings.RequestTurns
	}
	if settings.HourlyTurns != nil {
		if *settings.HourlyTurns < 1 || *settings.HourlyTurns > core.RoomMaxHourlyTurns {
			return room, Refuse("turns per hour are 1 to %d", core.RoomMaxHourlyTurns)
		}
		room.HourlyTurns = *settings.HourlyTurns
	}
	if settings.ShareHistory != nil {
		room.ShareHistory = *settings.ShareHistory
	}
	return room, nil
}

// Create makes a room with the viewer as its manager and first member.
func (r *Rooms) Create(ctx context.Context, viewer Viewer, settings RoomSettings) (RoomView, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.now()
	base := roomState{room: core.Room{
		ID: "room_" + uuid.NewString(), ReplyMode: core.RoomReplyDefault,
		RequestTurns: core.RoomDefaultRequestTurns, HourlyTurns: core.RoomDefaultHourlyTurns,
		CreatedBy: viewer.Address, OwnerKey: viewer.Owner, CreatedAt: now, UpdatedAt: now,
	}}
	if settings.Name == nil {
		return RoomView{}, Refuse("a room needs a name")
	}
	settings.DefaultMember = nil
	room, err := settings.apply(base)
	if err != nil {
		return RoomView{}, err
	}
	party := r.viewerParty(ctx, viewer)
	creator := core.RoomMember{
		ID: "rmm_" + uuid.NewString(), RoomID: room.ID, Kind: core.RoomMemberPerson, Address: viewer.Address,
		Handle: roomHandle(nil, personHandle(party)), Name: party.Name, OwnerKey: viewer.Owner, OwnerName: party.OwnerName,
		State: core.RoomMemberActive, AddedBy: viewer.Address, JoinedAt: now,
	}
	if err := r.store.CreateRoom(ctx, room, creator); err != nil {
		return RoomView{}, err
	}
	st, err := r.load(ctx, room.ID)
	if err != nil {
		return RoomView{}, err
	}
	return r.view(ctx, viewer, st, true)
}

// Update changes a room's settings; its manager only.
func (r *Rooms) Update(ctx context.Context, viewer Viewer, id string, settings RoomSettings) (RoomView, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	st, err := r.load(ctx, id)
	if err != nil {
		return RoomView{}, err
	}
	if !st.manager(viewer) {
		return RoomView{}, ErrForbidden
	}
	room, err := settings.apply(st)
	if err != nil {
		return RoomView{}, err
	}
	room.UpdatedAt = r.now()
	if err := r.store.UpdateRoom(ctx, room); err != nil {
		return RoomView{}, err
	}
	st.room = room
	return r.view(ctx, viewer, st, true)
}

func (r *Rooms) viewerParty(ctx context.Context, viewer Viewer) core.MailParty {
	if party, known, err := r.mail.party(ctx, viewer.Address); err == nil && known {
		return party
	}
	return viewer.party()
}

func personHandle(party core.MailParty) string {
	if address, ok := core.ParseMailAddress(party.Address); ok && address.ID != "" {
		return address.ID
	}
	return party.Name
}

// handleFor is the handle of a party joining a room: the one it had when it
// was here before, or a new one unique among the others.
func (st roomState) handleFor(address, want string) string {
	if before, ok := st.byAddress(address); ok && before.Handle != "" {
		return before.Handle
	}
	return roomHandle(st.members, want)
}

// roomHandle makes a handle unique among a room's members.
func roomHandle(members []core.RoomMember, want string) string {
	base := mentionSlug(want)
	if base == "" {
		base = "member"
	}
	taken := map[string]bool{"everyone": true, "all": true}
	for _, m := range members {
		taken[strings.ToLower(m.Handle)] = true
	}
	handle := base
	for n := 2; taken[handle]; n++ {
		handle = fmt.Sprintf("%s-%d", base, n)
	}
	return handle
}

// MemberRequest names a party to add: by address, or by its card.
type MemberRequest struct {
	Address string `json:"address,omitempty"`
	CardID  string `json:"card_id,omitempty"`
	Role    string `json:"role,omitempty"`
}

// AddMember adds a person or opts an agent in. A person is added by the
// room's manager; an agent only by its owner, who must be a person in the
// room: that is the owner's consent.
func (r *Rooms) AddMember(ctx context.Context, viewer Viewer, id string, add MemberRequest) (core.RoomMember, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	st, err := r.load(ctx, id)
	if err != nil {
		return core.RoomMember{}, err
	}
	address := strings.TrimSpace(add.Address)
	var card *core.Card
	if cards := r.cards(); cards != nil {
		if add.CardID != "" {
			if card, err = cards.LocalCard(ctx, add.CardID); err != nil {
				return core.RoomMember{}, err
			}
			if card == nil || card.Subject == "" {
				return core.RoomMember{}, Refuse("there is no card %q of this hub", add.CardID)
			}
			address = card.Subject
		} else if found, err := cards.LocalCardBySubject(ctx, address); err == nil {
			card = found
		}
	}
	if address == "" {
		return core.RoomMember{}, Refuse("name the party to add by address or card")
	}
	if remoteHub(address) != "" {
		role, err := roomRole(add.Role)
		if err != nil {
			return core.RoomMember{}, err
		}
		return r.inviteRemote(ctx, viewer, st, address, role)
	}
	party, known, err := r.mail.party(ctx, address)
	if err != nil {
		return core.RoomMember{}, err
	}
	if !known {
		return core.RoomMember{}, Refuse("there is no %s on this hub", address)
	}
	if existing, ok := st.byAddress(party.Address); ok && existing.State != core.RoomMemberLeft {
		return core.RoomMember{}, Refuse("%s is already in the room", party.Name)
	}
	role, err := roomRole(add.Role)
	if err != nil {
		return core.RoomMember{}, err
	}
	now := r.now()
	member := core.RoomMember{
		ID: "rmm_" + uuid.NewString(), RoomID: id, Address: party.Address, Name: party.Name, Description: party.Description,
		OwnerKey: party.Owner, OwnerName: party.OwnerName, Role: role, State: core.RoomMemberActive, AddedBy: viewer.Address,
		JoinedSeq: st.room.LastSeq, SeenSeq: st.room.LastSeq, JoinedAt: now,
	}
	switch party.Kind {
	case core.MailPartyPerson:
		if !st.manager(viewer) {
			return core.RoomMember{}, ErrForbidden
		}
		member.Kind, member.Handle = core.RoomMemberPerson, st.handleFor(party.Address, personHandle(party))
	case core.MailPartyAgent:
		if _, isMember := st.person(viewer); !viewer.controls(party) || (!isMember && !viewer.Admin) {
			return core.RoomMember{}, ErrForbidden
		}
		member.Kind, member.Grant = core.RoomMemberAgent, core.GrantAsk
		want := party.Name
		if card != nil {
			member.CardID, want = card.ID, card.Handle
			member.Description = firstNonEmpty(card.Description, member.Description)
		}
		member.Handle = st.handleFor(party.Address, want)
		if st.room.ShareHistory {
			member.SeenSeq = 0
		}
	default:
		return core.RoomMember{}, Refuse("only people and agents join rooms")
	}
	if err := r.store.AddRoomMember(ctx, member); err != nil {
		return core.RoomMember{}, err
	}
	if member.Kind == core.RoomMemberAgent && st.room.DefaultMember == "" {
		st.room.DefaultMember, st.room.UpdatedAt = member.ID, now
		if err := r.store.UpdateRoom(ctx, st.room); err != nil {
			return core.RoomMember{}, err
		}
	}
	text := fmt.Sprintf("%s added @%s", r.nameOf(ctx, viewer), member.Handle)
	if member.Kind == core.RoomMemberAgent {
		text += ", an agent of " + ownerLabel(member, st.members...)
	}
	if role != "" {
		text += ", as: " + oneLineText(role, 200)
	}
	if _, err := r.notice(ctx, st.room.ID, text+"."); err != nil {
		return member, err
	}
	return member, nil
}

func roomRole(role string) (string, error) {
	role = strings.TrimSpace(role)
	if utf8.RuneCountInString(role) > core.RoomMaxRoleRunes {
		return "", Refuse("a role is at most %d characters", core.RoomMaxRoleRunes)
	}
	return role, nil
}

// MemberChange is what can change about a member. A nil field is unchanged.
type MemberChange struct {
	Role  *string `json:"role,omitempty"`
	Grant *string `json:"grant,omitempty"`
	Muted *bool   `json:"muted,omitempty"`
}

// UpdateMember changes a member's role, grant or mute. The manager and an
// agent's owner write its role and mute it; only its owner sets its grant.
func (r *Rooms) UpdateMember(ctx context.Context, viewer Viewer, id, memberID string, change MemberChange) (core.RoomMember, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	st, err := r.load(ctx, id)
	if err != nil {
		return core.RoomMember{}, err
	}
	member, ok := st.member(memberID)
	if !ok || member.State == core.RoomMemberLeft {
		return core.RoomMember{}, Refuse("there is no member %q in this room", memberID)
	}
	owner := r.owns(ctx, viewer, member)
	if !owner && !st.manager(viewer) {
		return core.RoomMember{}, ErrForbidden
	}
	if change.Role != nil {
		role, err := roomRole(*change.Role)
		if err != nil {
			return member, err
		}
		member.Role = role
	}
	if change.Grant != nil {
		if member.Kind != core.RoomMemberAgent {
			return member, Refuse("only an agent has a grant")
		}
		if !owner {
			return member, ErrForbidden
		}
		if *change.Grant != core.GrantAsk && *change.Grant != core.GrantDelegate {
			return member, Refuse("the grant is ask or delegate")
		}
		member.Grant = *change.Grant
	}
	if change.Muted != nil {
		if member.Kind != core.RoomMemberAgent {
			return member, Refuse("only an agent can be muted")
		}
		member.State = core.RoomMemberActive
		if *change.Muted {
			member.State = core.RoomMemberMuted
		}
	}
	if err := r.store.UpdateRoomMember(ctx, member); err != nil {
		return member, err
	}
	if member.State == core.RoomMemberMuted {
		if _, err := r.store.CancelRoomTurns(ctx, id, "", member.ID, r.now()); err != nil {
			return member, err
		}
	}
	return member, nil
}

// RemoveMember takes a member out: the manager removes anyone, an owner
// their agent, a person themself. Its pending turns are canceled.
func (r *Rooms) RemoveMember(ctx context.Context, viewer Viewer, id, memberID string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	st, err := r.load(ctx, id)
	if err != nil {
		return err
	}
	member, ok := st.member(memberID)
	if !ok || member.State == core.RoomMemberLeft {
		return Refuse("there is no member %q in this room", memberID)
	}
	if !st.manager(viewer) && !r.owns(ctx, viewer, member) {
		return ErrForbidden
	}
	now := r.now()
	member.State, member.LeftAt = core.RoomMemberLeft, &now
	if err := r.store.UpdateRoomMember(ctx, member); err != nil {
		return err
	}
	if _, err := r.store.CancelRoomTurns(ctx, id, "", member.ID, now); err != nil {
		return err
	}
	r.leaveRemote(ctx, id, member)
	if st.room.DefaultMember == member.ID {
		st.room.DefaultMember, st.room.UpdatedAt = "", now
		if err := r.store.UpdateRoom(ctx, st.room); err != nil {
			return err
		}
	}
	text := fmt.Sprintf("@%s left the room.", member.Handle)
	if member.Address != viewer.Address {
		text = fmt.Sprintf("%s removed @%s.", r.nameOf(ctx, viewer), member.Handle)
	}
	_, err = r.notice(ctx, id, text)
	return err
}

// owns reports whether the viewer answers for a member: the person
// themself, or the owner of an agent.
func (r *Rooms) owns(ctx context.Context, viewer Viewer, member core.RoomMember) bool {
	if member.Kind == core.RoomMemberPerson {
		return member.Address == viewer.Address
	}
	if remoteHub(member.Address) != "" {
		// Its owner is on its own hub and answers for it there.
		return false
	}
	if party, known, err := r.mail.party(ctx, member.Address); err == nil && known {
		return viewer.controls(party)
	}
	return viewer.Admin
}

func (r *Rooms) nameOf(ctx context.Context, viewer Viewer) string {
	return firstNonEmpty(r.viewerParty(ctx, viewer).Name, viewer.Name, viewer.Address)
}

// ownerLabel names who owns an agent member: its owner's name, or a person
// in the room of the same owner.
func ownerLabel(member core.RoomMember, members ...core.RoomMember) string {
	if member.OwnerName != "" {
		return member.OwnerName
	}
	if member.OwnerKey == "" {
		return "the administrators"
	}
	for _, m := range members {
		if m.Kind == core.RoomMemberPerson && m.OwnerKey == member.OwnerKey {
			return m.Name
		}
	}
	return "another owner"
}

func oneLineText(text string, limit int) string {
	text = strings.Join(strings.Fields(text), " ")
	if utf8.RuneCountInString(text) > limit {
		return string([]rune(text)[:limit]) + "…"
	}
	return text
}

// Posts returns a room's posts the viewer may read: after a sequence
// number, or the latest ones.
func (r *Rooms) Posts(ctx context.Context, viewer Viewer, id string, after int64) ([]core.RoomPost, error) {
	_, from, err := r.readable(ctx, viewer, id)
	if err != nil {
		return nil, err
	}
	if after > from {
		return r.store.ListRoomPosts(ctx, id, after, 0, roomPostsPage)
	}
	return r.store.LatestRoomPosts(ctx, id, from, roomPostsPage)
}

// Turns returns a room's latest agent turns, newest first.
func (r *Rooms) Turns(ctx context.Context, viewer Viewer, id string) ([]core.RoomTurn, error) {
	if _, _, err := r.readable(ctx, viewer, id); err != nil {
		return nil, err
	}
	return r.store.ListRoomTurns(ctx, id, roomTurnsPage)
}

// Decisions returns a room's decision log.
func (r *Rooms) Decisions(ctx context.Context, viewer Viewer, id string) ([]core.RoomDecision, error) {
	if _, _, err := r.readable(ctx, viewer, id); err != nil {
		return nil, err
	}
	return r.store.ListRoomDecisions(ctx, id, false)
}
