package mailbox

// Posting in a room, and the limits that end a conversation
// (docs/architecture/agent-rooms.md §3, §5): every agent turn belongs to a
// person's live request, a request causes at most the room's turns per
// request, and a person's Stop ends every turn under it.

import (
	"context"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/wangning19940904/AgentMux/core"
)

// Post writes a person's post in a room and wakes whom it should.
func (r *Rooms) Post(ctx context.Context, viewer Viewer, id, text string) (core.RoomPost, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return core.RoomPost{}, Refuse("a post needs text")
	}
	if utf8.RuneCountInString(text) > MaxMessageRunes {
		text = string([]rune(text)[:MaxMessageRunes])
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	st, err := r.load(ctx, id)
	if err != nil {
		return core.RoomPost{}, err
	}
	author, ok := st.person(viewer)
	if !ok || author.State != core.RoomMemberActive {
		return core.RoomPost{}, ErrForbidden
	}
	now := r.now()
	plan := planRoomWakes(st.room, st.members, author, text)
	post := core.RoomPost{
		RoomID: id, ID: "rmp_" + uuid.NewString(), Kind: core.RoomPostPerson, Author: author.ID, AuthorAddress: author.Address,
		AuthorName: author.Name, Text: text, Mentions: plan.mentions, Woke: plan.woke, Ignored: plan.ignored, CreatedAt: now,
	}
	var request *core.RoomRequest
	var turns []core.RoomTurn
	if len(plan.woke) > 0 {
		request = &core.RoomRequest{ID: "rrq_" + uuid.NewString(), RoomID: id, ByAddress: author.Address, ByName: author.Name, CreatedAt: now}
		post.RequestID = request.ID
		woke := plan.woke
		if len(woke) > st.room.RequestTurns {
			for _, w := range woke[st.room.RequestTurns:] {
				m, _ := st.member(w.Member)
				post.Ignored = append(post.Ignored, core.RoomIgnoredMention{Name: m.Handle, Reason: "the request may wake at most " + fmt.Sprint(st.room.RequestTurns) + " agents"})
			}
			woke = woke[:st.room.RequestTurns]
			post.Woke = woke
		}
		turns = r.turnsFor(id, request.ID, author.Address, woke, now)
	}
	stored, _, err := r.store.AppendRoomPost(ctx, post, request, turns)
	if err != nil {
		return core.RoomPost{}, err
	}
	if len(turns) > 0 {
		r.Wake()
	}
	return stored, nil
}

func (r *Rooms) turnsFor(roomID, requestID, cause string, woke []core.RoomWake, now time.Time) []core.RoomTurn {
	turns := make([]core.RoomTurn, 0, len(woke))
	for _, w := range woke {
		turns = append(turns, core.RoomTurn{
			// Version 7 ids grow with time, so turns woken by one post are
			// delivered in the order they were woken.
			ID: "rmt_" + uuid.Must(uuid.NewV7()).String(), RoomID: roomID, RequestID: requestID, MemberID: w.Member, Reason: w.Reason,
			CauseAddress: cause, State: core.RoomTurnPending, CreatedAt: now,
		})
	}
	return turns
}

// requestLive reports whether a request may still cause turns, and ends it
// when its time ran out.
func (r *Rooms) requestLive(ctx context.Context, request *core.RoomRequest) (bool, error) {
	if request == nil || request.EndedReason != "" {
		return false, nil
	}
	if r.now().Sub(request.CreatedAt) > core.RoomRequestLifetime {
		_, err := r.store.EndRoomRequest(ctx, request.ID, core.RoomRequestExpired, "", r.now())
		request.EndedReason = core.RoomRequestExpired
		return false, err
	}
	return true, nil
}

