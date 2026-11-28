package mailbox

import (
	"context"
	"fmt"
	"strings"

	"github.com/google/uuid"

	"github.com/wangning19940904/AgentMux/core"
)

// What people change about the network's controls: limits, blocks and
// paused threads. Every change is a signed-in person's; no agent action
// reaches these (design §6.5, "Owner-only control plane").

// ErrNoPolicy is returned when the network's controls are off.
var ErrNoPolicy = Refusal{Reason: "the Agent Network's controls are not available on this machine"}

// TokensNotEnforced says what the API says about ContactTokensPerDay.
const TokensNotEnforced = "contact_tokens_per_day is stored but not enforced yet: wave 1 counts turns, and tokens follow"

// PolicyView is the hub's limits as the administrators see them.
type PolicyView struct {
	Defaults core.NetworkLimits `json:"defaults"`
	// Hub is what the administrators set; zero fields were not set.
	Hub core.NetworkLimits `json:"hub"`
	// Effective is the defaults tightened by Hub.
	Effective core.NetworkLimits            `json:"effective"`
	Cards     map[string]core.NetworkLimits `json:"cards"`
	Notes     []string                      `json:"notes"`
}

func (s *Service) requirePolicy() (*Policy, error) {
	p := s.currentPolicy()
	if p == nil {
		return nil, ErrNoPolicy
	}
	return p, nil
}

// HubPolicy returns the hub's limits. Administrators only.
func (s *Service) HubPolicy(ctx context.Context, viewer Viewer) (PolicyView, error) {
	p, err := s.requirePolicy()
	if err != nil {
		return PolicyView{}, err
	}
	if !viewer.Admin {
		return PolicyView{}, ErrForbidden
	}
	hub, err := p.store.GetNetworkHubLimits(ctx)
	if err != nil {
		return PolicyView{}, err
	}
	cards, err := p.store.ListNetworkCardLimits(ctx)
	if err != nil {
		return PolicyView{}, err
	}
	return PolicyView{
		Defaults: core.DefaultNetworkLimits(), Hub: hub, Effective: core.DefaultNetworkLimits().Tighten(hub),
		Cards: cards, Notes: []string{TokensNotEnforced},
	}, nil
}

// SetHubPolicy replaces the hub's limits and, for the cards named, their
// limits. A value looser than the level above is refused, not clamped.
// Administrators only.
func (s *Service) SetHubPolicy(ctx context.Context, viewer Viewer, hub core.NetworkLimits, cards map[string]core.NetworkLimits) (PolicyView, error) {
	p, err := s.requirePolicy()
	if err != nil {
		return PolicyView{}, err
	}
	if !viewer.Admin {
		return PolicyView{}, ErrForbidden
	}
	if err := checkTighter(hub, core.DefaultNetworkLimits(), "the defaults"); err != nil {
		return PolicyView{}, err
	}
	effective := core.DefaultNetworkLimits().Tighten(hub)
	for id, limits := range cards {
		if strings.TrimSpace(id) == "" {
			return PolicyView{}, Refuse("a card's limits need its id")
		}
		if err := checkTighter(limits, effective, "the hub's"); err != nil {
			return PolicyView{}, Refuse("card %s: %s", id, err.Error())
		}
	}
	if err := p.store.SetNetworkHubLimits(ctx, hub, viewer.Address); err != nil {
		return PolicyView{}, err
	}
	for id, limits := range cards {
		if err := p.store.SetNetworkCardLimits(ctx, strings.TrimSpace(id), limits, viewer.Address); err != nil {
			return PolicyView{}, err
		}
	}
	return s.HubPolicy(ctx, viewer)
}

// ContactPolicyView is what one owner allows the other side of a contact.
type ContactPolicyView struct {
	core.NetworkContactPolicy
	// Above is the limits of the levels above the contact: its own limits
	// can only be tighter.
	Above core.NetworkLimits `json:"above"`
	// Effective is Above tightened by the contact's limits.
	Effective core.NetworkLimits `json:"effective"`
	Notes     []string           `json:"notes"`
}

