package superagent

import (
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/wangning19940904/AgentMux/core"
)

type roomReply struct {
	from string
	turn core.MailRoomTurn
	text string
}

// roomMailStub is a mailbox that also takes replies to room turns.
type roomMailStub struct {
	mailStub
	roomMu  sync.Mutex
	replies []roomReply
}

func (m *roomMailStub) ReplyToRoom(_ context.Context, from string, turn core.MailRoomTurn, text string) error {
	m.roomMu.Lock()
	defer m.roomMu.Unlock()
	m.replies = append(m.replies, roomReply{from, turn, text})
	return nil
}

func (m *roomMailStub) roomReplies() []roomReply {
	m.roomMu.Lock()
	defer m.roomMu.Unlock()
	return append([]roomReply(nil), m.replies...)
}

func roomTurnMessage(agentID, turnID string) core.MailMessage {
	return core.MailMessage{
		ID: "mail_" + turnID, From: "person:alice", FromName: "Alice", To: "agent:" + agentID, Kind: core.MailKindRoom, Thread: "room:room_1",
		Text: "ROOM \"Release\" (room_1)\nYou are @planner.\n[#2] @alice (person, Alice) wrote:\n> @planner is the build green?",
		Room: &core.MailRoomTurn{RoomID: "room_1", TurnID: turnID, RoomName: "Release"},
	}
}

func TestARoomTurnIsOneEventAndTheReplyGoesBackToTheRoom(t *testing.T) {
	h := newHarness(t)
	box := &roomMailStub{}
	h.service.SetMailbox(box)
	h.router.answer = func(core.InvocationRequest) (string, error) { return "Green. @builder can ship it.", nil }
	ctx := context.Background()
	message := roomTurnMessage(h.agent.ID, "rmt_1")
	// A hub that restarted mid-delivery sends the same turn again; the
	// agent is woken once.
	for range 2 {
		if err := h.service.ReceiveMail(ctx, h.agent.ID, message); err != nil {
			t.Fatal(err)
		}
	}
	h.settle()
	if len(h.router.prompts) != 1 {
		t.Fatalf("the router was asked %d times", len(h.router.prompts))
	}
	if !strings.Contains(h.router.prompts[0], "@planner is the build green?") {
		t.Fatalf("prompt = %s", h.router.prompts[0])
	}
	replies := box.roomReplies()
	if len(replies) != 1 || replies[0].turn.TurnID != "rmt_1" || replies[0].from != "agent:"+h.agent.ID || replies[0].text != "Green. @builder can ship it." {
		t.Fatalf("room replies = %+v", replies)
	}
	if sent := box.all(); len(sent) != 0 {
		t.Fatalf("a room reply went out as a direct message: %+v", sent)
	}
	if got := h.disposition(0); got.ThreadKey != "room:room_1" || got.DedupeKey != "room:rmt_1" {
		t.Fatalf("trigger = %+v", got)
	}

	// The next turn in the room continues the same conversation; an empty
	// answer says nothing.
	h.router.answer = func(core.InvocationRequest) (string, error) { return "", nil }
	if err := h.service.ReceiveMail(ctx, h.agent.ID, roomTurnMessage(h.agent.ID, "rmt_2")); err != nil {
		t.Fatal(err)
	}
	h.settle()
	if len(box.roomReplies()) != 1 {
		t.Fatalf("an empty answer was posted: %+v", box.roomReplies())
	}
	if got := h.disposition(1); got.ThreadKey != "room:room_1" || routerConversationID(got) != routerConversationID(h.disposition(0)) {
		t.Fatalf("the second turn's thread = %q", got.ThreadKey)
	}
}
