package network

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base32"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/wangning19940904/AgentMux/core"
)

// Cards are how a person publishes an agent, or themself, to other hubs
// (design §4). This file keeps this hub's own cards and the cards it was
// given by other hubs.

// Problem is a request that cannot be done as asked; its reason is meant for
// the person who asked.
type Problem struct{ Reason string }

func (p Problem) Error() string { return p.Reason }

func problem(format string, args ...any) error { return Problem{Reason: fmt.Sprintf(format, args...)} }

// IsProblem reports whether err is a Problem.
func IsProblem(err error) bool {
	var p Problem
	return errors.As(err, &p)
}

// ErrNotFound is returned for a card, contact or peer that does not exist.
var ErrNotFound = errors.New("not found")

// CardStore is the part of the store cards are kept in.
type CardStore interface {
	InsertNetworkCard(context.Context, core.Card) error
	UpdateNetworkCard(context.Context, core.Card) error
	DeleteNetworkCard(context.Context, string) error
	GetNetworkCard(context.Context, string) (*core.Card, error)
	GetNetworkCardByHandle(context.Context, string) (*core.Card, error)
	GetNetworkCardBySubject(context.Context, string) (*core.Card, error)
	ListNetworkCards(context.Context) ([]core.Card, error)
	UpsertNetworkRemoteCard(context.Context, core.RemoteCard) (*core.RemoteCard, error)
	GetNetworkRemoteCard(context.Context, string) (*core.RemoteCard, error)
	GetNetworkRemoteCardByAddress(ctx context.Context, hubID, handle string) (*core.RemoteCard, error)
	ListNetworkRemoteCards(context.Context) ([]core.RemoteCard, error)
	DeleteNetworkRemoteCard(context.Context, string) error
}

// Self is this hub as it is now: its keys and its descriptor.
type Self func(ctx context.Context) (*Identity, core.HubDescriptor, error)

// CardSubject is the local party behind a card, as the hub knows it.
type CardSubject struct {
	Address     string
	Kind        string // core.MailPartyAgent or core.MailPartyPerson
	Name        string
	Description string
	Avatar      string
	// OwnerAccountID is empty for a party the administrators own.
	OwnerAccountID string
	OwnerName      string
	Capabilities   core.CardCapabilities
	// A2A is on when the agent is served over A2A (core.SuperAgent.A2A): its
	// card then lists its A2A address, which the hub writes.
	A2A bool
	// Persona is the first paragraph of the agent's PERSONA.md, offered as
	// the card's description while nobody wrote one.
	Persona string
}

// Subjects finds the local parties cards are published for.
type Subjects interface {
	// Subject describes a local mail address, or returns nil when there is
	// no such party here.
	Subject(ctx context.Context, address string) (*CardSubject, error)
}

// CardsOptions holds the card service's collaborators.
type CardsOptions struct {
	Store    CardStore
	Self     Self
	Subjects Subjects
	// Changed is told about a local card after it changed, so peers that
	// hold it can be sent the new version.
	Changed func(ctx context.Context, card core.Card)
	// A2AURL is the A2A address of the card with a handle, or "" when the
	// hub knows none to give (network/a2a.go).
	A2AURL func(ctx context.Context, handle string) string
	Now    func() time.Time
}

// Cards keeps this hub's cards and the cards of other hubs. It implements
// CardBook.
type Cards struct {
	store    CardStore
	self     Self
	subjects Subjects
	changed  func(context.Context, core.Card)
	a2aURL   func(context.Context, string) string
	now      func() time.Time
}

var _ CardBook = (*Cards)(nil)

// NewCards makes the card service.
func NewCards(options CardsOptions) *Cards {
	now := options.Now
	if now == nil {
		now = time.Now
	}
	return &Cards{store: options.Store, self: options.Self, subjects: options.Subjects, changed: options.Changed, a2aURL: options.A2AURL, now: now}
}

// SetChanged sets who is told about a changed card.
func (c *Cards) SetChanged(changed func(context.Context, core.Card)) { c.changed = changed }

