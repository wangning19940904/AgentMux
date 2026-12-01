package mailbox

import (
	"context"
	"strings"

	"github.com/google/uuid"

	"github.com/wangning19940904/AgentMux/core"
)

// How a room turn travels (docs/architecture/agent-rooms.md §9.1). The hub
// that orders a room hands a turn to an agent as a mail event (room_turn.go),
// down the link when the agent runs on a linked machine. The agent's reply
// comes back with the turn: straight to the rooms on the hub, or up the
// link from a linked machine, which keeps no room state.

// ReplyToRoom carries an agent's reply to a room turn. from is the agent's
// address as this machine sees it.
func (s *Service) ReplyToRoom(ctx context.Context, from string, turn core.MailRoomTurn, text string) error {
	if turn.TurnID == "" {
		return Refuse("a room reply needs its turn")
	}
	if rooms := s.roomService(); rooms != nil {
		// A machine that joined a hub may hold rooms of its own; a turn it
		// does not know came from the hub.
		if local, err := rooms.store.GetRoomTurn(ctx, turn.TurnID); err != nil {
			return err
		} else if local != nil {
			return rooms.AcceptReply(ctx, from, turn.TurnID, text)
		}
		// A turn this hub's agent got from a room on another hub.
		if handled, err := rooms.replyRemote(ctx, from, turn.TurnID, text); handled {
			return err
		}
	}
	_, _, hub, _ := s.collaborators()
	if hub == nil || !hub.Joined() {
		return Refuse("there are no rooms on this machine")
	}
	if strings.TrimSpace(text) == "" {
		// The hub learns nothing from an empty reply; the turn simply ends.
		return nil
	}
	return hub.Send(ctx, core.MailMessage{
		ID: "mail_" + uuid.NewString(), From: from, To: "room:" + turn.RoomID, Text: text,
		CreatedAt: s.now().UTC(), Kind: core.MailKindRoom, Room: &turn,
	})
}

// acceptRoomReply takes a room reply a linked machine sent up its link; from
// is the agent's address as the hub sees it.
func (s *Service) acceptRoomReply(ctx context.Context, from string, message core.MailMessage) error {
	if s.roomService() == nil {
		return Refuse("there are no rooms on this hub")
	}
	return s.ReplyToRoom(ctx, from, *message.Room, message.Text)
}
