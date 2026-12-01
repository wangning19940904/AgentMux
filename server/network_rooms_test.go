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

func TestPeopleRunARoomThroughTheAPI(t *testing.T) {
	host := newAccountHost(t, true)
	records := withAgents(t, host.srv, host.st)
	ctx := context.Background()
	bridge := host.bearer(t, "bridge-secret")
	bridge.mustOK(http.MethodPost, "/api/v1/auth/setup", map[string]string{"login": "root", "password": "root-password-1"}, nil)
	admin := host.browser(t)
	if code := admin.signIn("root", "root-password-1"); code != http.StatusOK {
		t.Fatalf("admin sign-in = %d", code)
	}
	for _, login := range []string{"bob", "carol"} {
		admin.mustOK(http.MethodPost, "/api/v1/accounts", map[string]any{"login": login, "password": login + "-password-1"}, nil)
	}
	bob, carol := host.browser(t), host.browser(t)
	if bob.signIn("bob", "bob-password-1") != http.StatusOK || carol.signIn("carol", "carol-password-1") != http.StatusOK {
		t.Fatal("member sign-in failed")
	}
	records.addAgent(t, "ops", "Ops")

	var room mailbox.RoomView
	admin.mustOK(http.MethodPost, "/api/v1/network/rooms", map[string]any{"name": "Release", "description": "Ship 4.2", "reply_mode": "mentions"}, &room)
	if room.ID == "" || room.ReplyMode != core.RoomReplyMentions || !room.Can.Manage || room.Me == "" {
		t.Fatalf("room = %+v", room)
	}
	base := "/api/v1/network/rooms/" + room.ID
	var ops, bobMember core.RoomMember
	admin.mustOK(http.MethodPost, base+"/members", map[string]string{"address": "agent:ops", "role": "runs deploys"}, &ops)
	admin.mustOK(http.MethodPost, base+"/members", map[string]string{"address": "person:bob"}, &bobMember)
	if ops.Handle != "ops" || ops.Role != "runs deploys" || ops.Grant != core.GrantAsk {
		t.Fatalf("ops = %+v", ops)
	}
	// A member reads the room; an outsider gets nothing.
	var list struct {
		Rooms []mailbox.RoomView `json:"rooms"`
	}
	bob.mustOK(http.MethodGet, "/api/v1/network/rooms", nil, &list)
	if len(list.Rooms) != 1 || list.Rooms[0].Can.Manage || !list.Rooms[0].Can.Post {
		t.Fatalf("bob's rooms = %+v", list.Rooms)
	}
	carol.mustOK(http.MethodGet, "/api/v1/network/rooms", nil, &list)
	if len(list.Rooms) != 0 {
		t.Fatalf("carol's rooms = %+v", list.Rooms)
	}
	if code := carol.do(http.MethodGet, base, nil, nil); code != http.StatusForbidden {
		t.Fatalf("carol reading = %d", code)
	}
	if code := bob.do(http.MethodPut, base+"/members/"+ops.ID, map[string]string{"grant": "delegate"}, nil); code != http.StatusForbidden {
		t.Fatalf("bob setting the administrators' grant = %d", code)
	}
	if code := bob.do(http.MethodPut, base, map[string]any{"hourly_turns": 100}, nil); code != http.StatusForbidden {
		t.Fatalf("bob changing settings = %d", code)
	}

	// Bob's post wakes Ops; it is another owner's request, so restricted.
	var post core.RoomPost
	bob.mustOK(http.MethodPost, base+"/posts", map[string]string{"text": "@ops is staging up?"}, &post)
	if len(post.Woke) != 1 || post.Woke[0].Member != ops.ID || post.RequestID == "" {
		t.Fatalf("post = %+v", post)
	}
	host.srv.Rooms().DeliverPending(ctx)
	events := records.events("ops")
	if len(events) != 1 || events[0].ThreadKey != "room:"+room.ID || events[0].External == nil || events[0].External.Grant != core.GrantAsk ||
		!strings.Contains(events[0].Text, "> @ops is staging up?") {
		t.Fatalf("events = %+v", events)
	}
	var reply struct {
		Room *core.MailRoomTurn `json:"room"`
	}
	if err := json.Unmarshal(events[0].Reply, &reply); err != nil || reply.Room == nil {
		t.Fatalf("reply target = %s", events[0].Reply)
	}
	// Ops answers; the reply lands in the room.
	if err := host.srv.Mailbox().ReplyToRoom(ctx, "agent:ops", *reply.Room, "Staging is up."); err != nil {
		t.Fatal(err)
	}
	var posts struct {
		Posts []core.RoomPost `json:"posts"`
	}
	bob.mustOK(http.MethodGet, base+"/posts", nil, &posts)
	if last := posts.Posts[len(posts.Posts)-1]; last.Kind != core.RoomPostReply || last.Author != ops.ID || last.Text != "Staging is up." {
		t.Fatalf("posts = %+v", posts.Posts)
	}

	// Stop, extend and the decision log.
	bob.mustOK(http.MethodPost, base+"/posts", map[string]string{"text": "@ops deploy it"}, &post)
	var stopped map[string]int
	bob.mustOK(http.MethodPost, base+"/stop", map[string]string{"request_id": post.RequestID}, &stopped)
	if stopped["stopped"] != 1 {
		t.Fatalf("stopped = %+v", stopped)
	}
	var turns struct {
		Turns []core.RoomTurn `json:"turns"`
	}
	admin.mustOK(http.MethodGet, base+"/turns", nil, &turns)
	if len(turns.Turns) != 2 || turns.Turns[0].State != core.RoomTurnCanceled || turns.Turns[1].State != core.RoomTurnReplied {
		t.Fatalf("turns = %+v", turns.Turns)
	}
	bob.mustOK(http.MethodPost, base+"/extend", map[string]any{}, &room)
	if room.PausedAt != nil || room.BudgetFrom == nil {
		t.Fatalf("extended room = %+v", room.Room)
	}
	var decision core.RoomDecision
	bob.mustOK(http.MethodPost, base+"/decisions", map[string]any{"text": "Deploy after the review"}, &decision)
	var decisions struct {
		Decisions []core.RoomDecision `json:"decisions"`
	}
	admin.mustOK(http.MethodGet, base+"/decisions", nil, &decisions)
	if len(decisions.Decisions) != 1 || decisions.Decisions[0].ByAddress != "person:bob" {
		t.Fatalf("decisions = %+v", decisions.Decisions)
	}
	if code := carol.do(http.MethodPost, base+"/posts", map[string]string{"text": "hi"}, nil); code != http.StatusForbidden {
		t.Fatalf("carol posting = %d", code)
	}
	if code := admin.do(http.MethodGet, "/api/v1/network/rooms/room_none", nil, nil); code != http.StatusUnprocessableEntity {
		t.Fatalf("unknown room = %d", code)
	}
	// Bob leaves.
	bob.mustOK(http.MethodDelete, base+"/members/"+bobMember.ID, nil, nil)
	if code := bob.do(http.MethodGet, base, nil, nil); code != http.StatusForbidden {
		t.Fatalf("bob after leaving = %d", code)
	}
}

