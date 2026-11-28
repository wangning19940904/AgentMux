package mailbox

// The Agent Network's controls (docs/architecture/agent-network.md §6). They
// apply only between parties of different owners, and only when the mailbox
// has a Policy: without one it behaves as it did before the network.
//
// Who may write: a block by either side's owner refuses the pair, and beats
// a contact and an answer to a party that wrote first. Otherwise a contact,
// an answer, or the recipient card's inbound mode admits the sender.
//
// How long: every message between parties of different owners belongs to a
// thread. A thread pauses after ThreadTurns messages between agents until a
// person extends it; a pair of agents may trade QuietBurst messages in
// QuietBurstWindow before a person must write; and one sender may cause
// ContactTurnsPerDay turns at one agent in a day.

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/wangning19940904/AgentMux/core"
	"github.com/wangning19940904/AgentMux/network"
)

const (
	// threadIdleGap is how long a conversation may rest and still go on in
	// the same thread. A message after a longer gap starts a new one, unless
	// it answers the other side or the thread is paused.
	threadIdleGap = time.Hour
	// answerWindow is how long an answer to the other side keeps its thread.
	answerWindow    = giveUpAfter
	threadListLimit = 500
)

// PolicyStore is the part of the store the controls keep their records in.
type PolicyStore interface {
	GetNetworkHubLimits(context.Context) (core.NetworkLimits, error)
	SetNetworkHubLimits(ctx context.Context, limits core.NetworkLimits, by string) error
	GetNetworkCardLimits(ctx context.Context, cardID string) (core.NetworkLimits, error)
	SetNetworkCardLimits(ctx context.Context, cardID string, limits core.NetworkLimits, by string) error
	ListNetworkCardLimits(context.Context) (map[string]core.NetworkLimits, error)
	GetNetworkContactPolicy(ctx context.Context, local, remote string) (*core.NetworkContactPolicy, error)
	SetNetworkContactPolicy(context.Context, core.NetworkContactPolicy) error

	InsertNetworkBlock(context.Context, core.NetworkBlock) (*core.NetworkBlock, error)
	GetNetworkBlock(context.Context, string) (*core.NetworkBlock, error)
	ListNetworkBlocks(context.Context) ([]core.NetworkBlock, error)
	DeleteNetworkBlock(context.Context, string) error

	CreateNetworkThread(context.Context, core.NetworkThread) error
	GetNetworkThread(context.Context, string) (*core.NetworkThread, error)
	LatestNetworkThread(ctx context.Context, a, b string) (*core.NetworkThread, error)
	ListNetworkThreads(ctx context.Context, limit int) ([]core.NetworkThread, error)
	AddNetworkThreadTurn(ctx context.Context, id string, at time.Time) error
	TouchNetworkThread(ctx context.Context, id string, at time.Time) error
	PauseNetworkThread(ctx context.Context, id string, at time.Time) (bool, error)
	ExtendNetworkThread(ctx context.Context, id string, turns int, at time.Time) error
	MarkNetworkPersonWrote(ctx context.Context, address string, at time.Time) error

	AddNetworkDaily(ctx context.Context, from, to, day string, add core.NetworkDaily) error
	GetNetworkDaily(ctx context.Context, from, to, day string) (core.NetworkDaily, error)

	SaveMailOrigin(ctx context.Context, messageID string, origin core.MailOrigin) error
	GetMailOrigin(ctx context.Context, messageID string) (*core.MailOrigin, error)
}

// PolicyOptions holds the controls' collaborators.
type PolicyOptions struct {
	Store PolicyStore
	// Cards returns the card service, or nil while there is none: no card
	// means the default inbound mode, contacts only.
	Cards func() network.CardBook
}

// Policy is the network's controls. The mailbox consults it for parties of
// different owners.
type Policy struct {
	store PolicyStore
	cards func() network.CardBook
}