// AcceptReply posts an agent's reply to its turn. A reply to a turn of a
// stopped request is dropped and wakes nobody; the same text for the same
// turn posts once. The reply's mentions hand work to other agents, under
// the turn's request.
func (r *Rooms) AcceptReply(ctx context.Context, from, turnID, text string) error {
	text = strings.TrimSpace(text)
	if utf8.RuneCountInString(text) > MaxMessageRunes {
		text = string([]rune(text)[:MaxMessageRunes])
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	turn, err := r.store.GetRoomTurn(ctx, turnID)
	if err != nil {
		return err
	}
	if turn == nil {
		return Refuse("there is no room turn %q", turnID)
	}
	st, err := r.load(ctx, turn.RoomID)
	if err != nil {
		return err
	}
	author, ok := st.member(turn.MemberID)
	if !ok || author.Address != from {
		return Refuse("room turn %s belongs to another member", turnID)
	}
	switch turn.State {
	case core.RoomTurnCanceled, core.RoomTurnDropped, core.RoomTurnRefused:
		return nil
	}
	now := r.now()
	request, err := r.store.GetRoomRequest(ctx, turn.RequestID)
	if err != nil {
		return err
	}
	if request == nil || request.EndedReason == core.RoomRequestStopped {
		turn.State, turn.FinishedAt = core.RoomTurnDropped, &now
		if turn.DeliveredAt == nil {
			turn.DeliveredAt = &now
		}
		_, err := r.store.UpdateRoomTurn(ctx, *turn)
		return err
	}
	finish := func() error {
		turn.State, turn.FinishedAt = core.RoomTurnReplied, &now
		if turn.DeliveredAt == nil {
			turn.DeliveredAt = &now
		}
		_, err := r.store.UpdateRoomTurn(ctx, *turn)
		return err
	}
	if text == "" {
		return finish()
	}
	if posted, err := r.store.RoomTurnPosted(ctx, turn.ID, text); err != nil || posted {
		return err
	}
	plan := planRoomWakes(st.room, st.members, author, text)
	post := core.RoomPost{
		RoomID: st.room.ID, ID: "rmp_" + uuid.NewString(), Kind: core.RoomPostReply, Author: author.ID, AuthorAddress: author.Address,
		AuthorName: author.Name, Text: text, RequestID: request.ID, TurnID: turn.ID, Mentions: plan.mentions, Ignored: plan.ignored, CreatedAt: now,
	}
	var turns []core.RoomTurn
	ended := ""
	if len(plan.woke) > 0 {
		live, err := r.requestLive(ctx, request)
		if err != nil {
			return err
		}
		remaining := st.room.RequestTurns - request.Turns
		for _, w := range plan.woke {
			m, _ := st.member(w.Member)
			switch {
			case !live:
				post.Ignored = append(post.Ignored, core.RoomIgnoredMention{Name: m.Handle, Reason: "the request has ended"})
			case remaining <= 0:
				post.Ignored = append(post.Ignored, core.RoomIgnoredMention{Name: m.Handle, Reason: "the request used its turns"})
				ended = core.RoomRequestTurns
			default:
				post.Woke = append(post.Woke, w)
				remaining--
			}
		}
		turns = r.turnsFor(st.room.ID, request.ID, author.Address, post.Woke, now)
	}
	if _, _, err := r.store.AppendRoomPost(ctx, post, nil, turns); err != nil {
		return err
	}
	if err := finish(); err != nil {
		return err
	}
	for _, decision := range proposedDecisions(text) {
		if err := r.store.AddRoomDecision(ctx, core.RoomDecision{
			ID: "rmd_" + uuid.NewString(), RoomID: st.room.ID, Seq: post.Seq, Text: decision, ByAddress: author.Address,
			ByName: author.Name, Proposed: true, CreatedAt: now,
		}); err != nil {
			return err
		}
	}
	if ended != "" {
		if newly, err := r.store.EndRoomRequest(ctx, request.ID, ended, "", now); err != nil {
			return err
		} else if newly {
			text := fmt.Sprintf("%s's request (#%d) used its %d agent turns, so @%s's hand-off woke nobody. Post again to go on.",
				request.ByName, request.Seq, st.room.RequestTurns, author.Handle)
			if err := r.noticeAndTell(ctx, st, text); err != nil {
				return err
			}
		}
	}
	if len(turns) > 0 {
		r.Wake()
	}
	return nil
}

// proposedDecisions are the lines of an agent's reply that start with
// "DECISION:", outside code and quotes.
func proposedDecisions(text string) []string {
	var out []string
	fence := false
	for _, line := range strings.Split(text, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
			fence = !fence
			continue
		}
		if fence {
			continue
		}
		if len(trimmed) > 9 && strings.EqualFold(trimmed[:9], "DECISION:") {
			if decision := strings.TrimSpace(trimmed[9:]); decision != "" {
				out = append(out, oneLineText(decision, 1000))
			}
		}
	}
	return out
}