const (
	maxCardNameRunes        = 80
	maxCardDescriptionRunes = 2000
	maxCardSkills           = 32
	maxCardContacts         = 16
	maxCardAvatarBytes      = 256 << 10
)

// CardDraft is what a person writes on a card. A nil field is left as it is
// on an update and takes its default on a new card. Subject and Kind are
// fixed once the card exists.
type CardDraft struct {
	Handle      *string             `json:"handle,omitempty"`
	Kind        *string             `json:"kind,omitempty"`
	Subject     *string             `json:"subject,omitempty"`
	Name        *string             `json:"name,omitempty"`
	Description *string             `json:"description,omitempty"`
	Avatar      *string             `json:"avatar,omitempty"`
	OwnerName   *string             `json:"owner_name,omitempty"`
	Skills      *[]core.CardSkill   `json:"skills,omitempty"`
	Accepts     *[]string           `json:"accepts,omitempty"`
	InboundMode *string             `json:"inbound_mode,omitempty"`
	Contacts    *[]core.CardContact `json:"contacts,omitempty"`
	Visibility  *string             `json:"visibility,omitempty"`
	Directories *[]string           `json:"directories,omitempty"`
}

// Create publishes a new card. The caller has checked that the person may
// speak for the subject. The subject's owner owns the card; an external
// card, which has no subject, is owned by externalOwner (empty for the
// administrators).
func (c *Cards) Create(ctx context.Context, draft CardDraft, externalOwner string) (*core.Card, error) {
	identity, hub, err := c.self(ctx)
	if err != nil {
		return nil, err
	}
	card := core.Card{ID: "card_" + uuid.NewString(), Visibility: core.CardVisibilityPrivate}
	card.Kind = strings.TrimSpace(deref(draft.Kind))
	if card.Kind == "" {
		card.Kind = core.CardKindAgent
	}
	card.Handle = strings.TrimSpace(deref(draft.Handle))
	if !handlePattern.MatchString(card.Handle) {
		return nil, problem("a handle is 2 to 32 lower-case letters, digits and dashes")
	}
	if existing, err := c.store.GetNetworkCardByHandle(ctx, card.Handle); err != nil {
		return nil, err
	} else if existing != nil {
		return nil, problem("the handle %q is taken on this hub", card.Handle)
	}
	var subject *CardSubject
	switch card.Kind {
	case core.CardKindAgent, core.CardKindPerson:
		if subject, err = c.subject(ctx, card.Kind, deref(draft.Subject)); err != nil {
			return nil, err
		}
		if existing, err := c.store.GetNetworkCardBySubject(ctx, subject.Address); err != nil {
			return nil, err
		} else if existing != nil {
			return nil, problem("%s already has a card, %q", subject.Name, existing.Handle)
		}
		card.Subject, card.OwnerAccountID = subject.Address, subject.OwnerAccountID
		card.Name, card.Description, card.Avatar, card.OwnerName = subject.Name, subject.Description, subject.Avatar, subject.OwnerName
		card.Capabilities = subject.Capabilities
	case core.CardKindExternal:
		if strings.TrimSpace(deref(draft.Subject)) != "" {
			return nil, problem("an external card lists an agent AgentMux does not run, so it has no subject")
		}
		card.OwnerAccountID = externalOwner
	default:
		return nil, problem("a card is an agent, a person or an external agent")
	}
	card.Accepts, card.InboundMode = []string{core.GrantAsk}, core.InboundContactsOnly
	if err := c.apply(&card, draft); err != nil {
		return nil, err
	}
	if card.Name == "" {
		return nil, problem("a card needs a name")
	}
	if card.Description == "" && subject != nil {
		card.Description = clip(strings.TrimSpace(subject.Persona), maxCardDescriptionRunes)
	}
	card.OwnerRef = identity.OwnerRef(card.OwnerAccountID)
	card.Contacts = c.contactMethods(card, hub.HubID, c.a2aAddress(ctx, card, subject))
	now := c.now().UTC()
	card.Version, card.CreatedAt, card.UpdatedAt = 1, now, now
	if err := c.store.InsertNetworkCard(ctx, card); err != nil {
		return nil, err
	}
	return &card, nil
}

