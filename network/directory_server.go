package network

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base32"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/wangning19940904/AgentMux/core"
	"github.com/wangning19940904/AgentMux/store"
)

// Directory is the directory role of a server (design §7): hubs join it by
// invite, publish their signed cards to it, and search it. It keeps the
// documents exactly as signed and nothing else about an agent, and it holds
// no key but its own (§7.2).
type Directory struct {
	store *store.Store
	self  func(ctx context.Context) (*Identity, core.HubDescriptor, error)
	now   func() time.Time
	log   *slog.Logger
}

// DirectoryOptions builds a Directory. Self returns the server's own
// identity and descriptor, which it signs its replies with.
type DirectoryOptions struct {
	Store *store.Store
	Self  func(ctx context.Context) (*Identity, core.HubDescriptor, error)
	Now   func() time.Time
	Log   *slog.Logger
}

// NewDirectory makes the directory role.
func NewDirectory(options DirectoryOptions) *Directory {
	directory := &Directory{store: options.Store, self: options.Self, now: options.Now, log: options.Log}
	if directory.now == nil {
		directory.now = time.Now
	}
	if directory.log == nil {
		directory.log = slog.Default()
	}
	return directory
}

const (
	// openSearchSetting is the store setting that lets anyone search.
	openSearchSetting = "network.directory.open_search"
	// maxSearchWords bounds the words of one search.
	maxSearchWords = 8
)

// Register puts the directory's routes on the network listener's mux.
func (d *Directory) Register(mux *http.ServeMux) {
	mux.HandleFunc("POST "+DirectoryHubsPath, d.handleJoin)
	mux.HandleFunc("PUT "+DirectoryCardsPath+"/{handle}", d.handlePublish)
	mux.HandleFunc("DELETE "+DirectoryCardsPath+"/{handle}", d.handleWithdraw)
	mux.HandleFunc("GET "+DirectoryCardsPath, d.handleSearch)
	mux.HandleFunc("POST "+DirectoryReportsPath, d.handleReport)
}

// refuse is a refusal to send back to the calling hub.
func refuse(status int, reason string) error {
	return &DirectoryRefusal{Status: status, Reason: reason}
}

func writeDirectoryJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func (d *Directory) fail(w http.ResponseWriter, err error) {
	if refusal, ok := IsDirectoryRefusal(err); ok {
		writeDirectoryJSON(w, refusal.Status, DirectoryReply{Status: core.EnvelopeRefused, Reason: refusal.Reason})
		return
	}
	d.log.Warn("network directory request failed", "err", err)
	writeDirectoryJSON(w, http.StatusInternalServerError, DirectoryReply{Status: "error", Reason: "the directory could not do this"})
}

// writeSigned answers with a value the directory signs, the signature in
// core.EnvelopeSignatureHeader.
func (d *Directory) writeSigned(w http.ResponseWriter, r *http.Request, value any) {
	identity, _, err := d.self(r.Context())
	if err != nil {
		d.fail(w, err)
		return
	}
	signature, err := identity.Sign(value)
	if err != nil {
		d.fail(w, err)
		return
	}
	w.Header().Set(core.EnvelopeSignatureHeader, "ed25519="+signature)
	writeDirectoryJSON(w, http.StatusOK, value)
}

// checkFresh refuses a wrapper whose time is too far from the directory's
// clock, and one whose id the hub sent before. It runs after the signature
// check, so unsigned noise is never written down.
func (d *Directory) checkFresh(ctx context.Context, request SignedRequest) error {
	now := d.now()
	if skew := now.Sub(request.SentAt); skew > core.EnvelopeClockSkew || skew < -core.EnvelopeClockSkew {
		return refuse(http.StatusUnauthorized, "the request's time is too far from the directory's clock")
	}
	fresh, err := d.store.SeeDirectoryRequest(ctx, request.HubID, request.RequestID, now, now.Add(-2*core.EnvelopeClockSkew))
	if err != nil {
		return err
	}
	if !fresh {
		return refuse(http.StatusUnauthorized, "the request was already received")
	}
	return nil
}