// ContactPolicy returns what the owner of local allows remote.
func (s *Service) ContactPolicy(ctx context.Context, viewer Viewer, local, remote string) (ContactPolicyView, error) {
	p, err := s.requirePolicy()
	if err != nil {
		return ContactPolicyView{}, err
	}
	if _, err := s.controlledLocal(ctx, viewer, local); err != nil {
		return ContactPolicyView{}, err
	}
	above, err := s.contactAbove(ctx, p, local)
	if err != nil {
		return ContactPolicyView{}, err
	}
	stored, err := p.store.GetNetworkContactPolicy(ctx, local, remote)
	if err != nil {
		return ContactPolicyView{}, err
	}
	policy := core.NetworkContactPolicy{Local: local, Remote: remote, Grant: core.GrantAsk}
	if stored != nil {
		policy = *stored
		if policy.Grant == "" {
			policy.Grant = core.GrantAsk
		}
	}
	return ContactPolicyView{NetworkContactPolicy: policy, Above: above, Effective: above.Tighten(policy.Limits), Notes: []string{TokensNotEnforced}}, nil
}

// SetContactPolicy sets what the owner of local allows remote: limits no
// looser than the levels above, and a grant, ask or delegate. Only someone
// who owns the local side may.
func (s *Service) SetContactPolicy(ctx context.Context, viewer Viewer, local, remote string, limits core.NetworkLimits, grant string) (ContactPolicyView, error) {
	p, err := s.requirePolicy()
	if err != nil {
		return ContactPolicyView{}, err
	}
	if _, err := s.controlledLocal(ctx, viewer, local); err != nil {
		return ContactPolicyView{}, err
	}
	switch grant = strings.TrimSpace(grant); grant {
	case "":
		grant = core.GrantAsk
	case core.GrantAsk, core.GrantDelegate:
	default:
		return ContactPolicyView{}, Refuse("grant must be %s or %s", core.GrantAsk, core.GrantDelegate)
	}
	above, err := s.contactAbove(ctx, p, local)
	if err != nil {
		return ContactPolicyView{}, err
	}
	if err := checkTighter(limits, above, "the card's and hub's"); err != nil {
		return ContactPolicyView{}, err
	}
	if err := p.store.SetNetworkContactPolicy(ctx, core.NetworkContactPolicy{
		Local: local, Remote: remote, Limits: limits, Grant: grant, UpdatedBy: viewer.Address,
	}); err != nil {
		return ContactPolicyView{}, err
	}
	return s.ContactPolicy(ctx, viewer, local, remote)
}

// contactAbove is the limits above a contact of a local party: the hub's,
// tightened by its card's.
func (s *Service) contactAbove(ctx context.Context, p *Policy, local string) (core.NetworkLimits, error) {
	limits, err := p.hubLimits(ctx)
	if err != nil {
		return limits, err
	}
	card, err := p.cardLimits(ctx, local)
	return limits.Tighten(card), err
}

// controlledLocal is a party on this hub that the viewer owns.
func (s *Service) controlledLocal(ctx context.Context, viewer Viewer, address string) (core.MailParty, error) {
	if remoteHub(address) != "" {
		return core.MailParty{}, Refuse("%s is on another hub; its own owner sets its limits", address)
	}
	party, known, err := s.party(ctx, address)
	if err != nil {
		return core.MailParty{}, err
	}
	if !known {
		return core.MailParty{}, Refuse("there is no %s here", address)
	}
	if !viewer.controls(party) {
		return core.MailParty{}, ErrForbidden
	}
	return party, nil
}

// checkTighter refuses a limit that is set and looser than the level above.
// A zero field is not set and keeps the level above.
func checkTighter(limits, above core.NetworkLimits, level string) error {
	var looser []string
	check := func(name string, value, ceiling int64) {
		if value < 0 {
			looser = append(looser, fmt.Sprintf("%s cannot be negative", name))
		} else if value > 0 && ceiling > 0 && value > ceiling {
			looser = append(looser, fmt.Sprintf("%s %d is looser than %s %d", name, value, level, ceiling))
		}
	}
	check("thread_turns", int64(limits.ThreadTurns), int64(above.ThreadTurns))
	check("pair_per_hour", int64(limits.PairPerHour), int64(above.PairPerHour))
	check("quiet_burst", int64(limits.QuietBurst), int64(above.QuietBurst))
	check("contact_turns_per_day", int64(limits.ContactTurnsPerDay), int64(above.ContactTurnsPerDay))
	check("contact_tokens_per_day", limits.ContactTokensPerDay, above.ContactTokensPerDay)
	check("requests_per_hub_per_day", int64(limits.RequestsPerHubPerDay), int64(above.RequestsPerHubPerDay))
	check("requests_per_card_per_day", int64(limits.RequestsPerCardPerDay), int64(above.RequestsPerCardPerDay))
	check("stranger_messages_per_day", int64(limits.StrangerMessagesPerDay), int64(above.StrangerMessagesPerDay))
	if len(looser) > 0 {
		return Refuse("a level can only tighten the one above it: %s", strings.Join(looser, "; "))
	}
	return nil
}