// Update changes a card. Its version goes up.
func (c *Cards) Update(ctx context.Context, id string, draft CardDraft) (*core.Card, error) {
	card, err := c.store.GetNetworkCard(ctx, id)
	if err != nil {
		return nil, err
	}
	if card == nil {
		return nil, ErrNotFound
	}
	if draft.Kind != nil && strings.TrimSpace(*draft.Kind) != card.Kind {
		return nil, problem("a card's kind cannot change; make a new card")
	}
	if draft.Subject != nil && strings.TrimSpace(*draft.Subject) != card.Subject {
		return nil, problem("a card's subject cannot change; make a new card")
	}
	if draft.Handle != nil && strings.TrimSpace(*draft.Handle) != card.Handle {
		return nil, problem("a card's handle cannot change: other hubs address it by its handle")
	}
	_, hub, err := c.self(ctx)
	if err != nil {
		return nil, err
	}
	if err := c.apply(card, draft); err != nil {
		return nil, err
	}
	if card.Name == "" {
		return nil, problem("a card needs a name")
	}
	subject, err := c.currentSubject(ctx, *card)
	if err != nil {
		return nil, err
	} else if subject != nil {
		card.Capabilities = subject.Capabilities
		// What the owner writes always wins; an empty description takes
		// the persona's first paragraph.
		if card.Description == "" {
			card.Description = clip(strings.TrimSpace(subject.Persona), maxCardDescriptionRunes)
		}
	}
	card.Contacts = c.contactMethods(*card, hub.HubID, c.a2aAddress(ctx, *card, subject))
	if err := c.save(ctx, card); err != nil {
		return nil, err
	}
	return card, nil
}

// Delete removes a card. Other hubs that hold it keep their copy, but mail
// to its handle is refused from now on.
func (c *Cards) Delete(ctx context.Context, id string) error {
	card, err := c.store.GetNetworkCard(ctx, id)
	if err != nil {
		return err
	}
	if card == nil {
		return ErrNotFound
	}
	return c.store.DeleteNetworkCard(ctx, id)
}

func (c *Cards) save(ctx context.Context, card *core.Card) error {
	card.Version++
	card.UpdatedAt = c.now().UTC()
	if err := c.store.UpdateNetworkCard(ctx, *card); err != nil {
		return err
	}
	if c.changed != nil {
		c.changed(ctx, *card)
	}
	return nil
}

// subject finds the party a new card is for.
func (c *Cards) subject(ctx context.Context, kind, address string) (*CardSubject, error) {
	parsed, ok := core.ParseMailAddress(address)
	if !ok {
		return nil, problem("a card needs the address of the agent or person it is for")
	}
	if core.IsHubID(parsed.Machine) || parsed.Machine == core.MailHub {
		return nil, problem("a card is published for a party of this hub")
	}
	if (kind == core.CardKindPerson) != (parsed.Kind == core.MailPartyPerson) {
		if kind == core.CardKindPerson {
			return nil, problem("a person card is for a person's address")
		}
		return nil, problem("an agent card is for an agent's address")
	}
	if c.subjects == nil {
		return nil, problem("this hub cannot publish cards yet")
	}
	subject, err := c.subjects.Subject(ctx, parsed.String())
	if err != nil {
		return nil, err
	}
	if subject == nil {
		return nil, problem("there is no %s here", parsed.String())
	}
	return subject, nil
}

func (c *Cards) currentSubject(ctx context.Context, card core.Card) (*CardSubject, error) {
	if card.Subject == "" || c.subjects == nil {
		return nil, nil
	}
	return c.subjects.Subject(ctx, card.Subject)
}

