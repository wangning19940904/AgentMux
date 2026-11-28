package network

import (
	"context"

	"github.com/wangning19940904/AgentMux/core"
)

// CardBook is what the rest of the Agent Network reads cards through. The
// card service implements it; the directory client and the mailbox's policy
// use it and are tested against a fake, so the parts can be built apart.
//
// A lookup that finds nothing returns (nil, nil).
type CardBook interface {
	// LocalCard returns one of this hub's cards by id.
	LocalCard(ctx context.Context, id string) (*core.Card, error)
	// LocalCardByHandle returns the card other hubs address as
	// agent:<handle>@<this hub>.
	LocalCardByHandle(ctx context.Context, handle string) (*core.Card, error)
	// LocalCardBySubject returns the card published for a local mail
	// address, written the way this hub sees addresses.
	LocalCardBySubject(ctx context.Context, address string) (*core.Card, error)
	// ListLocalCards returns every card of this hub.
	ListLocalCards(ctx context.Context) ([]core.Card, error)
	// Document returns a card as it is shared, signed by this hub now.
	Document(ctx context.Context, card core.Card) (core.CardDocument, error)

	// RemoteCard returns another hub's card by the id this hub gave it.
	RemoteCard(ctx context.Context, id string) (*core.RemoteCard, error)
	// RemoteCardByAddress returns another hub's card by hub id and handle.
	RemoteCardByAddress(ctx context.Context, hubID, handle string) (*core.RemoteCard, error)
	// SaveRemoteCard verifies a card document and keeps it, replacing an
	// older version of the same card. A document that does not verify is
	// refused and nothing is kept.
	SaveRemoteCard(ctx context.Context, document core.CardDocument, source, importedBy string) (*core.RemoteCard, error)
}
