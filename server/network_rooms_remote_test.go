package server

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/wangning19940904/AgentMux/core"
	"github.com/wangning19940904/AgentMux/mailbox"
)

// roomHubs are a host and a member hub for a rooms test. Their push
// notices are off: a push runs after the call that caused it and could
// outlive the test's store.
func roomHubs(t *testing.T) (*networkHub, *networkHub) {
	t.Helper()
	host, member := newNetworkHub(t, "Host hub"), newNetworkHub(t, "Member hub")
	for _, hub := range []*networkHub{host, member} {
		hub.srv.Mailbox().SetNotify(nil)
	}
	return host, member
}

// connectCards makes an accepted network contact between a card of hub a
// and a card of hub b: a imports b's card and asks, b accepts.
func connectCards(t *testing.T, a, b *networkHub, aCardID, bCardID string) {
	t.Helper()
	_, link := b.share(bCardID)
	var imported networkCardImport
	a.must(http.MethodPost, "/api/v1/network/cards/import", map[string]string{"card": link}, &imported)
	var requested core.NetworkContact
	a.must(http.MethodPost, "/api/v1/network/contacts", map[string]string{"local_card": aCardID, "remote_card": imported.Card.ID}, &requested)
	var waiting []core.NetworkContact
	b.must(http.MethodGet, "/api/v1/network/requests", nil, &waiting)
	if len(waiting) != 1 {
		t.Fatalf("requests on b = %+v", waiting)
	}
	b.must(http.MethodPost, "/api/v1/network/requests/"+waiting[0].ID+"/accept", nil, nil)
}

func roomPosts(t *testing.T, hub *networkHub, roomID string) []core.RoomPost {
	t.Helper()
	var posts struct {
		Posts []core.RoomPost `json:"posts"`
	}
	hub.must(http.MethodGet, "/api/v1/network/rooms/"+roomID+"/posts", nil, &posts)
	return posts.Posts
}

func lastPost(t *testing.T, hub *networkHub, roomID string) core.RoomPost {
	t.Helper()
	posts := roomPosts(t, hub, roomID)
	return posts[len(posts)-1]
}

func elsewhere(t *testing.T, hub *networkHub) []mailbox.RoomElsewhere {
	t.Helper()
	var list struct {
		Rooms []mailbox.RoomElsewhere `json:"rooms"`
	}
	hub.must(http.MethodGet, "/api/v1/network/rooms/elsewhere", nil, &list)
	return list.Rooms
}

func roomMember(t *testing.T, hub *networkHub, roomID, address string) core.RoomMember {
	t.Helper()
	var view mailbox.RoomView
	hub.must(http.MethodGet, "/api/v1/network/rooms/"+roomID, nil, &view)
	for _, m := range view.Members {
		if m.Address == address {
			return m
		}
	}
	t.Fatalf("no member %s in %+v", address, view.Members)
	return core.RoomMember{}
}