// authenticate checks a signed request from a hub that joined: the hub is
// known and not banned, signed with the key it joined with, and the request
// is fresh.
func (d *Directory) authenticate(ctx context.Context, request SignedRequest, header string) (*store.DirectoryHub, error) {
	hub, err := d.store.GetDirectoryHub(ctx, request.HubID)
	if err != nil {
		return nil, err
	}
	if hub == nil {
		return nil, refuse(http.StatusUnauthorized, "this hub has not joined the directory")
	}
	signPublic, err := decodeKey(hub.SignKey, ed25519.PublicKeySize)
	if err != nil {
		return nil, err
	}
	if err := VerifySignedRequest(signPublic, request, header); err != nil {
		return nil, refuse(http.StatusUnauthorized, "the request is not signed with the key the hub joined with")
	}
	if hub.BannedAt != nil {
		return nil, refuse(http.StatusForbidden, "this hub is banned from the directory")
	}
	if err := d.checkFresh(ctx, request); err != nil {
		return nil, err
	}
	return hub, nil
}

// readSigned reads and authenticates a request from a joined hub.
func (d *Directory) readSigned(r *http.Request) (*store.DirectoryHub, SignedRequest, error) {
	request, present, err := ReadSignedRequest(r)
	if err != nil {
		return nil, request, refuse(http.StatusBadRequest, err.Error())
	}
	if !present {
		return nil, request, refuse(http.StatusUnauthorized, "the request is not signed")
	}
	hub, err := d.authenticate(r.Context(), request, r.Header.Get(core.EnvelopeSignatureHeader))
	return hub, request, err
}

func (d *Directory) handleJoin(w http.ResponseWriter, r *http.Request) {
	reply, err := d.join(r)
	if err != nil {
		d.fail(w, err)
		return
	}
	d.writeSigned(w, r, reply)
}

func (d *Directory) join(r *http.Request) (DirectoryJoinReply, error) {
	ctx := r.Context()
	request, _, err := ReadSignedRequest(r)
	if err != nil {
		return DirectoryJoinReply{}, refuse(http.StatusBadRequest, err.Error())
	}
	var body DirectoryJoin
	if err := json.Unmarshal(request.Payload, &body); err != nil {
		return DirectoryJoinReply{}, refuse(http.StatusBadRequest, "the join carries no descriptor")
	}
	descriptor := body.Descriptor
	signPublic, _, err := CheckDescriptor(descriptor)
	if err != nil {
		return DirectoryJoinReply{}, refuse(http.StatusBadRequest, err.Error())
	}
	if descriptor.HubID != request.HubID {
		return DirectoryJoinReply{}, refuse(http.StatusBadRequest, "the descriptor is for another hub")
	}
	// A hub that joined is held to the keys it joined with; anything else
	// proves it holds the key it is joining with.
	existing, err := d.store.GetDirectoryHub(ctx, descriptor.HubID)
	if err != nil {
		return DirectoryJoinReply{}, err
	}
	if existing != nil && (existing.SignKey != descriptor.SignKey || existing.BoxKey != descriptor.BoxKey) {
		return DirectoryJoinReply{}, refuse(http.StatusForbidden, "this hub joined with other keys")
	}
	if err := VerifySignedRequest(signPublic, request, r.Header.Get(core.EnvelopeSignatureHeader)); err != nil {
		return DirectoryJoinReply{}, refuse(http.StatusUnauthorized, "the join is not signed with the descriptor's key")
	}
	if existing != nil && existing.BannedAt != nil {
		return DirectoryJoinReply{}, refuse(http.StatusForbidden, "this hub is banned from the directory")
	}
	if err := d.checkFresh(ctx, request); err != nil {
		return DirectoryJoinReply{}, err
	}
	now := d.now().UTC()
	joinedAt := now
	if existing != nil {
		// Joining again refreshes what the hub says about itself and needs
		// no invite.
		if err := d.store.UpdateDirectoryHubProfile(ctx, descriptor.HubID, descriptor.Name, descriptor.Endpoints, now); err != nil {
			return DirectoryJoinReply{}, err
		}
		joinedAt = existing.JoinedAt
	} else {
		code := strings.TrimSpace(body.Invite)
		if code == "" {
			return DirectoryJoinReply{}, refuse(http.StatusForbidden, "joining this directory needs an invite")
		}
		err := d.store.JoinDirectoryHub(ctx, store.DirectoryHub{
			HubID: descriptor.HubID, Name: descriptor.Name, Endpoints: descriptor.Endpoints,
			SignKey: descriptor.SignKey, BoxKey: descriptor.BoxKey,
		}, inviteHash(code), now)
		if errors.Is(err, store.ErrInviteNotUsable) {
			return DirectoryJoinReply{}, refuse(http.StatusForbidden, err.Error())
		}
		if err != nil {
			return DirectoryJoinReply{}, err
		}
		d.log.Info("a hub joined the network directory", "hub", descriptor.HubID, "name", descriptor.Name)
	}
	_, self, err := d.self(ctx)
	if err != nil {
		return DirectoryJoinReply{}, err
	}
	return DirectoryJoinReply{Status: "joined", Directory: self, HubID: descriptor.HubID, JoinedAt: joinedAt}, nil
}