// NewPolicy makes the controls.
func NewPolicy(options PolicyOptions) *Policy {
	cards := options.Cards
	if cards == nil {
		cards = func() network.CardBook { return nil }
	}
	return &Policy{store: options.Store, cards: cards}
}

// SetPolicy turns the network's controls on.
func (s *Service) SetPolicy(policy *Policy) {
	s.mu.Lock()
	s.policy = policy
	s.mu.Unlock()
}

func (s *Service) currentPolicy() *Policy {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.policy
}

// remoteHub is the hub id of an address on another hub, or "".
func remoteHub(address string) string {
	if parsed, ok := core.ParseMailAddress(address); ok && core.IsHubID(parsed.Machine) {
		return parsed.Machine
	}
	return ""
}

// crossOwner reports whether the controls apply to a pair: its parties have
// different owners, and the sender is not an administrator, whose rules stay
// as they are. A party on another hub never shares an owner with one here.
func crossOwner(from, to core.MailParty) bool {
	if from.Kind == core.MailPartyPerson && from.Admin {
		return false
	}
	return from.Owner != to.Owner || remoteHub(from.Address) != "" || remoteHub(to.Address) != ""
}

// controlledBy reports whether a person owns a party: the person themself,
// an administrator, or someone of the party's owner.
func controlledBy(person, party core.MailParty) bool {
	if person.Kind != core.MailPartyPerson || remoteHub(person.Address) != "" {
		return false
	}
	return person.Admin || person.Address == party.Address || (person.Owner != "" && person.Owner == party.Owner && remoteHub(party.Address) == "")
}

// Why a pair of different owners may write.
const (
	admitRefused = ""
	admitBlocked = "blocked"
	admitContact = "contact"
	admitAnswer  = "answer"
	admitHub     = "hub"
	admitOpen    = "open"
)

// admission decides how a sender of another owner may write to a party.
func (s *Service) admission(ctx context.Context, p *Policy, from, to core.MailParty) (string, error) {
	if block, err := p.blocking(ctx, from, to); err != nil || block != nil {
		return admitBlocked, err
	}
	contact, err := s.store.GetMailContact(ctx, from.Address, to.Address)
	if err != nil {
		return admitRefused, err
	}
	if contact != nil && contact.Status == core.MailContactAccepted {
		return admitContact, nil
	}
	if answered, err := s.store.HasMailFrom(ctx, to.Address, from.Address); err != nil || answered {
		return admitAnswer, err
	}
	switch p.inboundMode(ctx, to) {
	case core.InboundHubAndContacts:
		if remoteHub(from.Address) == "" {
			return admitHub, nil
		}
	case core.InboundOpen:
		if remoteHub(from.Address) == "" || p.remoteCard(ctx, from.Address) != nil {
			return admitOpen, nil
		}
	}
	return admitRefused, nil
}

// policyAllowed is allowed for parties of different owners. decided is
// false when there is no policy or the pair has one owner, and the
// mailbox's own rules apply.
func (s *Service) policyAllowed(ctx context.Context, from, to core.MailParty) (allowed, decided bool, err error) {
	p := s.currentPolicy()
	if p == nil || !crossOwner(from, to) {
		return false, false, nil
	}
	how, err := s.admission(ctx, p, from, to)
	return how != admitRefused && how != admitBlocked, true, err
}

// policyBlocks refuses a pair that a block covers, saying so.
func (s *Service) policyBlocks(ctx context.Context, from, to core.MailParty) error {
	p := s.currentPolicy()
	if p == nil || !crossOwner(from, to) {
		return nil
	}
	block, err := p.blocking(ctx, from, to)
	if err != nil || block == nil {
		return err
	}
	return Refuse("%s cannot write to %s: a block covers %s; its owner can lift it under Network, Contacts", from.Name, to.Name, block.Value)
}