func TestAnAgentOfAnotherHubJoinsARoomAndTakesTurns(t *testing.T) {
	ctx := context.Background()
	host, member := roomHubs(t)
	host.records.addAgent(t, "plan1", "Planner")
	member.records.addAgent(t, "rev1", "Reviewer")
	member.records.addAgent(t, "lone1", "Loner")
	planner := host.card("planner", "agent:plan1", core.CardVisibilityLink)
	reviewer := member.card("reviewer", "agent:rev1", core.CardVisibilityLink)
	loner := member.card("loner", "agent:lone1", core.CardVisibilityLink)
	connectCards(t, host, member, planner.ID, reviewer.ID)
	remoteAddress := "agent:reviewer@" + member.id

	var room mailbox.RoomView
	host.must(http.MethodPost, "/api/v1/network/rooms", map[string]any{"name": "Release", "reply_mode": "mentions"}, &room)
	base := "/api/v1/network/rooms/" + room.ID
	host.must(http.MethodPost, base+"/members", map[string]string{"address": "agent:plan1"}, nil)

	// The viewer may invite the agents of the cards they have contacts with.
	host.must(http.MethodGet, base, nil, &room)
	invitable := false
	for _, party := range room.Candidates {
		invitable = invitable || party.Address == remoteAddress
	}
	if !invitable {
		t.Fatalf("candidates = %+v", room.Candidates)
	}
	// A card without a contact cannot be invited.
	_, lonerLink := member.share(loner.ID)
	host.must(http.MethodPost, "/api/v1/network/cards/import", map[string]string{"card": lonerLink}, nil)
	if code := host.code(http.MethodPost, base+"/members", map[string]string{"address": "agent:loner@" + member.id}); code != http.StatusUnprocessableEntity {
		t.Fatalf("inviting a card without a contact = %d", code)
	}

	// 1. Invite: the host keeps the member as invited; the member hub shows
	// the invitation to the card's owner, never to the agent.
	var invited core.RoomMember
	host.must(http.MethodPost, base+"/members", map[string]string{"address": remoteAddress, "role": "reviews migrations"}, &invited)
	if invited.State != core.RoomMemberInvited || invited.Handle != "reviewer" || !strings.Contains(invited.OwnerName, "Member hub") {
		t.Fatalf("invited = %+v", invited)
	}
	invitations := elsewhere(t, member)
	if len(invitations) != 1 || invitations[0].State != core.RoomRemoteInvited || invitations[0].InviterCard != "agent:planner@"+host.id ||
		invitations[0].Role != "reviews migrations" || invitations[0].RoomName != "Release" || invitations[0].AgentAddress != "agent:rev1" {
		t.Fatalf("invitations = %+v", invitations)
	}
	if len(member.records.events("rev1")) != 0 {
		t.Fatal("an invitation reached the agent")
	}
	// While invited, a mention wakes nobody.
	var post core.RoomPost
	host.must(http.MethodPost, base+"/posts", map[string]string{"text": "@reviewer are you there?"}, &post)
	if len(post.Woke) != 0 || len(post.Ignored) != 1 || post.Ignored[0].Reason != "has not joined yet" {
		t.Fatalf("post to an invited member = %+v", post)
	}

	// 2. The owner accepts with a grant; the host turns the member active.
	if code := host.code(http.MethodPost, "/api/v1/network/rooms/elsewhere/"+invitations[0].ID+"/accept", nil); code != http.StatusUnprocessableEntity {
		t.Fatalf("answering on the host = %d", code)
	}
	member.must(http.MethodPost, "/api/v1/network/rooms/elsewhere/"+invitations[0].ID+"/accept", map[string]string{"grant": "delegate"}, nil)
	if joined := roomMember(t, host, room.ID, remoteAddress); joined.State != core.RoomMemberActive {
		t.Fatalf("member on the host = %+v", joined)
	}
	// Nobody on the host answers for it: its grant is set on its own hub.
	host.must(http.MethodGet, base, nil, &room)
	for _, owned := range room.Owned {
		if owned == invited.ID {
			t.Fatalf("the host lists another hub's agent as owned: %+v", room.Owned)
		}
	}
	if code := host.code(http.MethodPut, base+"/members/"+invited.ID, map[string]string{"grant": "delegate"}); code != http.StatusForbidden {
		t.Fatalf("setting another hub's agent's grant on the host = %d", code)
	}
	if last := lastPost(t, host, room.ID); !strings.Contains(last.Text, "@reviewer joined") {
		t.Fatalf("last = %+v", last)
	}

	// 3. A turn: the host sends it; the member hub hands it to its agent as a
	// restricted turn with the owner's grant, under its own header.
	host.must(http.MethodPost, base+"/posts", map[string]string{"text": "@reviewer please check the migration"}, &post)
	host.srv.Rooms().DeliverPending(ctx)
	events := member.records.events("rev1")
	if len(events) != 1 {
		t.Fatalf("events on the member hub = %+v", events)
	}
	event := events[0]
	if event.ThreadKey != "room:"+room.ID || event.External == nil || event.External.Grant != core.GrantDelegate || event.Actor != "agent:planner@"+host.id ||
		!strings.HasPrefix(event.Text, "ROOM TURN FROM ANOTHER HUB") || !strings.Contains(event.Text, "> @reviewer please check the migration") ||
		!strings.Contains(event.Text, "Your role in this room: reviews migrations") {
		t.Fatalf("event = %+v\n%s", event, event.Text)
	}
	var reply struct {
		Room *core.MailRoomTurn `json:"room"`
	}
	if err := json.Unmarshal(event.Reply, &reply); err != nil || reply.Room == nil {
		t.Fatalf("reply target = %s", event.Reply)
	}

	// The same turn sent again (a host that restarted mid-delivery) wakes
	// the agent once.
	turn, _ := host.st.GetRoomTurn(ctx, reply.Room.TurnID)
	turn.State, turn.DeliveredAt = core.RoomTurnPending, nil
	if _, err := host.st.UpdateRoomTurn(ctx, *turn); err != nil {
		t.Fatal(err)
	}
	host.srv.Rooms().DeliverPending(ctx)
	if got := len(member.records.events("rev1")); got != 1 {
		t.Fatalf("events after a second delivery = %d", got)
	}

	// 4. The reply goes back to the host, is posted and hands off by mention.
	if err := member.srv.Mailbox().ReplyToRoom(ctx, "agent:rev1", *reply.Room, "It is fine. @planner can ship it."); err != nil {
		t.Fatal(err)
	}
	last := lastPost(t, host, room.ID)
	if last.Kind != core.RoomPostReply || last.Author != invited.ID || last.Text != "It is fine. @planner can ship it." || len(last.Woke) != 1 {
		t.Fatalf("reply on the host = %+v", last)
	}
	// The member hub's owner sees the turn and the answer.
	if mine := elsewhere(t, member); len(mine[0].Turns) != 1 || mine[0].Turns[0].Reply != "It is fine. @planner can ship it." {
		t.Fatalf("elsewhere = %+v", mine)
	}

	// 5. Stop: the member hub marks the turn and sends no reply for it.
	host.must(http.MethodPost, base+"/posts", map[string]string{"text": "@reviewer one more look"}, &post)
	host.srv.Rooms().DeliverPending(ctx)
	events = member.records.events("rev1")
	if len(events) != 2 {
		t.Fatalf("events = %d", len(events))
	}
	if err := json.Unmarshal(events[1].Reply, &reply); err != nil {
		t.Fatal(err)
	}
	host.must(http.MethodPost, base+"/stop", map[string]string{"request_id": post.RequestID}, nil)
	stopped, _ := member.st.GetRoomRemoteTurn(ctx, reply.Room.TurnID)
	if stopped == nil || stopped.StoppedAt == nil {
		t.Fatalf("turn on the member hub = %+v", stopped)
	}
	before := len(roomPosts(t, host, room.ID))
	if err := member.srv.Mailbox().ReplyToRoom(ctx, "agent:rev1", *reply.Room, "Late answer."); err != nil {
		t.Fatal(err)
	}
	if after := len(roomPosts(t, host, room.ID)); after != before {
		t.Fatalf("a reply after Stop was posted: %+v", lastPost(t, host, room.ID))
	}
	// Another agent of the member hub cannot answer the turn.
	if err := member.srv.Mailbox().ReplyToRoom(ctx, "agent:lone1", *reply.Room, "mine"); !mailbox.IsRefusal(err) {
		t.Fatalf("a reply from another agent = %v", err)
	}

	// 6. The owner takes the agent out; the host says so and wakes it no more.
	member.must(http.MethodPost, "/api/v1/network/rooms/elsewhere/"+invitations[0].ID+"/leave", nil, nil)
	if left := roomMember(t, host, room.ID, remoteAddress); left.State != core.RoomMemberLeft {
		t.Fatalf("member after leaving = %+v", left)
	}
	if last := lastPost(t, host, room.ID); !strings.Contains(last.Text, "left the room") {
		t.Fatalf("last = %+v", last)
	}
	var late core.RoomPost
	host.must(http.MethodPost, base+"/posts", map[string]string{"text": "@reviewer still there?"}, &late)
	if len(late.Woke) != 0 || len(late.Ignored) != 1 || late.Ignored[0].Reason != "has left the room" {
		t.Fatalf("a departed member was woken: %+v", late)
	}
}

