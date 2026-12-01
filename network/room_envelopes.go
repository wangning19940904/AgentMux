package network

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/wangning19940904/AgentMux/core"
)

// Room envelopes (docs/architecture/agent-rooms.md §9.2). Peering carries
// them like any envelope, sealed and signed, between hubs with an accepted
// contact; the rooms, which live in the mailbox, decide what they mean.

// RoomEnvelopes is what takes a room envelope from another hub. An error
// that is a mail refusal or a Problem refuses the envelope for good; any
// other error asks the sender to try again.
type RoomEnvelopes interface {
	TakeRoomEnvelope(ctx context.Context, fromHub, kind string, body json.RawMessage) error
}

// SetRooms connects the rooms that take room envelopes.
func (p *Peering) SetRooms(rooms RoomEnvelopes) {
	p.mu.Lock()
	p.rooms = rooms
	p.mu.Unlock()
}

func (p *Peering) roomHandler() RoomEnvelopes {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.rooms
}

func (p *Peering) takeRoomEnvelope(ctx context.Context, fromHub, kind string, raw []byte) error {
	rooms := p.roomHandler()
	if rooms == nil {
		return errors.New("rooms are not running on this hub")
	}
	return rooms.TakeRoomEnvelope(ctx, fromHub, kind, raw)
}

// acceptedPeer is a peer this hub may send room envelopes to.
func (p *Peering) acceptedPeer(ctx context.Context, hubID string) (*core.Peer, error) {
	peer, err := p.store.GetNetworkPeer(ctx, hubID)
	if err != nil {
		return nil, err
	}
	if peer == nil || peer.Status != core.PeerAccepted || peer.PinnedAt == nil {
		return nil, core.RefuseMail("%s is not a hub this one has a contact with", hubID)
	}
	if peer.NewSignKey != "" || peer.NewBoxKey != "" {
		return nil, fmt.Errorf("%s presented new keys; its owner here must re-pin it", hubLabel(*peer))
	}
	return peer, nil
}

// SendRoom posts a room envelope now and reports how it went: nil when the
// other hub took it, a mail refusal when it refused it for good, and any
// other error when it should be sent again. id names the envelope, so the
// same id sent twice is taken once.
func (p *Peering) SendRoom(ctx context.Context, hubID, kind, id string, body any) error {
	if !core.IsRoomEnvelope(kind) {
		return fmt.Errorf("%q is not a room envelope", kind)
	}
	peer, err := p.acceptedPeer(ctx, hubID)
	if err != nil {
		return err
	}
	return p.deliver(ctx, *peer, id, kind, mustJSON(body))
}

// QueueRoom keeps a room envelope for a peer and tries it now and then
// until it is taken, as a contact answer is.
func (p *Peering) QueueRoom(ctx context.Context, hubID, kind string, body any) error {
	if !core.IsRoomEnvelope(kind) {
		return fmt.Errorf("%q is not a room envelope", kind)
	}
	if _, err := p.acceptedPeer(ctx, hubID); err != nil {
		return err
	}
	return p.enqueue(ctx, hubID, kind, body)
}

// PeerName is a peer's name as it describes itself, or its id.
func (p *Peering) PeerName(ctx context.Context, hubID string) string {
	peer, err := p.store.GetNetworkPeer(ctx, hubID)
	if err != nil || peer == nil || peer.Name == "" {
		return hubID
	}
	return peer.Name
}

// HubID is this hub's id on the network.
func (p *Peering) HubID(ctx context.Context) (string, error) {
	_, hub, err := p.self(ctx)
	return hub.HubID, err
}
