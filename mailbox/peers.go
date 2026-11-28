package mailbox

import (
	"context"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/wangning19940904/AgentMux/core"
)

// Mail between hubs of the Agent Network (docs/architecture/agent-network.md
// §5.4). A party on another hub is agent:<handle>@<hub id>. A hub sends mail
// for such an address to that hub, and a node sends it up its link as it
// does for any other machine.

// Peers is what a hub asks of the other hubs it has contacts with.
type Peers interface {
	// Known reports whether the machine part of an address is a peer hub.
	Known(hubID string) bool
	// Send carries a message to a peer hub. A Refusal is final.
	Send(ctx context.Context, hubID string, message core.MailMessage) error
}

// SetPeers gives a hub its peer hubs.
func (s *Service) SetPeers(peers Peers) {
	s.mu.Lock()
	s.peers = peers
	s.mu.Unlock()
}

func (s *Service) peerHubs() Peers {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.peers
}

// knownPeer reports whether a hub id names a peer this hub sends mail to.
func (s *Service) knownPeer(hubID string) bool {
	peers := s.peerHubs()
	return peers != nil && core.IsHubID(hubID) && peers.Known(hubID)
}

// AcceptFromPeer takes a message a peer hub sent. The peer has rewritten
// nothing local: the network layer already turned the recipient's handle
// into the local address behind its card, and the sender is
// agent:<handle>@<hub id>. The message is checked like any other and then
// routed to its recipient.
func (s *Service) AcceptFromPeer(ctx context.Context, hubID string, message core.MailMessage) error {
	from, ok := core.ParseMailAddress(message.From)
	if !ok || from.Machine != hubID || !core.IsHubID(hubID) {
		return Refuse("a hub sends messages only for its own parties")
	}
	to, ok := core.ParseMailAddress(message.To)
	if !ok || core.IsHubID(to.Machine) || to.Machine == core.MailHub {
		return Refuse("%q is not a party of this hub", message.To)
	}
	if strings.TrimSpace(message.ID) == "" || strings.TrimSpace(message.Text) == "" {
		return Refuse("a message needs an id and text")
	}
	if existing, err := s.store.GetMailMessage(ctx, message.ID); err != nil {
		return err
	} else if existing != nil {
		return nil
	}
	sender, known, err := s.party(ctx, from.String())
	if err != nil {
		return err
	}
	if !known {
		// Without an accepted contact the hub does not list the party; its
		// owner is then one no local party shares.
		sender = core.MailParty{Address: from.String(), Kind: from.Kind, Name: firstNonEmpty(message.FromName, from.ID),
			Owner: "hub:" + hubID + "/", Machine: hubID}
	}
	recipient, known, err := s.party(ctx, to.String())
	if err != nil {
		return err
	}
	if !known {
		return Refuse("there is no %s to write to", describeAddress(to))
	}
	message.From, message.To = from.String(), to.String()
	if err := s.check(ctx, sender, recipient, &message); err != nil {
		return err
	}
	message.FromName, message.ToName = sender.Name, recipient.Name
	message.DeliveredAt, message.ReadAt, message.FailedAt, message.Attempts, message.Error = nil, nil, nil, 0, ""
	if message.CreatedAt.IsZero() || message.CreatedAt.After(s.now().Add(time.Minute)) {
		message.CreatedAt = s.now().UTC()
	}
	if utf8.RuneCountInString(message.Text) > MaxMessageRunes {
		message.Text = string([]rune(message.Text)[:MaxMessageRunes])
	}
	if _, err := s.store.InsertMailMessage(ctx, message); err != nil {
		return err
	}
	return s.attempt(ctx, message)
}