// pairLimit is how many messages two agents may trade in an hour.
func (s *Service) pairLimit(ctx context.Context, from, to core.MailParty) (int, error) {
	p := s.currentPolicy()
	if p == nil {
		return agentExchangeLimit, nil
	}
	limits, err := p.limits(ctx, from, to)
	return limits.PairPerHour, err
}

// threadFor is the thread of a new message: the one it was given, the
// pair's thread when it is recent, answers the other side, is paused or was
// just extended, or a new one. Without a policy a message keeps what it has.
func (s *Service) threadFor(ctx context.Context, message core.MailMessage) string {
	p := s.currentPolicy()
	if p == nil || message.Thread != "" {
		return message.Thread
	}
	if last, err := s.store.ListMailConversation(ctx, message.From, message.To, 1); err == nil && len(last) == 1 && last[0].Thread != "" {
		gap := message.CreatedAt.Sub(last[0].CreatedAt)
		if gap < threadIdleGap || (last[0].From == message.To && gap < answerWindow) {
			return last[0].Thread
		}
		// A paused thread stays until a person extends it, and one a person
		// just extended goes on.
		thread, err := p.store.GetNetworkThread(ctx, last[0].Thread)
		if err == nil && thread != nil && (thread.PausedAt != nil || (thread.PersonAt != nil && message.CreatedAt.Sub(*thread.PersonAt) < threadIdleGap)) {
			return thread.ID
		}
	}
	return newThreadID()
}

func newThreadID() string { return "th_" + uuid.NewString() }

// policyAdmits applies the limits to a message the parties may exchange,
// gives it a thread, counts it, and marks a message from another owner with
// its origin. A limit that stops a message says what a person can do.
func (s *Service) policyAdmits(ctx context.Context, from, to core.MailParty, message *core.MailMessage) error {
	p := s.currentPolicy()
	if p == nil || message == nil {
		return nil
	}
	message.Origin = nil
	now := s.now().UTC()
	if from.Kind == core.MailPartyPerson && to.Kind == core.MailPartyAgent && controlledBy(from, to) {
		// A person who owns the agent looked in: its quiet bursts start over.
		return p.store.MarkNetworkPersonWrote(ctx, to.Address, now)
	}
	if !crossOwner(from, to) {
		return nil
	}
	thread, err := s.policyThread(ctx, p, from, to, message, now)
	if err != nil {
		return err
	}
	limits, err := p.limits(ctx, from, to)
	if err != nil {
		return err
	}
	betweenAgents := from.Kind == core.MailPartyAgent && to.Kind == core.MailPartyAgent
	if betweenAgents {
		if thread.PausedAt != nil {
			return s.pausedRefusal(from, to, thread)
		}
		if thread.Turns >= limits.ThreadTurns+thread.ExtraTurns {
			newly, err := p.store.PauseNetworkThread(ctx, thread.ID, now)
			if err != nil {
				return err
			}
			if newly {
				turns := thread.Turns
				s.tellOwners(ctx, from, to, func(other core.MailParty) string {
					return fmt.Sprintf("My conversation with %s paused after %d messages between agents of different owners. Extend it under Network, Messages to let it go on.", other.Name, turns)
				})
			}
			return s.pausedRefusal(from, to, thread)
		}
		since := now.Add(-core.QuietBurstWindow)
		if thread.PersonAt != nil && thread.PersonAt.After(since) {
			since = *thread.PersonAt
		}
		count, err := s.store.CountMailSince(ctx, from.Address, to.Address, since)
		if err != nil {
			return err
		}
		if count >= limits.QuietBurst {
			return Refuse("%s and %s have traded %d messages with no person writing; someone who owns either side should write in the conversation before it goes on", from.Name, to.Name, count)
		}
	}
	day := now.Format(time.DateOnly)
	daily, err := p.store.GetNetworkDaily(ctx, from.Address, to.Address, day)
	if err != nil {
		return err
	}
	how, err := s.admission(ctx, p, from, to)
	if err != nil {
		return err
	}
	if how == admitOpen && daily.Messages >= limits.StrangerMessagesPerDay {
		return Refuse("%s may send %s only %d messages a day without being a contact; ask for a contact to write more", from.Name, to.Name, limits.StrangerMessagesPerDay)
	}
	turn := to.Kind == core.MailPartyAgent
	if turn && daily.Turns >= limits.ContactTurnsPerDay {
		return Refuse("%s has reached the %d messages a day it may send %s; it can write again tomorrow, or %s's owner can raise the contact's limit", from.Name, limits.ContactTurnsPerDay, to.Name, to.Name)
	}
	add := core.NetworkDaily{Messages: 1}
	if turn {
		add.Turns = 1
	}
	if err := p.store.AddNetworkDaily(ctx, from.Address, to.Address, day, add); err != nil {
		return err
	}
	if betweenAgents {
		err = p.store.AddNetworkThreadTurn(ctx, thread.ID, now)
	} else {
		err = p.store.TouchNetworkThread(ctx, thread.ID, now)
	}
	if err != nil {
		return err
	}
	if !turn || remoteHub(to.Address) != "" {
		return nil
	}
	origin, err := s.origin(ctx, p, from, to)
	if err != nil {
		return err
	}
	if err := p.store.SaveMailOrigin(ctx, message.ID, origin); err != nil {
		return err
	}
	message.Origin = &origin
	return nil
}

