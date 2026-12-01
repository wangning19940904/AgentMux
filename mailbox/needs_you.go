package mailbox

import (
	"context"
	"errors"
	"fmt"

	"github.com/wangning19940904/AgentMux/core"
)

// NeedsYou lists what in the Agent Network waits on the viewer: threads with
// another owner's party that paused and that the viewer may extend, and
// contact requests waiting for a side the viewer owns. It reads the threads
// and contacts as they are kept.
func (s *Service) NeedsYou(ctx context.Context, viewer Viewer) ([]core.NeedsYouItem, error) {
	out := []core.NeedsYouItem{}
	threads, err := s.Threads(ctx, viewer)
	switch {
	case errors.Is(err, ErrNoPolicy):
	case err != nil:
		return nil, err
	}
	for _, thread := range threads {
		if !thread.Paused || !thread.CanExtend || thread.PausedAt == nil {
			continue
		}
		out = append(out, core.NeedsYouItem{
			Kind: core.NeedsYouPausedThread, ID: thread.ID, Action: "extend",
			Title:   fmt.Sprintf("Conversation between %s and %s paused", thread.AName, thread.BName),
			Detail:  fmt.Sprintf("It paused after %d messages between agents of different owners; extending it allows more.", thread.Turns),
			Waiting: thread.AName + ", " + thread.BName, Since: *thread.PausedAt,
		})
	}
	contacts, err := s.Contacts(ctx, viewer)
	if err != nil {
		return nil, err
	}
	for _, contact := range contacts {
		if contact.Status != core.MailContactPending || contact.WaitingFor == "" {
			continue
		}
		side, known, err := s.party(ctx, contact.WaitingFor)
		if err != nil {
			return nil, err
		}
		if !known || !viewer.controls(side) {
			continue
		}
		other := contact.AName
		if contact.WaitingFor == contact.A {
			other = contact.BName
		}
		requester := contact.RequestedBy
		if party, ok, err := s.party(ctx, contact.RequestedBy); err == nil && ok {
			requester = party.Name
		}
		out = append(out, core.NeedsYouItem{
			Kind: core.NeedsYouContactRequest, ID: contact.ID, Action: "accept",
			Title:   fmt.Sprintf("%s asks to write to %s", other, side.Name),
			Waiting: requester, Since: contact.CreatedAt,
		})
	}
	return out, nil
}