// apply copies what a person wrote onto a card and checks it.
func (c *Cards) apply(card *core.Card, draft CardDraft) error {
	if draft.Name != nil {
		card.Name = clip(strings.TrimSpace(*draft.Name), maxCardNameRunes)
	}
	if draft.Description != nil {
		card.Description = clip(strings.TrimSpace(*draft.Description), maxCardDescriptionRunes)
	}
	if draft.Avatar != nil {
		if len(*draft.Avatar) > maxCardAvatarBytes {
			return problem("the avatar is too large")
		}
		card.Avatar = strings.TrimSpace(*draft.Avatar)
	}
	if draft.OwnerName != nil {
		card.OwnerName = clip(strings.TrimSpace(*draft.OwnerName), maxCardNameRunes)
	}
	if draft.Skills != nil {
		skills, err := cleanSkills(*draft.Skills)
		if err != nil {
			return err
		}
		card.Skills = skills
	}
	if draft.Accepts != nil {
		accepts := []string{}
		for _, grant := range *draft.Accepts {
			grant = strings.TrimSpace(grant)
			if grant != core.GrantAsk && grant != core.GrantDelegate && grant != core.GrantNotify {
				return problem("a card accepts ask, delegate or notify, not %q", grant)
			}
			if !slices.Contains(accepts, grant) {
				accepts = append(accepts, grant)
			}
		}
		card.Accepts = accepts
	}
	if draft.InboundMode != nil {
		switch mode := strings.TrimSpace(*draft.InboundMode); mode {
		case core.InboundContactsOnly, core.InboundHubAndContacts, core.InboundOpen:
			card.InboundMode = mode
		default:
			return problem("inbound mode is contacts_only, hub_and_contacts or open")
		}
	}
	if draft.Visibility != nil {
		switch visibility := strings.TrimSpace(*draft.Visibility); visibility {
		case core.CardVisibilityPrivate, core.CardVisibilityLink, core.CardVisibilityHub, core.CardVisibilityDirectory:
			card.Visibility = visibility
		default:
			return problem("visibility is private, link, hub or directory")
		}
	}
	if draft.Directories != nil {
		card.Directories = slices.Compact(slices.Sorted(slices.Values(*draft.Directories)))
	}
	if draft.Contacts != nil {
		if len(*draft.Contacts) > maxCardContacts {
			return problem("a card lists at most %d contact methods", maxCardContacts)
		}
		contacts := []core.CardContact{}
		for _, method := range *draft.Contacts {
			method.Kind, method.Value, method.Audience = strings.TrimSpace(method.Kind), strings.TrimSpace(method.Value), strings.TrimSpace(method.Audience)
			switch method.Kind {
			case core.ContactAgentMux:
				continue // the hub writes this one itself
			case core.ContactA2A, core.ContactEmail, core.ContactFeishuBot, core.ContactWebhook, core.ContactOther:
			default:
				return problem("%q is not a kind of contact method", method.Kind)
			}
			if method.Value == "" {
				return problem("a %s contact method needs a value", method.Kind)
			}
			if method.Audience != core.AudiencePeople {
				method.Audience = core.AudienceAgents
			}
			// A method is verified by a challenge sent through it, never by
			// the owner's word.
			method.VerifiedAt = nil
			contacts = append(contacts, method)
		}
		card.Contacts = contacts
	}
	return nil
}

// contactMethods puts the agentmux method first on a native card, then the
// A2A address when the agent is served over A2A, and keeps the others the
// owner listed. Both are the hub's to write: an A2A address of this hub's
// gateway the owner sent, or one left from before, is dropped.
func (c *Cards) contactMethods(card core.Card, hubID, a2a string) []core.CardContact {
	out := []core.CardContact{}
	if card.Kind != core.CardKindExternal {
		out = append(out, core.CardContact{Kind: core.ContactAgentMux, Value: card.Address(hubID), Audience: core.AudienceAgents})
	}
	if a2a != "" {
		out = append(out, core.CardContact{Kind: core.ContactA2A, Value: a2a, Audience: core.AudienceAgents})
	}
	for _, method := range card.Contacts {
		if method.Kind == core.ContactAgentMux || IsGatewayA2A(method, card.Handle) {
			continue
		}
		out = append(out, method)
	}
	return out
}

// IsGatewayA2A reports whether a contact method is the A2A address this
// hub's gateway gives a card, as opposed to one its owner typed.
func IsGatewayA2A(method core.CardContact, handle string) bool {
	return method.Kind == core.ContactA2A && handle != "" && strings.HasSuffix(strings.TrimRight(method.Value, "/"), core.A2APath+handle)
}

