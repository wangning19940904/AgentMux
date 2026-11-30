package server

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/wangning19940904/AgentMux/core"
	"github.com/wangning19940904/AgentMux/network"
)

// The A2A gateway's wiring (network/a2a.go): where callers reach this hub,
// whether an agent has A2A on, the routes an owner manages keys with, and the
// contact methods a card editor can fill in from the agent's own channels.

func (s *Server) newA2AGateway(cards *network.Cards) *network.A2A {
	gateway := network.NewA2A(network.A2AOptions{
		Store: s.st, Cards: cards, Log: s.log,
		Enabled: s.a2aEnabled,
		BaseURL: func(ctx context.Context) string { return s.a2aBase(ctx).url },
	})
	if s.mail != nil {
		gateway.SetMail(s.mail)
	}
	return gateway
}

func (s *Server) a2aGateway() *network.A2A {
	s.net.mu.Lock()
	defer s.net.mu.Unlock()
	return s.net.a2a
}

// a2aEnabled reports whether the agent behind a card has A2A on.
func (s *Server) a2aEnabled(ctx context.Context, card core.Card) bool {
	address, ok := core.ParseMailAddress(card.Subject)
	if !ok || address.Kind != core.MailPartyAgent {
		return false
	}
	agent := s.networkAgent(ctx, address)
	return agent != nil && agent.Enabled && agent.A2A
}

// a2aReach is where A2A callers reach this hub's network listener, or why
// the hub cannot say.
type a2aReach struct {
	url string
	// public is true for an address the hub publishes ([network] endpoints or
	// the Console's), false for this machine's address on its local network.
	public  bool
	problem string
}

// a2aBase is the base URL of the network listener for A2A callers: the hub's
// first published endpoint when it has one, else the listener's address on
// this machine's local network, for callers on that network.
func (s *Server) a2aBase(ctx context.Context) a2aReach {
	if descriptor, err := s.NetworkDescriptor(ctx); err == nil {
		for _, endpoint := range descriptor.Endpoints {
			if endpoint = strings.TrimRight(strings.TrimSpace(endpoint), "/"); endpoint != "" {
				return a2aReach{url: endpoint, public: true}
			}
		}
	}
	s.net.mu.Lock()
	listen := s.net.listenAddress
	s.net.mu.Unlock()
	if listen == "" {
		return a2aReach{problem: "listener_off"}
	}
	host, port, err := net.SplitHostPort(listen)
	if err != nil {
		return a2aReach{problem: "listener_off"}
	}
	ip := net.ParseIP(host)
	switch {
	case ip == nil || ip.IsUnspecified():
		lan := lanAddress()
		if lan == "" {
			return a2aReach{problem: "no_lan_address"}
		}
		host = lan
	case ip.IsLoopback():
		return a2aReach{problem: "loopback_only"}
	}
	return a2aReach{url: "http://" + net.JoinHostPort(host, port)}
}

// lanAddress is this machine's address on its local network: a private IPv4
// address of an interface that is up, preferring wired and Wi-Fi interfaces
// over tunnels and virtual bridges.
func lanAddress() string {
	interfaces, err := net.Interfaces()
	if err != nil {
		return ""
	}
	virtual := []string{"utun", "tun", "tap", "bridge", "docker", "br-", "veth", "vmnet", "vboxnet", "llw", "awdl", "ap", "gif", "stf", "anpi", "zt", "tailscale", "wg"}
	best, bestRank := "", 99
	for _, iface := range interfaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		rank := 0
		if slices.ContainsFunc(virtual, func(prefix string) bool { return strings.HasPrefix(iface.Name, prefix) }) {
			rank = 2
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, addr := range addrs {
			ipNet, ok := addr.(*net.IPNet)
			if !ok {
				continue
			}
			ip := ipNet.IP.To4()
			if ip == nil || ip.IsLoopback() || ip.IsLinkLocalUnicast() {
				continue
			}
			candidate := rank
			if !ip.IsPrivate() {
				candidate++
			}
			if candidate < bestRank {
				best, bestRank = ip.String(), candidate
			}
		}
	}
	return best
}