// policyThread finds or opens the thread state of a message. A thread is one
// pair's: a message naming another pair's thread is refused. While the
// pair's latest thread is paused, a message cannot start a fresh one.
func (s *Service) policyThread(ctx context.Context, p *Policy, from, to core.MailParty, message *core.MailMessage, now time.Time) (core.NetworkThread, error) {
	if message.Thread == "" {
		message.Thread = s.threadFor(ctx, *message)
	}
	thread, err := p.store.GetNetworkThread(ctx, message.Thread)
	if err != nil {
		return core.NetworkThread{}, err
	}
	if thread != nil {
		if core.MailPair(thread.A, thread.B) != core.MailPair(from.Address, to.Address) {
			return core.NetworkThread{}, Refuse("thread %s belongs to another conversation", message.Thread)
		}
		return *thread, nil
	}
	if latest, err := p.store.LatestNetworkThread(ctx, from.Address, to.Address); err != nil {
		return core.NetworkThread{}, err
	} else if latest != nil && latest.PausedAt != nil && from.Kind == core.MailPartyAgent && to.Kind == core.MailPartyAgent {
		message.Thread = latest.ID
		return *latest, nil
	}
	fresh := core.NetworkThread{ID: message.Thread, A: from.Address, B: to.Address, LastAt: now, CreatedAt: now}
	if err := p.store.CreateNetworkThread(ctx, fresh); err != nil {
		return core.NetworkThread{}, err
	}
	stored, err := p.store.GetNetworkThread(ctx, fresh.ID)
	if err != nil || stored == nil {
		return fresh, err
	}
	return *stored, nil
}

func (s *Service) pausedRefusal(from, to core.MailParty, thread core.NetworkThread) error {
	return Refuse("the conversation between %s and %s is paused after %d messages between agents of different owners; someone who owns either side can extend thread %s under Network, Messages",
		from.Name, to.Name, thread.Turns, thread.ID)
}