// Stop ends one request, or every live request of the room when requestID
// is empty: their pending turns are canceled, and replies that arrive later
// from their turns are dropped. Any person in the room may stop.
func (r *Rooms) Stop(ctx context.Context, viewer Viewer, id, requestID string) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	st, err := r.load(ctx, id)
	if err != nil {
		return 0, err
	}
	if _, ok := st.person(viewer); !ok && !viewer.Admin {
		return 0, ErrForbidden
	}
	var requests []core.RoomRequest
	if requestID != "" {
		request, err := r.store.GetRoomRequest(ctx, requestID)
		if err != nil {
			return 0, err
		}
		if request == nil || request.RoomID != id {
			return 0, Refuse("there is no request %q in this room", requestID)
		}
		requests = []core.RoomRequest{*request}
	} else if requests, err = r.liveRequests(ctx, id); err != nil {
		return 0, err
	}
	now := r.now()
	who := r.nameOf(ctx, viewer)
	stopped := 0
	for _, request := range requests {
		newly, err := r.store.EndRoomRequest(ctx, request.ID, core.RoomRequestStopped, viewer.Address, now)
		if err != nil {
			return stopped, err
		}
		canceled, err := r.store.CancelRoomTurns(ctx, id, request.ID, "", now)
		if err != nil {
			return stopped, err
		}
		if newly {
			r.stopRemote(ctx, st, request.ID)
		}
		if !newly && canceled == 0 {
			continue
		}
		stopped++
		text := fmt.Sprintf("%s stopped %s's request (#%d).", who, request.ByName, request.Seq)
		if canceled > 0 {
			text += fmt.Sprintf(" Waiting agent turns canceled: %d.", canceled)
		}
		text += " Replies still on their way are dropped."
		if _, err := r.notice(ctx, id, text); err != nil {
			return stopped, err
		}
	}
	return stopped, nil
}

// Extend lifts a room's pause and gives it a fresh hour of its turn budget.
func (r *Rooms) Extend(ctx context.Context, viewer Viewer, id string) (RoomView, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	st, err := r.load(ctx, id)
	if err != nil {
		return RoomView{}, err
	}
	if _, ok := st.person(viewer); !ok && !viewer.Admin {
		return RoomView{}, ErrForbidden
	}
	now := r.now()
	if err := r.store.ExtendRoom(ctx, id, now); err != nil {
		return RoomView{}, err
	}
	text := fmt.Sprintf("%s extended the room: a fresh hour of %d agent turns.", r.nameOf(ctx, viewer), st.room.HourlyTurns)
	if _, err := r.notice(ctx, id, text); err != nil {
		return RoomView{}, err
	}
	if st, err = r.load(ctx, id); err != nil {
		return RoomView{}, err
	}
	r.Wake()
	return r.view(ctx, viewer, st, true)
}

// RecordDecision adds a person's decision to the room's log, and posts it.
func (r *Rooms) RecordDecision(ctx context.Context, viewer Viewer, id, text string, seq int64) (core.RoomDecision, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return core.RoomDecision{}, Refuse("a decision needs text")
	}
	text = oneLineText(text, 2000)
	r.mu.Lock()
	defer r.mu.Unlock()
	st, err := r.load(ctx, id)
	if err != nil {
		return core.RoomDecision{}, err
	}
	author, ok := st.person(viewer)
	if !ok || author.State != core.RoomMemberActive {
		return core.RoomDecision{}, ErrForbidden
	}
	if seq < 0 || seq > st.room.LastSeq {
		return core.RoomDecision{}, Refuse("there is no post #%d in this room", seq)
	}
	now := r.now()
	post, _, err := r.store.AppendRoomPost(ctx, core.RoomPost{
		RoomID: id, ID: "rmp_" + uuid.NewString(), Kind: core.RoomPostDecision, Author: author.ID, AuthorAddress: author.Address,
		AuthorName: author.Name, Text: text, CreatedAt: now,
	}, nil, nil)
	if err != nil {
		return core.RoomDecision{}, err
	}
	if seq == 0 {
		seq = post.Seq
	}
	decision := core.RoomDecision{
		ID: "rmd_" + uuid.NewString(), RoomID: id, Seq: seq, Text: text, ByAddress: author.Address, ByName: author.Name, CreatedAt: now,
	}
	return decision, r.store.AddRoomDecision(ctx, decision)
}