// networkCardA2A is what the Console shows about a card's A2A address.
type networkCardA2A struct {
	// Enabled is the agent's A2A switch (core.SuperAgent.A2A).
	Enabled bool `json:"enabled"`
	// URL is the A2A address callers use; AgentCardURL is where its Agent
	// Card is. Both are empty while the hub knows no address.
	URL          string `json:"url,omitempty"`
	AgentCardURL string `json:"agent_card_url,omitempty"`
	// Public is false for an address on this machine's local network.
	Public bool `json:"public"`
	// Problem names why there is no address: listener_off, loopback_only or
	// no_lan_address.
	Problem string `json:"problem,omitempty"`
}

func (s *Server) cardA2A(ctx context.Context, card core.Card) *networkCardA2A {
	if card.Kind != core.CardKindAgent || card.Subject == "" {
		return nil
	}
	view := &networkCardA2A{Enabled: s.a2aEnabled(ctx, card)}
	reach := s.a2aBase(ctx)
	view.Public, view.Problem = reach.public, reach.problem
	if view.URL = network.A2AURL(reach.url, card.Handle); view.URL != "" {
		view.AgentCardURL = view.URL + core.A2AAgentCardPath
	}
	return view
}

// handleNetworkCardA2A tells the owner of a card its A2A address and keys.
func (s *Server) handleNetworkCardA2A(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	gateway, card, ok := s.a2aCard(w, r)
	if !ok {
		return
	}
	keys, err := gateway.Keys(r.Context(), card.ID)
	if err != nil {
		writeNetworkError(w, err)
		return
	}
	view := s.cardA2A(r.Context(), *card)
	if view == nil {
		view = &networkCardA2A{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"a2a": view, "keys": keys})
}

func (s *Server) handleNetworkA2AKeyIssue(w http.ResponseWriter, r *http.Request) {
	gateway, card, ok := s.a2aCard(w, r)
	if !ok {
		return
	}
	body, ok := decodeJSON[struct {
		Name  string `json:"name"`
		Grant string `json:"grant"`
	}](w, r)
	if !ok {
		return
	}
	key, secret, err := gateway.IssueKey(r.Context(), *card, body.Name, body.Grant, mailViewer(r).Address)
	if err != nil {
		writeNetworkError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"key": key, "secret": secret})
}

func (s *Server) handleNetworkA2AKeyRevoke(w http.ResponseWriter, r *http.Request) {
	gateway, card, ok := s.a2aCard(w, r)
	if !ok {
		return
	}
	if err := gateway.RevokeKey(r.Context(), *card, r.PathValue("key")); err != nil {
		writeNetworkError(w, err)
		return
	}
	writeOK(w)
}

// a2aCard is the gateway and a card the viewer owns, or writes why not.
func (s *Server) a2aCard(w http.ResponseWriter, r *http.Request) (*network.A2A, *core.Card, bool) {
	cards, _, ok := s.requireNetwork(w)
	if !ok {
		return nil, nil, false
	}
	gateway := s.a2aGateway()
	if gateway == nil {
		serviceUnavailable(w, "the A2A gateway")
		return nil, nil, false
	}
	card, ok := s.ownedCard(w, r, cards)
	if !ok {
		return nil, nil, false
	}
	return gateway, card, true
}

// contactSuggestion is a contact method the agent behind a card already has.
type contactSuggestion struct {
	core.CardContact
	// From names where it came from: the email Source or the channel.
	From string `json:"from"`
}

// subjectSuggestions is what a card editor can fill in for a party: contact
// methods from the agent's own channels, and whether the hub will write an
// A2A address on its card, under which base URL.
type subjectSuggestions struct {
	Contacts []contactSuggestion `json:"contacts"`
	A2A      *subjectA2A         `json:"a2a,omitempty"`
}

type subjectA2A struct {
	Enabled bool   `json:"enabled"`
	Base    string `json:"base,omitempty"`
	Public  bool   `json:"public"`
	Problem string `json:"problem,omitempty"`
}