// tellOwners tells the owners of the local sides of a pair something, as a
// message from their own agent. text says it about the other side.
func (s *Service) tellOwners(ctx context.Context, from, to core.MailParty, text func(other core.MailParty) string) {
	_, _, _, notify := s.collaborators()
	for _, pair := range [][2]core.MailParty{{from, to}, {to, from}} {
		side, other := pair[0], pair[1]
		if side.Kind != core.MailPartyAgent || remoteHub(side.Address) != "" {
			continue
		}
		owners, err := s.ownersOf(ctx, side)
		if err != nil {
			s.log.Warn("mailbox: find the owners of a paused conversation", "agent", side.Address, "err", err)
			continue
		}
		for _, owner := range owners {
			now := s.now().UTC()
			message := core.MailMessage{
				ID: "mail_" + uuid.NewString(), From: side.Address, FromName: side.Name, To: owner.Address, ToName: owner.Name,
				Text: text(other), CreatedAt: now, DeliveredAt: &now, Kind: core.MailKindNotify,
			}
			if _, err := s.store.InsertMailMessage(ctx, message); err != nil {
				s.log.Warn("mailbox: tell an owner a conversation paused", "owner", owner.Address, "err", err)
				continue
			}
			if address, ok := core.ParseMailAddress(owner.Address); ok && address.Local() && notify != nil {
				notify(ctx, address.ID, message)
			}
		}
	}
}

// ownersOf lists the people of this machine who own a party.
func (s *Service) ownersOf(ctx context.Context, party core.MailParty) ([]core.MailParty, error) {
	parties, err := s.parties(ctx)
	if err != nil {
		return nil, err
	}
	var out []core.MailParty
	for _, candidate := range parties {
		if candidate.Kind != core.MailPartyPerson {
			continue
		}
		if (party.Owner == "" && candidate.Admin) || (party.Owner != "" && candidate.Owner == party.Owner) {
			out = append(out, candidate)
		}
	}
	return out, nil
}

// origin describes the sender of a message from another owner, for the
// recipient's turn.
func (s *Service) origin(ctx context.Context, p *Policy, from, to core.MailParty) (core.MailOrigin, error) {
	origin := core.MailOrigin{Name: from.Name, OwnerName: from.OwnerName, Verified: remoteHub(from.Address) == "", Grant: core.GrantAsk}
	if card := p.remoteCard(ctx, from.Address); card != nil {
		origin.Name = firstNonEmpty(card.Document.Card.Name, origin.Name)
		origin.OwnerName = firstNonEmpty(card.Document.Card.OwnerName, origin.OwnerName)
		origin.Verified = true
	}
	if contact, err := p.store.GetNetworkContactPolicy(ctx, to.Address, from.Address); err != nil {
		return core.MailOrigin{}, err
	} else if contact != nil && contact.Grant == core.GrantDelegate {
		origin.Grant = core.GrantDelegate
	}
	owners, err := s.ownersOf(ctx, to)
	if err != nil {
		return core.MailOrigin{}, err
	}
	device := ""
	if address, ok := core.ParseMailAddress(to.Address); ok && address.Machine != core.MailHub {
		device = address.Machine
	}
	for _, owner := range owners {
		if device != "" {
			// The recipient's machine names this hub's people @hub.
			origin.Owners = append(origin.Owners, addressFromDevice(owner.Address, device))
		} else {
			origin.Owners = append(origin.Owners, owner.Address)
		}
	}
	return origin, nil
}

// withOrigin gives a stored message from another owner its origin again,
// so a later delivery attempt is restricted like the first.
func (s *Service) withOrigin(ctx context.Context, message core.MailMessage) core.MailMessage {
	p := s.currentPolicy()
	if p == nil || message.Origin != nil {
		return message
	}
	origin, err := p.store.GetMailOrigin(ctx, message.ID)
	if err != nil {
		s.log.Warn("mailbox: read a message's origin", "message", message.ID, "err", err)
		return message
	}
	message.Origin = origin
	return message
}