func (d *Directory) handlePublish(w http.ResponseWriter, r *http.Request) {
	version, err := d.publish(r)
	if err != nil {
		d.fail(w, err)
		return
	}
	writeDirectoryJSON(w, http.StatusOK, map[string]any{"status": "published", "version": version})
}

func (d *Directory) publish(r *http.Request) (int, error) {
	hub, request, err := d.readSigned(r)
	if err != nil {
		return 0, err
	}
	handle := r.PathValue("handle")
	var body DirectoryPublish
	if err := json.Unmarshal(request.Payload, &body); err != nil || len(body.Document) == 0 {
		return 0, refuse(http.StatusBadRequest, "the request carries no card document")
	}
	if len(body.Document) > maxCardDocumentBytes {
		return 0, refuse(http.StatusRequestEntityTooLarge, "the card document is too large")
	}
	var document core.CardDocument
	if err := json.Unmarshal(body.Document, &document); err != nil {
		return 0, refuse(http.StatusBadRequest, "this is not a card document")
	}
	if err := VerifyCard(document); err != nil {
		return 0, refuse(http.StatusUnprocessableEntity, "the card does not verify: "+err.Error())
	}
	// The card must be the caller's own, signed with the keys it joined with.
	if document.Hub.HubID != hub.HubID || document.Hub.SignKey != hub.SignKey {
		return 0, refuse(http.StatusForbidden, "a hub may publish only its own cards")
	}
	if document.Hub.BoxKey != hub.BoxKey {
		return 0, refuse(http.StatusForbidden, "the card names keys the hub did not join with")
	}
	if document.Card.Handle != handle || !ValidHandle(handle) {
		return 0, refuse(http.StatusBadRequest, "the card's handle does not match the route")
	}
	stored, err := d.store.GetDirectoryCard(r.Context(), hub.HubID, handle)
	if err != nil {
		return 0, err
	}
	if stored != nil && document.Card.Version < stored.Version {
		return 0, refuse(http.StatusConflict, "the directory holds a newer version of this card ("+strconv.Itoa(stored.Version)+")")
	}
	raw, err := compactJSON(body.Document)
	if err != nil {
		return 0, refuse(http.StatusBadRequest, "this is not a card document")
	}
	searchText, skillText := cardSearchText(document.Card)
	if err := d.store.PutDirectoryCard(r.Context(), store.DirectoryCard{
		HubID: hub.HubID, Handle: handle, Version: document.Card.Version, Document: raw,
		SearchText: searchText, SkillText: skillText, UpdatedAt: d.now().UTC(),
	}); err != nil {
		return 0, err
	}
	return document.Card.Version, nil
}

func (d *Directory) handleWithdraw(w http.ResponseWriter, r *http.Request) {
	hub, _, err := d.readSigned(r)
	if err != nil {
		d.fail(w, err)
		return
	}
	// Withdrawing a card that is not listed is no error: the hub's view
	// and the directory's agree afterwards either way.
	if _, err := d.store.DeleteDirectoryCard(r.Context(), hub.HubID, r.PathValue("handle")); err != nil {
		d.fail(w, err)
		return
	}
	writeDirectoryJSON(w, http.StatusOK, DirectoryReply{Status: "withdrawn"})
}