// a2aAddress is the A2A address a card lists: its gateway address when its
// agent has A2A on and the hub knows where it is reached, else "".
func (c *Cards) a2aAddress(ctx context.Context, card core.Card, subject *CardSubject) string {
	if c.a2aURL == nil || subject == nil || !subject.A2A || card.Kind != core.CardKindAgent {
		return ""
	}
	return c.a2aURL(ctx, card.Handle)
}

func cleanSkills(skills []core.CardSkill) ([]core.CardSkill, error) {
	if len(skills) > maxCardSkills {
		return nil, problem("a card lists at most %d skills", maxCardSkills)
	}
	out := []core.CardSkill{}
	seen := map[string]bool{}
	for _, skill := range skills {
		skill.Name = clip(strings.TrimSpace(skill.Name), maxCardNameRunes)
		skill.Description = clip(strings.TrimSpace(skill.Description), maxCardDescriptionRunes)
		if skill.Name == "" {
			return nil, problem("a skill needs a name")
		}
		skill.ID = strings.TrimSpace(skill.ID)
		if skill.ID == "" {
			skill.ID = slug(skill.Name)
		}
		if seen[skill.ID] {
			return nil, problem("two skills have the id %q", skill.ID)
		}
		seen[skill.ID] = true
		skill.Tags = trimmed(skill.Tags)
		skill.Examples = trimmed(skill.Examples)
		out = append(out, skill)
	}
	return out, nil
}

// LocalCard returns one of this hub's cards.
func (c *Cards) LocalCard(ctx context.Context, id string) (*core.Card, error) {
	return c.store.GetNetworkCard(ctx, id)
}

// LocalCardByHandle returns the card other hubs address by its handle.
func (c *Cards) LocalCardByHandle(ctx context.Context, handle string) (*core.Card, error) {
	return c.store.GetNetworkCardByHandle(ctx, handle)
}

// LocalCardBySubject returns the card published for a local address.
func (c *Cards) LocalCardBySubject(ctx context.Context, address string) (*core.Card, error) {
	return c.store.GetNetworkCardBySubject(ctx, address)
}

// ListLocalCards returns every card of this hub.
func (c *Cards) ListLocalCards(ctx context.Context) ([]core.Card, error) {
	return c.store.ListNetworkCards(ctx)
}

// Document returns a card as it is shared, signed by this hub now. When the
// agent behind it changed, the card is brought up to date first.
func (c *Cards) Document(ctx context.Context, card core.Card) (core.CardDocument, error) {
	identity, hub, err := c.self(ctx)
	if err != nil {
		return core.CardDocument{}, err
	}
	card, err = c.refresh(ctx, card, hub.HubID)
	if err != nil {
		return core.CardDocument{}, err
	}
	return identity.SignCard(hub, card.PublicCard)
}

// Refresh brings what the hub writes on a card up to date with the agent
// behind it: its capabilities and its AgentMux and A2A addresses. A change is
// a new version of the card, which the hubs that hold it are sent.
func (c *Cards) Refresh(ctx context.Context, card core.Card) (core.Card, error) {
	_, hub, err := c.self(ctx)
	if err != nil {
		return card, err
	}
	return c.refresh(ctx, card, hub.HubID)
}

func (c *Cards) refresh(ctx context.Context, card core.Card, hubID string) (core.Card, error) {
	subject, err := c.currentSubject(ctx, card)
	if err != nil || (subject == nil && card.Subject != "") {
		// The agent cannot be read now: share the card as it was kept.
		card.Contacts = c.contactMethods(card, hubID, storedA2A(card))
		return card, nil
	}
	changed := false
	if subject != nil && !reflect.DeepEqual(subject.Capabilities, card.Capabilities) {
		card.Capabilities, changed = subject.Capabilities, true
	}
	if contacts := c.contactMethods(card, hubID, c.a2aAddress(ctx, card, subject)); !sameContacts(contacts, card.Contacts) {
		card.Contacts, changed = contacts, true
	}
	if changed {
		if err := c.save(ctx, &card); err != nil {
			return card, err
		}
	}
	return card, nil
}