// handleNetworkContactSuggestions lists the contact methods a card for a
// party could list from what the agent already has: the address of its
// email Sources and the Feishu or Lark bots of its channels.
func (s *Server) handleNetworkContactSuggestions(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !s.requireMailbox(w) {
		return
	}
	subject := strings.TrimSpace(r.URL.Query().Get("subject"))
	controlled, err := s.mail.Controlled(r.Context(), mailViewer(r))
	if err != nil {
		writeNetworkError(w, err)
		return
	}
	if !slices.Contains(controlled, subject) {
		writeErr(w, http.StatusForbidden, "you can see the channels only of yourself or an agent you own")
		return
	}
	address, ok := core.ParseMailAddress(subject)
	if !ok || address.Kind != core.MailPartyAgent {
		writeJSON(w, http.StatusOK, subjectSuggestions{Contacts: []contactSuggestion{}})
		return
	}
	out := subjectSuggestions{Contacts: s.contactSuggestions(r.Context(), address)}
	agent := s.networkAgent(r.Context(), address)
	reach := s.a2aBase(r.Context())
	out.A2A = &subjectA2A{Enabled: agent != nil && agent.Enabled && agent.A2A, Base: reach.url, Public: reach.public, Problem: reach.problem}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) contactSuggestions(ctx context.Context, address core.MailAddress) []contactSuggestion {
	out := []contactSuggestion{}
	agent := s.networkAgent(ctx, address)
	if agent == nil {
		return out
	}
	add := func(kind, value, audience, from string) {
		if value = strings.TrimSpace(value); value == "" {
			return
		}
		for _, existing := range out {
			if existing.Kind == kind && strings.EqualFold(existing.Value, value) {
				return
			}
		}
		out = append(out, contactSuggestion{CardContact: core.CardContact{Kind: kind, Value: value, Audience: audience}, From: from})
	}
	named := map[string]bool{}
	for _, source := range agent.Sources {
		switch source.Kind {
		case core.SuperAgentSourceEmail:
			if !source.Enabled {
				continue
			}
			email := firstNonEmptyString(source.Config["from_address"], source.Config["username"])
			if strings.Contains(email, "@") && !strings.Contains(email, redactedValue) {
				add(core.ContactEmail, email, core.AudienceAgents, firstNonEmptyString(source.Name, "email"))
			}
		case core.SuperAgentSourceFeishuMessage, core.SuperAgentSourceFeishuDoc, core.SuperAgentSourceChannel:
			if id := strings.TrimSpace(source.Config["channel_id"]); id != "" {
				named[id] = true
			}
		}
	}
	for _, channel := range s.agentChannelsAt(ctx, address.Machine) {
		if !channel.Enabled || !(named[channel.ID] || (agent.RouterAgentID != "" && channel.AgentID == agent.RouterAgentID)) {
			continue
		}
		if link := feishuBotLink(channel); link != "" {
			add(core.ContactFeishuBot, link, core.AudiencePeople, firstNonEmptyString(channel.Name, channel.ID))
		}
	}
	return out
}

// redactedValue is how a linked machine reports a secret it does not send.
const redactedValue = "<redacted>"

// agentChannelsAt lists the channels of this machine, or the ones a linked
// machine reported.
func (s *Server) agentChannelsAt(ctx context.Context, machine string) []core.Channel {
	if machine == "" {
		channels, err := s.st.ListChannels(ctx)
		if err != nil {
			return nil
		}
		return channels
	}
	payload, _, ok, err := s.st.DeviceReportedResponse(ctx, machine, "/api/v1/channels")
	var channels []core.Channel
	if err != nil || !ok || json.Unmarshal(payload, &channels) != nil {
		return nil
	}
	return channels
}

// feishuBotLink is the link that opens a chat with a Feishu or Lark bot.
func feishuBotLink(channel core.Channel) string {
	appID := strings.TrimSpace(channel.Config["app_id"])
	if appID == "" || strings.Contains(appID, redactedValue) {
		return ""
	}
	host := ""
	switch channel.Type {
	case "feishu":
		host = "applink.feishu.cn"
	case "lark":
		host = "applink.larksuite.com"
	default:
		return ""
	}
	return "https://" + host + "/client/bot/open?appId=" + url.QueryEscape(appID)
}