func (d *Directory) handleSearch(w http.ResponseWriter, r *http.Request) {
	query, err := d.searchQuery(r)
	if err != nil {
		d.fail(w, err)
		return
	}
	reply, err := d.Search(r.Context(), query)
	if err != nil {
		d.fail(w, err)
		return
	}
	d.writeSigned(w, r, reply)
}

// searchQuery is the query of a signed search, or of an unsigned one when
// the operator lets anyone search.
func (d *Directory) searchQuery(r *http.Request) (DirectoryQuery, error) {
	request, present, err := ReadSignedRequest(r)
	if err != nil {
		return DirectoryQuery{}, refuse(http.StatusBadRequest, err.Error())
	}
	if !present {
		open, err := d.OpenSearch(r.Context())
		if err != nil {
			return DirectoryQuery{}, err
		}
		if !open {
			return DirectoryQuery{}, refuse(http.StatusUnauthorized, "this directory answers search for its hubs only")
		}
		values := r.URL.Query()
		limit, _ := strconv.Atoi(values.Get("limit"))
		return DirectoryQuery{Q: values.Get("q"), Skill: values.Get("skill"), Hub: values.Get("hub"),
			Handle: values.Get("handle"), Limit: limit, After: values.Get("after")}, nil
	}
	if _, err := d.authenticate(r.Context(), request, r.Header.Get(core.EnvelopeSignatureHeader)); err != nil {
		return DirectoryQuery{}, err
	}
	var query DirectoryQuery
	if len(request.Payload) > 0 {
		if err := json.Unmarshal(request.Payload, &query); err != nil {
			return DirectoryQuery{}, refuse(http.StatusBadRequest, "the search query is malformed")
		}
	}
	return query, nil
}

// Search answers a query over the cards of hubs that are not banned.
func (d *Directory) Search(ctx context.Context, query DirectoryQuery) (DirectorySearchReply, error) {
	limit := query.Limit
	if limit <= 0 {
		limit = 20
	}
	if limit > 100 {
		limit = 100
	}
	words := strings.Fields(strings.ToLower(query.Q))
	if len(words) > maxSearchWords || len(query.Q) > 500 || len(query.Skill) > 200 {
		return DirectorySearchReply{}, refuse(http.StatusBadRequest, "the search is too long")
	}
	search := store.DirectorySearch{
		Words: words, Skill: strings.ToLower(strings.TrimSpace(query.Skill)),
		HubID: strings.TrimSpace(query.Hub), Handle: strings.TrimSpace(query.Handle), Limit: limit,
	}
	if after := strings.TrimSpace(query.After); after != "" {
		hub, handle, ok := strings.Cut(after, "/")
		if !ok {
			return DirectorySearchReply{}, refuse(http.StatusBadRequest, "after is not the next of a page")
		}
		search.AfterHub, search.AfterHandle = hub, handle
	}
	cards, err := d.store.SearchDirectoryCards(ctx, search)
	if err != nil {
		return DirectorySearchReply{}, err
	}
	_, self, err := d.self(ctx)
	if err != nil {
		return DirectorySearchReply{}, err
	}
	reply := DirectorySearchReply{Directory: self.HubID, Cards: make([]DirectoryListing, 0, len(cards))}
	for _, card := range cards {
		reply.Cards = append(reply.Cards, DirectoryListing{
			HubID: card.HubID, Handle: card.Handle, Version: card.Version, Document: card.Document, UpdatedAt: card.UpdatedAt,
		})
	}
	if len(cards) == limit {
		last := cards[len(cards)-1]
		reply.Next = last.HubID + "/" + last.Handle
	}
	return reply, nil
}

func (d *Directory) handleReport(w http.ResponseWriter, r *http.Request) {
	id, err := d.report(r)
	if err != nil {
		d.fail(w, err)
		return
	}
	writeDirectoryJSON(w, http.StatusOK, map[string]string{"status": "reported", "id": id})
}

