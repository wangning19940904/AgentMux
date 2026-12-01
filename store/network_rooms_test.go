package store

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/wangning19940904/AgentMux/core"
)

func TestRoomStoreOnSQLite(t *testing.T) {
	st, err := OpenLegacySQLite(filepath.Join(t.TempDir(), "rooms.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	exerciseRoomStore(t, st)
	exerciseRoomRemoteStore(t, st)
}

func TestRoomStoreOnPostgres(t *testing.T) {
	st := openPostgresIntegrationStore(t)
	exerciseRoomStore(t, st)
	exerciseRoomRemoteStore(t, st)
}

// exerciseRoomStore checks what the rooms rely on: posts numbered in
// order, one pending turn per member, request counts, conditional turn
// updates and the budget count.
func exerciseRoomStore(t *testing.T, st *Store) {
	t.Helper()
	ctx := context.Background()
	now := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	room := core.Room{ID: "room_1", Name: "Release", ReplyMode: core.RoomReplyDefault, RequestTurns: 8, HourlyTurns: 30,
		CreatedBy: "person:alice", OwnerKey: "acc_alice", CreatedAt: now, UpdatedAt: now}
	alice := core.RoomMember{ID: "rmm_alice", RoomID: "room_1", Kind: core.RoomMemberPerson, Address: "person:alice", Handle: "alice", Name: "Alice",
		State: core.RoomMemberActive, JoinedAt: now}
	if err := st.CreateRoom(ctx, room, alice); err != nil {
		t.Fatal(err)
	}
	planner := core.RoomMember{ID: "rmm_planner", RoomID: "room_1", Kind: core.RoomMemberAgent, Address: "agent:planner", Handle: "planner",
		Name: "Planner", Role: "plans", Grant: core.GrantAsk, State: core.RoomMemberActive, JoinedAt: now.Add(time.Second)}
	if err := st.AddRoomMember(ctx, planner); err != nil {
		t.Fatal(err)
	}
	request := &core.RoomRequest{ID: "rrq_1", RoomID: "room_1", ByAddress: "person:alice", ByName: "Alice", CreatedAt: now}
	turn := core.RoomTurn{ID: "rmt_1", RoomID: "room_1", RequestID: "rrq_1", MemberID: "rmm_planner", Reason: core.RoomWakeMention,
		CauseAddress: "person:alice", CreatedAt: now}
	post, stored, err := st.AppendRoomPost(ctx, core.RoomPost{RoomID: "room_1", ID: "rmp_1", Kind: core.RoomPostPerson, Author: "rmm_alice",
		Text: "@planner go", RequestID: "rrq_1", Woke: []core.RoomWake{{Member: "rmm_planner", Reason: core.RoomWakeMention}}, CreatedAt: now},
		request, []core.RoomTurn{turn})
	if err != nil || post.Seq != 1 || len(stored) != 1 || stored[0].CauseSeq != 1 {
		t.Fatalf("append = %+v, %+v, %v", post, stored, err)
	}
	// A second wake while the first is pending stores no second turn.
	turn.ID = "rmt_2"
	post, stored, err = st.AppendRoomPost(ctx, core.RoomPost{RoomID: "room_1", ID: "rmp_2", Kind: core.RoomPostPerson, Text: "again", CreatedAt: now},
		nil, []core.RoomTurn{turn})
	if err != nil || post.Seq != 2 || len(stored) != 0 {
		t.Fatalf("coalesced append = %+v, %+v, %v", post, stored, err)
	}
	got, err := st.GetRoomRequest(ctx, "rrq_1")
	if err != nil || got == nil || got.Turns != 1 || got.Seq != 1 {
		t.Fatalf("request = %+v, %v", got, err)
	}
	posts, err := st.ListRoomPosts(ctx, "room_1", 0, 0, 0)
	if err != nil || len(posts) != 2 || posts[0].Woke[0].Member != "rmm_planner" {
		t.Fatalf("posts = %+v, %v", posts, err)
	}
	// A turn moves on only from the state it is still in.
	pending, err := st.ListPendingRoomTurns(ctx, 10)
	if err != nil || len(pending) != 1 {
		t.Fatalf("pending = %+v, %v", pending, err)
	}
	delivered := pending[0]
	at := now.Add(time.Minute)
	delivered.State, delivered.DeliveredAt, delivered.ThroughSeq = core.RoomTurnDelivered, &at, 2
	if ok, err := st.UpdateRoomTurn(ctx, delivered, core.RoomTurnPending); err != nil || !ok {
		t.Fatalf("deliver = %v, %v", ok, err)
	}
	if ok, err := st.UpdateRoomTurn(ctx, delivered, core.RoomTurnPending); err != nil || ok {
		t.Fatalf("a second delivery from pending = %v, %v", ok, err)
	}
	if n, err := st.CountRoomTurnsDelivered(ctx, "room_1", now); err != nil || n != 1 {
		t.Fatalf("delivered since = %d, %v", n, err)
	}
	if n, err := st.CountRoomTurnsDelivered(ctx, "room_1", at.Add(time.Second)); err != nil || n != 0 {
		t.Fatalf("delivered after = %d, %v", n, err)
	}
	if err := st.SetRoomMemberSeen(ctx, "rmm_planner", 2); err != nil {
		t.Fatal(err)
	}
	if err := st.SetRoomMemberSeen(ctx, "rmm_planner", 1); err != nil {
		t.Fatal(err)
	}
	members, err := st.ListRoomMembers(ctx, "room_1")
	if err != nil || len(members) != 2 || members[1].SeenSeq != 2 || members[1].Role != "plans" {
		t.Fatalf("members = %+v, %v", members, err)
	}
	if posted, err := st.RoomTurnPosted(ctx, "rmt_1", "x"); err != nil || posted {
		t.Fatalf("posted = %v, %v", posted, err)
	}
	// Pause once, extend, end a request once.
	if newly, err := st.PauseRoom(ctx, "room_1", "hourly_turns", at); err != nil || !newly {
		t.Fatalf("pause = %v, %v", newly, err)
	}
	if newly, err := st.PauseRoom(ctx, "room_1", "hourly_turns", at); err != nil || newly {
		t.Fatalf("second pause = %v, %v", newly, err)
	}
	if err := st.ExtendRoom(ctx, "room_1", at); err != nil {
		t.Fatal(err)
	}
	if got, err := st.GetRoom(ctx, "room_1"); err != nil || got.PausedAt != nil || got.BudgetFrom == nil || got.LastSeq != 2 {
		t.Fatalf("room = %+v, %v", got, err)
	}
	if newly, err := st.EndRoomRequest(ctx, "rrq_1", core.RoomRequestStopped, "person:alice", at); err != nil || !newly {
		t.Fatalf("end = %v, %v", newly, err)
	}
	if newly, err := st.EndRoomRequest(ctx, "rrq_1", core.RoomRequestTurns, "", at); err != nil || newly {
		t.Fatalf("second end = %v, %v", newly, err)
	}
	if err := st.AddRoomDecision(ctx, core.RoomDecision{ID: "rmd_1", RoomID: "room_1", Text: "ship", ByAddress: "person:alice", CreatedAt: at}); err != nil {
		t.Fatal(err)
	}
	if err := st.MarkRoomDecisionsDigested(ctx, []string{"rmd_1"}, at); err != nil {
		t.Fatal(err)
	}
	if open, err := st.ListRoomDecisions(ctx, "", true); err != nil || len(open) != 0 {
		t.Fatalf("undigested = %+v, %v", open, err)
	}
}

// exerciseRoomRemoteStore checks the member hub's records: an invitation
// sent again keeps its id, and a turn that arrives twice is kept once.
func exerciseRoomRemoteStore(t *testing.T, st *Store) {
	t.Helper()
	ctx := context.Background()
	now := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	remote := core.RoomRemote{ID: "rmr_1", HostHub: "hxaaaaaaaaaaaaaaaa", RoomID: "room_9", RoomName: "Release", CardID: "card_1",
		Handle: "reviewer", AgentAddress: "agent:rev1", InviterCard: "agent:planner@hxaaaaaaaaaaaaaaaa", Grant: core.GrantAsk,
		State: core.RoomRemoteInvited, CreatedAt: now, UpdatedAt: now}
	if err := st.SaveRoomRemote(ctx, remote); err != nil {
		t.Fatal(err)
	}
	again := remote
	again.ID, again.RoomName, again.UpdatedAt = "rmr_2", "Release 4.2", now.Add(time.Minute)
	if err := st.SaveRoomRemote(ctx, again); err != nil {
		t.Fatal(err)
	}
	found, err := st.FindRoomRemote(ctx, remote.HostHub, remote.RoomID, remote.Handle)
	if err != nil || found == nil || found.ID != "rmr_1" || found.RoomName != "Release 4.2" {
		t.Fatalf("found = %+v, %v", found, err)
	}
	if err := st.SetRoomRemoteState(ctx, "rmr_1", core.RoomRemoteJoined, core.GrantDelegate, now); err != nil {
		t.Fatal(err)
	}
	turn := core.RoomRemoteTurn{TurnID: "rmt_1", RemoteID: "rmr_1", RequestID: "rrq_1", Text: "first", ReceivedAt: now}
	if err := st.SaveRoomRemoteTurn(ctx, turn); err != nil {
		t.Fatal(err)
	}
	turn.Text = "second copy"
	if err := st.SaveRoomRemoteTurn(ctx, turn); err != nil {
		t.Fatal(err)
	}
	if err := st.MarkRoomRemoteTurnDelivered(ctx, "rmt_1", now); err != nil {
		t.Fatal(err)
	}
	if err := st.MarkRoomRemoteTurnReplied(ctx, "rmt_1", "done", now); err != nil {
		t.Fatal(err)
	}
	if err := st.StopRoomRemoteTurns(ctx, "rmr_1", "rrq_1", now); err != nil {
		t.Fatal(err)
	}
	turns, err := st.ListRoomRemoteTurns(ctx, "rmr_1", 10)
	if err != nil || len(turns) != 1 || turns[0].Text != "first" || turns[0].DeliveredAt == nil || turns[0].Reply != "done" || turns[0].StoppedAt == nil {
		t.Fatalf("turns = %+v, %v", turns, err)
	}
	all, err := st.ListRoomRemotes(ctx)
	if err != nil || len(all) != 1 || all[0].State != core.RoomRemoteJoined || all[0].Grant != core.GrantDelegate {
		t.Fatalf("remotes = %+v, %v", all, err)
	}
}