// sameContacts compares two lists of contact methods; nil and empty match.
func sameContacts(a, b []core.CardContact) bool {
	return len(a) == len(b) && (len(a) == 0 || reflect.DeepEqual(a, b))
}

// storedA2A is the gateway's A2A address a card was kept with, or "".
func storedA2A(card core.Card) string {
	for _, method := range card.Contacts {
		if IsGatewayA2A(method, card.Handle) {
			return method.Value
		}
	}
	return ""
}

// RemoteCard returns another hub's card by the id this hub gave it.
func (c *Cards) RemoteCard(ctx context.Context, id string) (*core.RemoteCard, error) {
	return c.store.GetNetworkRemoteCard(ctx, id)
}

// RemoteCardByAddress returns another hub's card by hub id and handle.
func (c *Cards) RemoteCardByAddress(ctx context.Context, hubID, handle string) (*core.RemoteCard, error) {
	return c.store.GetNetworkRemoteCardByAddress(ctx, hubID, handle)
}

// ListRemoteCards returns every card of other hubs this hub keeps.
func (c *Cards) ListRemoteCards(ctx context.Context) ([]core.RemoteCard, error) {
	return c.store.ListNetworkRemoteCards(ctx)
}

// DeleteRemoteCard forgets another hub's card. A contact made through it
// stays.
func (c *Cards) DeleteRemoteCard(ctx context.Context, id string) error {
	return c.store.DeleteNetworkRemoteCard(ctx, id)
}

// SaveRemoteCard verifies a card document and keeps it, replacing an older
// version of the same card. A newer version that is already kept wins.
func (c *Cards) SaveRemoteCard(ctx context.Context, document core.CardDocument, source, importedBy string) (*core.RemoteCard, error) {
	if err := VerifyCard(document); err != nil {
		return nil, problem("the card does not verify: %v", err)
	}
	if !handlePattern.MatchString(document.Card.Handle) {
		return nil, problem("the card's handle %q is not a handle", document.Card.Handle)
	}
	identity, _, err := c.self(ctx)
	if err != nil {
		return nil, err
	}
	if document.Hub.HubID == identity.HubID {
		return nil, problem("this is a card of this hub")
	}
	existing, err := c.store.GetNetworkRemoteCardByAddress(ctx, document.Hub.HubID, document.Card.Handle)
	if err != nil {
		return nil, err
	}
	if existing != nil && existing.Document.Card.Version > document.Card.Version {
		return existing, nil
	}
	now := c.now().UTC()
	return c.store.UpsertNetworkRemoteCard(ctx, core.RemoteCard{
		ID: "rcard_" + uuid.NewString(), HubID: document.Hub.HubID, Handle: document.Card.Handle, Document: document,
		Source: source, ImportedBy: importedBy, CreatedAt: now, UpdatedAt: now,
	})
}

// OwnerRef is the reference a hub publishes for an owner: the same on every
// card of that owner, and saying nothing about the account. It is a keyed
// hash only this hub can make, so it cannot be matched to an account id.
// The administrators share one reference.
func (i *Identity) OwnerRef(accountID string) string {
	if accountID == "" {
		accountID = "\x00administrators"
	}
	mac := hmac.New(sha256.New, i.signPrivate.Seed())
	mac.Write([]byte("agentmux owner ref v1\x00" + accountID))
	sum := mac.Sum(nil)
	return "own_" + strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(sum[:15]))
}

func deref(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

func clip(value string, runes int) string {
	if utf8.RuneCountInString(value) <= runes {
		return value
	}
	return string([]rune(value)[:runes])
}

func trimmed(values []string) []string {
	out := []string{}
	for _, value := range values {
		if value = strings.TrimSpace(value); value != "" {
			out = append(out, clip(value, maxCardDescriptionRunes))
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func slug(name string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(name) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
			dash = false
		case !dash && b.Len() > 0:
			b.WriteByte('-')
			dash = true
		}
	}
	return strings.Trim(b.String(), "-")
}