// notice posts what the host has to say in a room. A notice wakes nobody.
func (r *Rooms) notice(ctx context.Context, roomID, text string) (core.RoomPost, error) {
	post, _, err := r.store.AppendRoomPost(ctx, core.RoomPost{
		RoomID: roomID, ID: "rmp_" + uuid.NewString(), Kind: core.RoomPostNotice, Text: text, CreatedAt: r.now(),
	}, nil, nil)
	return post, err
}

// noticeAndTell posts a notice that stopped a conversation, and tells the
// room's owners: its people and the owners of its agents on this hub.
func (r *Rooms) noticeAndTell(ctx context.Context, st roomState, text string) error {
	post, err := r.notice(ctx, st.room.ID, text)
	if err != nil {
		return err
	}
	r.tellOwners(ctx, st, post.ID, st.room.Name+": "+text)
	return nil
}

// tellOwners pushes a note to everyone who answers for a member of a room.
func (r *Rooms) tellOwners(ctx context.Context, st roomState, id, text string) {
	_, _, _, notify := r.mail.collaborators()
	if notify == nil {
		return
	}
	logins := map[string]bool{}
	var order []string
	add := func(address string) {
		parsed, ok := core.ParseMailAddress(address)
		if !ok || !parsed.Local() || parsed.Kind != core.MailPartyPerson || logins[parsed.ID] {
			return
		}
		logins[parsed.ID] = true
		order = append(order, parsed.ID)
	}
	for _, m := range st.members {
		if m.State == core.RoomMemberLeft {
			continue
		}
		if m.Kind == core.RoomMemberPerson {
			add(m.Address)
			continue
		}
		party, known, err := r.mail.party(ctx, m.Address)
		if err != nil || !known {
			continue
		}
		owners, err := r.mail.ownersOf(ctx, party)
		if err != nil {
			continue
		}
		for _, owner := range owners {
			add(owner.Address)
		}
	}
	message := core.MailMessage{ID: id, From: "room:" + st.room.ID, FromName: st.room.Name, Text: text, CreatedAt: r.now(), Kind: core.MailKindNotify}
	for _, login := range order {
		notify(ctx, login, message)
	}
}

// Digest pushes each owner the decisions of their rooms not yet sent in a
// digest, one note per room, and marks them sent.
func (r *Rooms) Digest(ctx context.Context) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.lastDigest = r.now()
	decisions, err := r.store.ListRoomDecisions(ctx, "", true)
	if err != nil || len(decisions) == 0 {
		if err != nil && ctx.Err() == nil {
			r.log.Warn("rooms: list decisions for the digest", "err", err)
		}
		return
	}
	byRoom := map[string][]core.RoomDecision{}
	var order []string
	for _, d := range decisions {
		if _, seen := byRoom[d.RoomID]; !seen {
			order = append(order, d.RoomID)
		}
		byRoom[d.RoomID] = append(byRoom[d.RoomID], d)
	}
	for _, roomID := range order {
		st, err := r.load(ctx, roomID)
		if err != nil {
			continue
		}
		items := byRoom[roomID]
		lines := make([]string, 0, len(items))
		ids := make([]string, 0, len(items))
		for _, d := range items {
			line := d.Text
			if d.Proposed {
				line += " (proposed by " + d.ByName + ")"
			}
			lines = append(lines, line)
			ids = append(ids, d.ID)
		}
		text := fmt.Sprintf("%s: %d new decisions: %s", st.room.Name, len(items), strings.Join(lines, "; "))
		r.tellOwners(ctx, st, "rmdigest_"+uuid.NewString(), oneLineText(text, 1500))
		if err := r.store.MarkRoomDecisionsDigested(ctx, ids, r.now()); err != nil {
			r.log.Warn("rooms: mark decisions digested", "room", roomID, "err", err)
		}
	}
}