// limits are a pair's effective limits: the defaults tightened by the hub,
// the cards of the local sides, and what each owner set for the other side.
func (p *Policy) limits(ctx context.Context, from, to core.MailParty) (core.NetworkLimits, error) {
	limits, err := p.hubLimits(ctx)
	if err != nil {
		return limits, err
	}
	for _, side := range []core.MailParty{from, to} {
		if remoteHub(side.Address) != "" {
			continue
		}
		cardLimits, err := p.cardLimits(ctx, side.Address)
		if err != nil {
			return limits, err
		}
		limits = limits.Tighten(cardLimits)
	}
	for _, pair := range [][2]string{{to.Address, from.Address}, {from.Address, to.Address}} {
		contact, err := p.store.GetNetworkContactPolicy(ctx, pair[0], pair[1])
		if err != nil {
			return limits, err
		}
		if contact != nil {
			limits = limits.Tighten(contact.Limits)
		}
	}
	return limits, nil
}

// hubLimits are the defaults tightened by what the administrators set.
func (p *Policy) hubLimits(ctx context.Context) (core.NetworkLimits, error) {
	hub, err := p.store.GetNetworkHubLimits(ctx)
	return core.DefaultNetworkLimits().Tighten(hub), err
}

// HubLimits are the hub's effective limits, for the parts of the network
// that apply them outside the mailbox, such as contact requests.
func (p *Policy) HubLimits(ctx context.Context) core.NetworkLimits {
	limits, _ := p.hubLimits(ctx)
	return limits
}

// cardLimits are the limits set on the card published for a local address.
func (p *Policy) cardLimits(ctx context.Context, address string) (core.NetworkLimits, error) {
	card := p.localCard(ctx, address)
	if card == nil {
		return core.NetworkLimits{}, nil
	}
	return p.store.GetNetworkCardLimits(ctx, card.ID)
}

func (p *Policy) localCard(ctx context.Context, address string) *core.Card {
	cards := p.cards()
	if cards == nil {
		return nil
	}
	card, err := cards.LocalCardBySubject(ctx, address)
	if err != nil {
		return nil
	}
	return card
}

// remoteCard is the card on file for an address on another hub, or nil.
func (p *Policy) remoteCard(ctx context.Context, address string) *core.RemoteCard {
	hub := remoteHub(address)
	cards := p.cards()
	if hub == "" || cards == nil {
		return nil
	}
	parsed, _ := core.ParseMailAddress(address)
	card, err := cards.RemoteCardByAddress(ctx, hub, parsed.ID)
	if err != nil {
		return nil
	}
	return card
}

// inboundMode is who may write to a party: its card's mode, or contacts
// only without a card.
func (p *Policy) inboundMode(ctx context.Context, party core.MailParty) string {
	if card := p.localCard(ctx, party.Address); card != nil && card.InboundMode != "" {
		return card.InboundMode
	}
	return core.InboundContactsOnly
}

// blocking returns the block that covers a pair, or nil. A block protects
// the parties of the owner who set it, in both directions.
func (p *Policy) blocking(ctx context.Context, from, to core.MailParty) (*core.NetworkBlock, error) {
	blocks, err := p.store.ListNetworkBlocks(ctx)
	if err != nil || len(blocks) == 0 {
		return nil, err
	}
	for _, pair := range [][2]core.MailParty{{to, from}, {from, to}} {
		side, other := pair[0], pair[1]
		if remoteHub(side.Address) != "" {
			continue
		}
		ownerRef := ""
		for index, block := range blocks {
			if block.Owner != core.NetworkBlockEveryone && block.Owner != side.Owner {
				continue
			}
			switch block.Scope {
			case core.NetworkBlockAddress:
				if strings.EqualFold(block.Value, other.Address) {
					return &blocks[index], nil
				}
			case core.NetworkBlockHub:
				if hub := remoteHub(other.Address); hub != "" && block.Value == hub {
					return &blocks[index], nil
				}
			case core.NetworkBlockOwner:
				if ownerRef == "" {
					ownerRef = "-"
					if card := p.remoteCard(ctx, other.Address); card != nil && card.Document.Card.OwnerRef != "" {
						ownerRef = card.HubID + "/" + card.Document.Card.OwnerRef
					}
				}
				if block.Value == ownerRef {
					return &blocks[index], nil
				}
			}
		}
	}
	return nil, nil
}