func TestRoomRoutesAreOpenToMembersOnlyWhereTheRoomsDecide(t *testing.T) {
	for _, c := range []struct {
		method, path string
		want         bool
	}{
		{http.MethodGet, "/api/v1/network/rooms", true},
		{http.MethodPost, "/api/v1/network/rooms", true},
		{http.MethodDelete, "/api/v1/network/rooms", false},
		{http.MethodGet, "/api/v1/network/rooms/room_1", true},
		{http.MethodPut, "/api/v1/network/rooms/room_1", true},
		{http.MethodDelete, "/api/v1/network/rooms/room_1", false},
		{http.MethodPost, "/api/v1/network/rooms/room_1/members", true},
		{http.MethodPut, "/api/v1/network/rooms/room_1/members/rmm_1", true},
		{http.MethodDelete, "/api/v1/network/rooms/room_1/members/rmm_1", true},
		{http.MethodGet, "/api/v1/network/rooms/room_1/posts", true},
		{http.MethodPost, "/api/v1/network/rooms/room_1/stop", true},
		{http.MethodGet, "/api/v1/network/rooms/room_1/stop", false},
		{http.MethodGet, "/api/v1/network/rooms/room_1/turns", true},
		{http.MethodGet, "/api/v1/network/roomsx", false},
		{http.MethodGet, "/api/v1/network/rooms/", false},
	} {
		if got := networkRoomsMemberRoute(c.method, c.path); got != c.want {
			t.Errorf("%s %s = %v, want %v", c.method, c.path, got, c.want)
		}
	}
}
