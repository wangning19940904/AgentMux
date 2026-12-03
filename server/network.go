package server

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/wangning19940904/AgentMux/core"
	"github.com/wangning19940904/AgentMux/network"
)

// The Agent Network (docs/architecture/agent-network.md). This file holds
// what its parts share on a server: the hub's identity, and the mux of the
// network listener. Peering, cards, policy and the directory live in their
// own network_*.go files and register on these.

// networkState is the Agent Network's shared state. Its zero value is ready.
type networkState struct {
	mu       sync.Mutex
	identity *network.Identity
	mux      *http.ServeMux
	cards    network.CardBook
	// The card and peering services (network_cards.go, network_peers.go)
	// and where the network listener listens, empty while it is off.
	cardService   *network.Cards
	peering       *network.Peering
	a2a           *network.A2A
	listenAddress string
	// The listener the server runs: listenStop closes it, runCtx is what it
	// runs under, and listenError says why the address the Console set could
	// not be opened. switchMu keeps two changes of address from crossing.
	switchMu    sync.Mutex
	listenStop  func()
	listenError string
	runCtx      context.Context
}

var errNetworkNeedsStore = errors.New("the Agent Network needs a database")

// NetworkIdentity returns this hub's identity, creating it the first time
// the network is used here. The record carries the hub's name and addresses.
func (s *Server) NetworkIdentity(ctx context.Context) (*network.Identity, *core.HubIdentityRecord, error) {
	if s.st == nil {
		return nil, nil, errNetworkNeedsStore
	}
	record, err := s.st.GetNetworkIdentity(ctx)
	if err != nil {
		return nil, nil, err
	}
	s.net.mu.Lock()
	defer s.net.mu.Unlock()
	if record == nil {
		fresh, err := network.GenerateIdentity()
		if err != nil {
			return nil, nil, err
		}
		if record, err = s.st.CreateNetworkIdentity(ctx, fresh.Stored()); err != nil {
			return nil, nil, err
		}
		if record == nil {
			return nil, nil, errors.New("the hub's identity could not be stored")
		}
	}
	if s.net.identity == nil || s.net.identity.HubID != record.HubID {
		identity, err := network.LoadIdentity(*record)
		if err != nil {
			return nil, nil, err
		}
		s.net.identity = identity
	}
	return s.net.identity, record, nil
}

// NetworkDescriptor is how this hub describes itself to other hubs now.
func (s *Server) NetworkDescriptor(ctx context.Context) (core.HubDescriptor, error) {
	identity, record, err := s.NetworkIdentity(ctx)
	if err != nil {
		return core.HubDescriptor{}, err
	}
	endpoints := record.Endpoints
	if len(s.cfg.Network.Endpoints) > 0 {
		endpoints = s.cfg.Network.Endpoints
	}
	// A hub that receives through a relay gives its relay address after its
	// own, which senders try first.
	if client := s.netDirectories.relayClient; client != nil {
		if relayed := client.Endpoint(ctx, identity.HubID); relayed != "" && !slices.Contains(endpoints, relayed) {
			endpoints = append(slices.Clone(endpoints), relayed)
		}
	}
	return identity.Descriptor(record.Name, endpoints, time.Now()), nil
}

// NetworkMux is the mux of the network listener. It serves /network/v1/…
// and nothing else: the management API is never registered on it, and no
// handler on it accepts the bridge token. Every handler authenticates its
// caller by signature.
func (s *Server) NetworkMux() *http.ServeMux {
	s.net.mu.Lock()
	defer s.net.mu.Unlock()
	if s.net.mux == nil {
		s.net.mux = http.NewServeMux()
	}
	return s.net.mux
}

// SetNetworkCards hands the server the card service once it is set up.
func (s *Server) SetNetworkCards(cards network.CardBook) {
	s.net.mu.Lock()
	s.net.cards = cards
	s.net.mu.Unlock()
}

// NetworkCards returns the card service, or nil while the network has none:
// callers treat nil as "no cards are published".
func (s *Server) NetworkCards() network.CardBook {
	s.net.mu.Lock()
	defer s.net.mu.Unlock()
	return s.net.cards
}