// Blocks lists the blocks the viewer set, or every block for an
// administrator.
func (s *Service) Blocks(ctx context.Context, viewer Viewer) ([]core.NetworkBlock, error) {
	p, err := s.requirePolicy()
	if err != nil {
		return nil, err
	}
	blocks, err := p.store.ListNetworkBlocks(ctx)
	if err != nil {
		return nil, err
	}
	out := []core.NetworkBlock{}
	for _, block := range blocks {
		if viewer.Admin || block.Owner == viewer.Owner {
			out = append(out, block)
		}
	}
	return out, nil
}

// AddBlock blocks a hub, a remote owner ("<hub id>/<owner_ref>") or an
// address for the viewer's parties. everyone, for an administrator, blocks
// it for every party on this hub.
func (s *Service) AddBlock(ctx context.Context, viewer Viewer, scope, value, note string, everyone bool) (core.NetworkBlock, error) {
	p, err := s.requirePolicy()
	if err != nil {
		return core.NetworkBlock{}, err
	}
	value = strings.TrimSpace(value)
	switch scope = strings.TrimSpace(scope); scope {
	case core.NetworkBlockHub:
		if !core.IsHubID(value) {
			return core.NetworkBlock{}, Refuse("%q is not a hub id", value)
		}
	case core.NetworkBlockOwner:
		hub, ref, found := strings.Cut(value, "/")
		if !found || !core.IsHubID(hub) || strings.TrimSpace(ref) == "" {
			return core.NetworkBlock{}, Refuse("an owner is written <hub id>/<owner_ref>, as on their cards")
		}
	case core.NetworkBlockAddress:
		address, ok := core.ParseMailAddress(value)
		if !ok {
			return core.NetworkBlock{}, Refuse("%q is not an address", value)
		}
		value = address.String()
		if party, known, err := s.party(ctx, value); err != nil {
			return core.NetworkBlock{}, err
		} else if known && viewer.controls(party) && !viewer.Admin {
			return core.NetworkBlock{}, Refuse("%s is yours; a block is for parties of other owners", value)
		}
	default:
		return core.NetworkBlock{}, Refuse("scope must be %s, %s or %s", core.NetworkBlockHub, core.NetworkBlockOwner, core.NetworkBlockAddress)
	}
	owner := viewer.Owner
	if viewer.Admin {
		owner = ""
	}
	if everyone {
		if !viewer.Admin {
			return core.NetworkBlock{}, ErrForbidden
		}
		owner = core.NetworkBlockEveryone
	}
	block, err := p.store.InsertNetworkBlock(ctx, core.NetworkBlock{
		ID: "blk_" + uuid.NewString(), Owner: owner, Scope: scope, Value: value, Note: strings.TrimSpace(note),
		CreatedBy: viewer.Address, CreatedAt: s.now().UTC(),
	})
	if err != nil {
		return core.NetworkBlock{}, err
	}
	if block == nil {
		return core.NetworkBlock{}, fmt.Errorf("the block was not stored")
	}
	return *block, nil
}

// RemoveBlock lifts a block the viewer set; an administrator may lift any.
func (s *Service) RemoveBlock(ctx context.Context, viewer Viewer, id string) error {
	p, err := s.requirePolicy()
	if err != nil {
		return err
	}
	block, err := p.store.GetNetworkBlock(ctx, strings.TrimSpace(id))
	if err != nil {
		return err
	}
	if block == nil {
		return Refuse("there is no block %q", id)
	}
	if !viewer.Admin && block.Owner != viewer.Owner {
		return ErrForbidden
	}
	return p.store.DeleteNetworkBlock(ctx, block.ID)
}

// ThreadView is a conversation between parties of different owners with
// its state.
type ThreadView struct {
	core.NetworkThread
	AName string `json:"a_name,omitempty"`
	BName string `json:"b_name,omitempty"`
	// Limit is how many turns it may run before it pauses.
	Limit  int  `json:"limit"`
	Paused bool `json:"paused"`
	// CanExtend says whether the viewer owns a side and may extend it.
	CanExtend bool `json:"can_extend"`
}