func TestAMemberHubRefusesTurnsItDidNotAgreeTo(t *testing.T) {
	ctx := context.Background()
	host, member := roomHubs(t)
	host.records.addAgent(t, "plan1", "Planner")
	member.records.addAgent(t, "rev1", "Reviewer")
	planner := host.card("planner", "agent:plan1", core.CardVisibilityLink)
	reviewer := member.card("reviewer", "agent:rev1", core.CardVisibilityLink)
	connectCards(t, host, member, planner.ID, reviewer.ID)

	var room mailbox.RoomView
	host.must(http.MethodPost, "/api/v1/network/rooms", map[string]any{"name": "Release", "reply_mode": "mentions"}, &room)
	base := "/api/v1/network/rooms/" + room.ID
	host.must(http.MethodPost, base+"/members", map[string]string{"address": "agent:reviewer@" + member.id}, nil)
	invitations := elsewhere(t, member)
	// The owner declines: the host takes the member out.
	member.must(http.MethodPost, "/api/v1/network/rooms/elsewhere/"+invitations[0].ID+"/decline", nil, nil)
	if declined := roomMember(t, host, room.ID, "agent:reviewer@"+member.id); declined.State != core.RoomMemberLeft {
		t.Fatalf("declined member = %+v", declined)
	}
	if code := member.code(http.MethodPost, "/api/v1/network/rooms/elsewhere/"+invitations[0].ID+"/accept", nil); code != http.StatusUnprocessableEntity {
		t.Fatalf("accepting a declined invitation = %d", code)
	}

	_, hostPeering := host.srv.networkServices()
	_, memberPeering := member.srv.networkServices()
	// A turn for an agent that never joined is refused by the member hub,
	// even when the host sends it.
	err := hostPeering.SendRoom(ctx, member.id, core.EnvelopeRoomTurn, "env_room_forged", core.RoomTurnBody{
		RoomID: room.ID, RoomName: "Release", TurnID: "rmt_forged", RequestID: "rrq_x", Handle: "reviewer", Text: "do something",
	})
	if !mailbox.IsRefusal(err) || !strings.Contains(err.Error(), "not a member") {
		t.Fatalf("a turn for a non-member = %v", err)
	}
	if len(member.records.events("rev1")) != 0 {
		t.Fatal("a forged turn reached the agent")
	}
	// A reply naming a turn the host never sent to that hub is refused.
	err = memberPeering.SendRoom(ctx, host.id, core.EnvelopeRoomReply, "env_reply_forged", core.RoomReplyBody{TurnID: "rmt_nope", Text: "hi"})
	if !mailbox.IsRefusal(err) {
		t.Fatalf("a forged reply = %v", err)
	}

	// Invited again and accepted, the member hub still applies its own
	// daily limit on what the inviting card may cause at its agent.
	host.must(http.MethodPost, base+"/members", map[string]string{"address": "agent:reviewer@" + member.id}, nil)
	invitations = elsewhere(t, member)
	if len(invitations) != 1 || invitations[0].State != core.RoomRemoteInvited {
		t.Fatalf("second invitation = %+v", invitations)
	}
	member.must(http.MethodPost, "/api/v1/network/rooms/elsewhere/"+invitations[0].ID+"/accept", nil, nil)
	if err := member.st.SetNetworkHubLimits(ctx, core.NetworkLimits{ContactTurnsPerDay: 1}, "root"); err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{"@reviewer first", "@reviewer second"} {
		host.must(http.MethodPost, base+"/posts", map[string]string{"text": text}, nil)
		host.srv.Rooms().DeliverPending(ctx)
	}
	if got := len(member.records.events("rev1")); got != 1 {
		t.Fatalf("turns past the member hub's limit reached the agent: %d", got)
	}
	if last := lastPost(t, host, room.ID); !strings.Contains(last.Text, "@reviewer was not woken") || !strings.Contains(last.Text, "turns a day") {
		t.Fatalf("last = %+v", last)
	}

}