func (d *Directory) report(r *http.Request) (string, error) {
	hub, request, err := d.readSigned(r)
	if err != nil {
		return "", err
	}
	var body DirectoryReportBody
	if err := json.Unmarshal(request.Payload, &body); err != nil {
		return "", refuse(http.StatusBadRequest, "the report is malformed")
	}
	body.Reason = strings.TrimSpace(body.Reason)
	switch {
	case !core.IsHubID(body.HubID):
		return "", refuse(http.StatusBadRequest, "the report names no hub")
	case body.Handle != "" && !ValidHandle(body.Handle):
		return "", refuse(http.StatusBadRequest, "the report names no card")
	case body.Reason == "":
		return "", refuse(http.StatusBadRequest, "a report needs a reason")
	case len(body.Reason) > 2000:
		return "", refuse(http.StatusBadRequest, "the reason is too long")
	}
	report := store.DirectoryReport{
		ID: "drp_" + uuid.NewString(), ReporterHub: hub.HubID, HubID: body.HubID, Handle: body.Handle,
		Reason: body.Reason, CreatedAt: d.now().UTC(),
	}
	if err := d.store.AddDirectoryReport(r.Context(), report); err != nil {
		return "", err
	}
	return report.ID, nil
}

// --- What the directory's operator does ---

// CreateInvite issues an invite that admits one hub. The code is returned
// once; the directory keeps only its hash. A zero ttl never expires.
func (d *Directory) CreateInvite(ctx context.Context, note string, ttl time.Duration) (store.DirectoryInvite, string, error) {
	secret := make([]byte, 20)
	if _, err := rand.Read(secret); err != nil {
		return store.DirectoryInvite{}, "", err
	}
	code := "amxinv-" + strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(secret))
	now := d.now().UTC()
	invite := store.DirectoryInvite{ID: "dinv_" + uuid.NewString(), Note: strings.TrimSpace(note), CreatedAt: now}
	if ttl > 0 {
		expires := now.Add(ttl).Truncate(time.Second)
		invite.ExpiresAt = &expires
	}
	if err := d.store.CreateDirectoryInvite(ctx, invite, inviteHash(code)); err != nil {
		return store.DirectoryInvite{}, "", err
	}
	return invite, code, nil
}

// inviteHash is what the directory keeps of an invite code.
func inviteHash(code string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(code)))
	return hex.EncodeToString(sum[:])
}

// ListInvites returns every invite, without codes.
func (d *Directory) ListInvites(ctx context.Context) ([]store.DirectoryInvite, error) {
	return d.store.ListDirectoryInvites(ctx)
}

// DeleteInvite withdraws an invite.
func (d *Directory) DeleteInvite(ctx context.Context, id string) (bool, error) {
	return d.store.DeleteDirectoryInvite(ctx, id)
}

// ListHubs returns the hubs that joined, banned ones included.
func (d *Directory) ListHubs(ctx context.Context) ([]store.DirectoryHub, error) {
	return d.store.ListDirectoryHubs(ctx)
}

// SetBan bans a hub or lifts its ban. A banned hub's cards leave search at
// once and its requests are refused; its cards stay stored, so lifting the
// ban lists them again.
func (d *Directory) SetBan(ctx context.Context, hubID string, banned bool, reason string) (bool, error) {
	return d.store.SetDirectoryHubBan(ctx, hubID, banned, strings.TrimSpace(reason), d.now().UTC())
}

// ListReports returns the newest reports first.
func (d *Directory) ListReports(ctx context.Context) ([]store.DirectoryReport, error) {
	return d.store.ListDirectoryReports(ctx, 500)
}

// RemoveCard takes a card off the directory. Its hub may publish it again;
// banning the hub keeps it off.
func (d *Directory) RemoveCard(ctx context.Context, hubID, handle string) (bool, error) {
	return d.store.DeleteDirectoryCard(ctx, hubID, handle)
}

// OpenSearch reports whether anyone may search, not only joined hubs.
func (d *Directory) OpenSearch(ctx context.Context) (bool, error) {
	value, ok, err := d.store.GetSetting(ctx, openSearchSetting)
	if err != nil || !ok {
		return false, err
	}
	return value == "true", nil
}

// SetOpenSearch lets anyone search, or joined hubs only.
func (d *Directory) SetOpenSearch(ctx context.Context, open bool) error {
	return d.store.SetSetting(ctx, openSearchSetting, strconv.FormatBool(open))
}