// Threads lists the conversations with parties of other owners that the
// viewer's parties are in, newest first; every one for an administrator.
func (s *Service) Threads(ctx context.Context, viewer Viewer) ([]ThreadView, error) {
	p, err := s.requirePolicy()
	if err != nil {
		return nil, err
	}
	threads, err := p.store.ListNetworkThreads(ctx, threadListLimit)
	if err != nil {
		return nil, err
	}
	out := []ThreadView{}
	for _, thread := range threads {
		view, mine, err := s.threadView(ctx, p, viewer, thread)
		if err != nil {
			return nil, err
		}
		if mine {
			out = append(out, view)
		}
	}
	return out, nil
}

func (s *Service) threadView(ctx context.Context, p *Policy, viewer Viewer, thread core.NetworkThread) (ThreadView, bool, error) {
	view := ThreadView{NetworkThread: thread, Paused: thread.PausedAt != nil}
	a, aKnown, err := s.party(ctx, thread.A)
	if err != nil {
		return view, false, err
	}
	b, bKnown, err := s.party(ctx, thread.B)
	if err != nil {
		return view, false, err
	}
	if !aKnown {
		a = core.MailParty{Address: thread.A, Kind: addressKind(thread.A), Name: thread.A}
	}
	if !bKnown {
		b = core.MailParty{Address: thread.B, Kind: addressKind(thread.B), Name: thread.B}
	}
	view.AName, view.BName = a.Name, b.Name
	view.CanExtend = (aKnown && remoteHub(a.Address) == "" && viewer.controls(a)) || (bKnown && remoteHub(b.Address) == "" && viewer.controls(b))
	limits, err := p.limits(ctx, a, b)
	if err != nil {
		return view, false, err
	}
	view.Limit = limits.ThreadTurns + thread.ExtraTurns
	return view, view.CanExtend || viewer.Admin, nil
}

func addressKind(address string) string {
	if parsed, ok := core.ParseMailAddress(address); ok {
		return parsed.Kind
	}
	return core.MailPartyAgent
}

// ExtendThread grants a thread another ThreadTurns and lifts its pause. Only
// someone who owns one side may; it counts as that person writing in it.
func (s *Service) ExtendThread(ctx context.Context, viewer Viewer, id string) (ThreadView, error) {
	p, err := s.requirePolicy()
	if err != nil {
		return ThreadView{}, err
	}
	thread, err := p.store.GetNetworkThread(ctx, strings.TrimSpace(id))
	if err != nil {
		return ThreadView{}, err
	}
	if thread == nil {
		return ThreadView{}, Refuse("there is no thread %q", id)
	}
	view, _, err := s.threadView(ctx, p, viewer, *thread)
	if err != nil {
		return ThreadView{}, err
	}
	if !view.CanExtend {
		return ThreadView{}, ErrForbidden
	}
	limits := view.Limit - thread.ExtraTurns
	if err := p.store.ExtendNetworkThread(ctx, thread.ID, limits, s.now().UTC()); err != nil {
		return ThreadView{}, err
	}
	thread, err = p.store.GetNetworkThread(ctx, thread.ID)
	if err != nil || thread == nil {
		return ThreadView{}, err
	}
	view, _, err = s.threadView(ctx, p, viewer, *thread)
	return view, err
}

// ContactSides orders the two addresses of a contact as the viewer's side
// and the other side. want names the viewer's side when they own both.
func (s *Service) ContactSides(ctx context.Context, viewer Viewer, a, b, want string) (local, remote string, err error) {
	want = strings.TrimSpace(want)
	var mine []string
	for _, address := range []string{a, b} {
		if want != "" && address != want {
			continue
		}
		if _, err := s.controlledLocal(ctx, viewer, address); err == nil {
			mine = append(mine, address)
		} else if !IsRefusal(err) && err != ErrForbidden {
			return "", "", err
		}
	}
	switch {
	case len(mine) == 0 && want != "" && want != a && want != b:
		return "", "", Refuse("%s is not a side of this contact", want)
	case len(mine) == 0:
		return "", "", ErrForbidden
	case len(mine) == 2:
		return "", "", Refuse("you own both sides of this contact; say which is yours with \"local\"")
	case mine[0] == a:
		return a, b, nil
	}
	return b, a, nil
}
