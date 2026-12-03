package network

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/wangning19940904/AgentMux/core"
	"github.com/wangning19940904/AgentMux/store"
)

// DirectoryClient is a hub's side of directories: it joins them, keeps
// them in line with the hub's directory-visible cards, searches them and
// imports cards found there. It reads cards only through a CardBook.
type DirectoryClient struct {
	store *store.Store
	self  func(ctx context.Context) (*Identity, core.HubDescriptor, error)
	cards func() CardBook
	http  *http.Client
	now   func() time.Time
	log   *slog.Logger
	// syncing keeps two syncs of one directory from racing each other.
	syncing sync.Mutex
	// changed asks Run for a sync soon, after a card changed.
	changed chan struct{}
}

// DirectoryClientOptions builds a DirectoryClient. Cards returns the card
// service, or nil while there is none, which counts as no cards.
type DirectoryClientOptions struct {
	Store *store.Store
	Self  func(ctx context.Context) (*Identity, core.HubDescriptor, error)
	Cards func() CardBook
	HTTP  *http.Client
	Now   func() time.Time
	Log   *slog.Logger
}

// NewDirectoryClient makes the hub's side of directories.
func NewDirectoryClient(options DirectoryClientOptions) *DirectoryClient {
	client := &DirectoryClient{store: options.Store, self: options.Self, cards: options.Cards, http: options.HTTP,
		now: options.Now, log: options.Log, changed: make(chan struct{}, 1)}
	if client.http == nil {
		client.http = &http.Client{Timeout: 20 * time.Second}
	}
	if client.now == nil {
		client.now = time.Now
	}
	if client.log == nil {
		client.log = slog.Default()
	}
	if client.cards == nil {
		client.cards = func() CardBook { return nil }
	}
	return client
}

// ErrDirectoryNotJoined means no joined directory has the id asked for.
var ErrDirectoryNotJoined = errors.New("this hub has not joined that directory")

// ErrNoCardBook means the hub's card service is not set up.
var ErrNoCardBook = errors.New("this hub keeps no cards yet")

// DirectoryURL checks the address of a directory a person typed and returns
// it without a trailing slash.
func DirectoryURL(raw string) (string, error) {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return "", errors.New("the directory's address must be an http:// or https:// URL")
	}
	if parsed.RawQuery != "" || parsed.Fragment != "" || parsed.User != nil {
		return "", errors.New("the directory's address must not carry a query, a fragment or a user")
	}
	return strings.TrimRight(parsed.String(), "/"), nil
}

// Join joins a directory with an invite: it fetches the directory's
// descriptor, checks it, pins its keys, and sends the join signed by this
// hub. The directory signs its answer, which proves it holds the key pinned.
func (c *DirectoryClient) Join(ctx context.Context, rawURL, invite string) (*store.JoinedDirectory, error) {
	base, err := DirectoryURL(rawURL)
	if err != nil {
		return nil, err
	}
	identity, self, err := c.self(ctx)
	if err != nil {
		return nil, err
	}
	descriptor, err := c.fetchDescriptor(ctx, base)
	if err != nil {
		return nil, err
	}
	if descriptor.HubID == identity.HubID {
		return nil, errors.New("that address is this hub")
	}
	if existing, err := c.store.GetJoinedDirectoryByHub(ctx, descriptor.HubID); err != nil {
		return nil, err
	} else if existing != nil {
		return nil, fmt.Errorf("this hub already joined that directory (%s)", existing.ID)
	}
	signPublic, _, err := CheckDescriptor(descriptor)
	if err != nil {
		return nil, err
	}
	var reply DirectoryJoinReply
	err = c.call(ctx, base, signPublic, http.MethodPost, DirectoryHubsPath,
		DirectoryJoin{Descriptor: self, Invite: strings.TrimSpace(invite)}, &reply)
	if err != nil {
		return nil, err
	}
	if reply.Directory.HubID != descriptor.HubID || reply.HubID != identity.HubID {
		return nil, errors.New("the directory answered for another hub")
	}
	joined := store.JoinedDirectory{
		ID: "dir_" + uuid.NewString(), URL: base, HubID: descriptor.HubID, Name: descriptor.Name,
		Endpoints: descriptor.Endpoints, SignKey: descriptor.SignKey, BoxKey: descriptor.BoxKey, JoinedAt: c.now().UTC(),
	}
	if err := c.store.SaveJoinedDirectory(ctx, joined); err != nil {
		return nil, err
	}
	return &joined, nil
}

// fetchDescriptor reads GET /network/v1/hub. It takes a bare descriptor or
// one wrapped with a signature ({"descriptor"|"hub": …, "signature": …}),
// and checks the signature when there is one.
func (c *DirectoryClient) fetchDescriptor(ctx context.Context, base string) (core.HubDescriptor, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, base+HubPath, nil)
	if err != nil {
		return core.HubDescriptor{}, err
	}
	response, err := c.http.Do(request)
	if err != nil {
		return core.HubDescriptor{}, fmt.Errorf("the directory cannot be reached: %w", err)
	}
	defer response.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(response.Body, 64<<10))
	if err != nil {
		return core.HubDescriptor{}, err
	}
	if response.StatusCode != http.StatusOK {
		return core.HubDescriptor{}, fmt.Errorf("the directory did not describe itself (%d)", response.StatusCode)
	}
	var wrapped struct {
		Descriptor *core.HubDescriptor `json:"descriptor"`
		Hub        *core.HubDescriptor `json:"hub"`
		Signature  string              `json:"signature"`
	}
	if err := json.Unmarshal(raw, &wrapped); err != nil {
		return core.HubDescriptor{}, errors.New("the directory's description is not JSON")
	}
	var descriptor core.HubDescriptor
	switch {
	case wrapped.Descriptor != nil:
		descriptor = *wrapped.Descriptor
	case wrapped.Hub != nil:
		descriptor = *wrapped.Hub
	default:
		if err := json.Unmarshal(raw, &descriptor); err != nil {
			return core.HubDescriptor{}, errors.New("the directory's description is not a hub descriptor")
		}
	}
	signPublic, _, err := CheckDescriptor(descriptor)
	if err != nil {
		return core.HubDescriptor{}, fmt.Errorf("the directory's description does not check: %w", err)
	}
	if wrapped.Signature != "" {
		if err := Verify(signPublic, descriptor, wrapped.Signature); err != nil {
			return core.HubDescriptor{}, errors.New("the directory's description is not signed by its key")
		}
	}
	return descriptor, nil
}

// call sends one signed request to a directory and decodes its answer into
// out. When pinned is set the answer must carry the directory's signature by
// that key.
func (c *DirectoryClient) call(ctx context.Context, base string, pinned []byte, method, path string, payload, out any) error {
	identity, _, err := c.self(ctx)
	if err != nil {
		return err
	}
	signed, signature, err := identity.NewSignedRequest(method, path, payload, c.now())
	if err != nil {
		return err
	}
	var request *http.Request
	if method == http.MethodGet {
		request, err = http.NewRequestWithContext(ctx, method, base+path+searchQueryString(payload), nil)
		if err != nil {
			return err
		}
		header, err := encodeSignedRequestHeader(signed)
		if err != nil {
			return err
		}
		request.Header.Set(DirectoryRequestHeader, header)
	} else {
		body, err := json.Marshal(signed)
		if err != nil {
			return err
		}
		request, err = http.NewRequestWithContext(ctx, method, base+path, bytes.NewReader(body))
		if err != nil {
			return err
		}
		request.Header.Set("Content-Type", "application/json")
	}
	request.Header.Set(core.EnvelopeSignatureHeader, signature)
	response, err := c.http.Do(request)
	if err != nil {
		return fmt.Errorf("the directory cannot be reached: %w", err)
	}
	defer response.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(response.Body, 16<<20))
	if err != nil {
		return err
	}
	if response.StatusCode < 200 || response.StatusCode > 299 {
		var reply DirectoryReply
		_ = json.Unmarshal(raw, &reply)
		return &DirectoryRefusal{Status: response.StatusCode, Reason: reply.Reason}
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return errors.New("the directory's answer is malformed")
	}
	if pinned != nil {
		header := response.Header.Get(core.EnvelopeSignatureHeader)
		signature, found := strings.CutPrefix(strings.TrimSpace(header), "ed25519=")
		if !found {
			return errors.New("the directory's answer is not signed")
		}
		if err := Verify(pinned, out, signature); err != nil {
			return errors.New("the directory's answer is not signed by the key this hub pinned")
		}
	}
	return nil
}

// searchQueryString repeats a search's query in the URL, for logs and
// proxies; the directory reads the signed copy.
func searchQueryString(payload any) string {
	query, ok := payload.(DirectoryQuery)
	if !ok {
		return ""
	}
	values := url.Values{}
	for key, value := range map[string]string{"q": query.Q, "skill": query.Skill, "hub": query.Hub,
		"handle": query.Handle, "after": query.After} {
		if value != "" {
			values.Set(key, value)
		}
	}
	if query.Limit > 0 {
		values.Set("limit", fmt.Sprint(query.Limit))
	}
	if len(values) == 0 {
		return ""
	}
	return "?" + values.Encode()
}

func (c *DirectoryClient) joined(ctx context.Context, id string) (*store.JoinedDirectory, []byte, error) {
	directory, err := c.store.GetJoinedDirectory(ctx, id)
	if err != nil {
		return nil, nil, err
	}
	if directory == nil {
		return nil, nil, ErrDirectoryNotJoined
	}
	signPublic, err := decodeKey(directory.SignKey, 32)
	if err != nil {
		return nil, nil, fmt.Errorf("the directory's pinned key: %w", err)
	}
	return directory, signPublic, nil
}

// List returns the directories this hub joined.
func (c *DirectoryClient) List(ctx context.Context) ([]store.JoinedDirectory, error) {
	return c.store.ListJoinedDirectories(ctx)
}

// Leave withdraws this hub's cards from a directory, as far as it answers,
// and forgets it.
func (c *DirectoryClient) Leave(ctx context.Context, id string) error {
	directory, _, err := c.joined(ctx, id)
	if err != nil {
		return err
	}
	c.syncing.Lock()
	defer c.syncing.Unlock()
	publications, err := c.store.ListDirectoryPublications(ctx, id)
	if err != nil {
		return err
	}
	for _, publication := range publications {
		if err := c.withdraw(ctx, *directory, publication.Handle); err != nil {
			c.log.Warn("a card could not be withdrawn from a directory being left", "directory", id,
				"handle", publication.Handle, "err", err)
		}
	}
	_, err = c.store.DeleteJoinedDirectory(ctx, id)
	return err
}

// DirectorySyncResult says what one sync changed.
type DirectorySyncResult struct {
	DirectoryID string   `json:"directory_id"`
	Published   []string `json:"published"`
	Withdrawn   []string `json:"withdrawn"`
	Unchanged   int      `json:"unchanged"`
	Errors      []string `json:"errors,omitempty"`
}

// Sync brings every joined directory in line with this hub's cards.
func (c *DirectoryClient) Sync(ctx context.Context) error {
	directories, err := c.store.ListJoinedDirectories(ctx)
	if err != nil {
		return err
	}
	var failed []string
	for _, directory := range directories {
		result, err := c.SyncDirectory(ctx, directory.ID)
		if err != nil {
			failed = append(failed, directory.ID+": "+err.Error())
		} else if len(result.Errors) > 0 {
			failed = append(failed, directory.ID+": "+strings.Join(result.Errors, "; "))
		}
	}
	if len(failed) > 0 {
		return errors.New(strings.Join(failed, "\n"))
	}
	return nil
}

// SyncDirectory brings one directory in line with this hub's cards: every
// card whose visibility is directory, and that names this directory or no
// directory at all, is published there; one whose version or document
// changed is published again; and one that stopped being directory-visible
// or is gone is withdrawn.
func (c *DirectoryClient) SyncDirectory(ctx context.Context, id string) (DirectorySyncResult, error) {
	result := DirectorySyncResult{DirectoryID: id, Published: []string{}, Withdrawn: []string{}}
	directory, _, err := c.joined(ctx, id)
	if err != nil {
		return result, err
	}
	c.syncing.Lock()
	defer c.syncing.Unlock()
	wanted, err := c.wantedCards(ctx, id)
	if err != nil {
		c.recordSync(ctx, id, err.Error())
		return result, err
	}
	publications, err := c.store.ListDirectoryPublications(ctx, id)
	if err != nil {
		return result, err
	}
	published := map[string]store.DirectoryPublication{}
	for _, publication := range publications {
		published[publication.Handle] = publication
	}
	book := c.cards()
	for _, card := range wanted {
		document, err := book.Document(ctx, card)
		if err != nil {
			result.Errors = append(result.Errors, card.Handle+": "+err.Error())
			continue
		}
		digest, err := documentDigest(document)
		if err != nil {
			result.Errors = append(result.Errors, card.Handle+": "+err.Error())
			continue
		}
		if previous, ok := published[card.Handle]; ok && previous.CardID == card.ID &&
			previous.Version == card.Version && previous.Digest == digest {
			result.Unchanged++
			continue
		}
		if err := c.publish(ctx, *directory, document); err != nil {
			result.Errors = append(result.Errors, card.Handle+": "+err.Error())
			continue
		}
		if err := c.store.SaveDirectoryPublication(ctx, store.DirectoryPublication{
			DirectoryID: id, Handle: card.Handle, CardID: card.ID, Version: card.Version, Digest: digest,
			PublishedAt: c.now().UTC(),
		}); err != nil {
			return result, err
		}
		result.Published = append(result.Published, card.Handle)
	}
	for handle := range published {
		if _, still := wanted[handle]; still {
			continue
		}
		if err := c.withdraw(ctx, *directory, handle); err != nil {
			result.Errors = append(result.Errors, handle+": "+err.Error())
			continue
		}
		if err := c.store.DeleteDirectoryPublication(ctx, id, handle); err != nil {
			return result, err
		}
		result.Withdrawn = append(result.Withdrawn, handle)
	}
	c.recordSync(ctx, id, strings.Join(result.Errors, "; "))
	return result, nil
}

func (c *DirectoryClient) recordSync(ctx context.Context, id, lastError string) {
	if err := c.store.SetJoinedDirectorySync(ctx, id, c.now().UTC(), lastError); err != nil {
		c.log.Warn("a directory sync could not be recorded", "directory", id, "err", err)
	}
}

// wantedCards are this hub's cards that belong on a directory, by handle.
func (c *DirectoryClient) wantedCards(ctx context.Context, directoryID string) (map[string]core.Card, error) {
	wanted := map[string]core.Card{}
	book := c.cards()
	if book == nil {
		return wanted, nil
	}
	cards, err := book.ListLocalCards(ctx)
	if err != nil {
		return nil, err
	}
	for _, card := range cards {
		if card.Visibility != core.CardVisibilityDirectory || !ValidHandle(card.Handle) {
			continue
		}
		if len(card.Directories) > 0 && !containsString(card.Directories, directoryID) {
			continue
		}
		wanted[card.Handle] = card
	}
	return wanted, nil
}

func containsString(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

// documentDigest says whether a card's document changed in what a directory
// shows: the card, and the hub's name, addresses and keys. The time the
// descriptor was issued and the signature change on every signing and are
// left out.
func documentDigest(document core.CardDocument) (string, error) {
	hub := document.Hub
	hub.IssuedAt = time.Time{}
	canonical, err := Canonical(struct {
		Hub  core.HubDescriptor `json:"hub"`
		Card core.PublicCard    `json:"card"`
	}{hub, document.Card})
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(canonical)
	return hex.EncodeToString(sum[:]), nil
}

func (c *DirectoryClient) publish(ctx context.Context, directory store.JoinedDirectory, document core.CardDocument) error {
	raw, err := json.Marshal(document)
	if err != nil {
		return err
	}
	return c.call(ctx, directory.URL, nil, http.MethodPut, DirectoryCardsPath+"/"+url.PathEscape(document.Card.Handle),
		DirectoryPublish{Document: raw}, nil)
}

func (c *DirectoryClient) withdraw(ctx context.Context, directory store.JoinedDirectory, handle string) error {
	return c.call(ctx, directory.URL, nil, http.MethodDelete, DirectoryCardsPath+"/"+url.PathEscape(handle), struct{}{}, nil)
}

// Report tells a directory about a card, or with no handle a hub.
func (c *DirectoryClient) Report(ctx context.Context, directoryID string, report DirectoryReportBody) error {
	directory, _, err := c.joined(ctx, directoryID)
	if err != nil {
		return err
	}
	return c.call(ctx, directory.URL, nil, http.MethodPost, DirectoryReportsPath, report, nil)
}

// DirectorySearchResult is one card a directory listed, checked here.
type DirectorySearchResult struct {
	DirectoryID   string `json:"directory_id"`
	DirectoryName string `json:"directory_name,omitempty"`
	HubID         string `json:"hub_id"`
	Handle        string `json:"handle"`
	Address       string `json:"address"`
	// Fingerprint is the fingerprint of the key that signed the card.
	Fingerprint string            `json:"fingerprint"`
	Document    core.CardDocument `json:"document"`
	UpdatedAt   time.Time         `json:"updated_at"`
}

// DirectorySearchFailure is a directory that could not be searched.
type DirectorySearchFailure struct {
	DirectoryID string `json:"directory_id"`
	Error       string `json:"error"`
}

// DirectorySearchResults is the answer of every directory asked.
type DirectorySearchResults struct {
	Results []DirectorySearchResult `json:"results"`
	// Dropped counts listings whose card did not verify.
	Dropped int `json:"dropped"`
	// Next is, per directory, where its next page starts.
	Next   map[string]string        `json:"next,omitempty"`
	Errors []DirectorySearchFailure `json:"errors,omitempty"`
}

// Search asks the joined directories, or only directoryID when it is set,
// and returns the cards whose signatures check. A listing whose document
// does not verify, or is not the card the directory says it is, is dropped:
// the directory is trusted to list, never about a card's content.
func (c *DirectoryClient) Search(ctx context.Context, query DirectoryQuery, directoryID string) (DirectorySearchResults, error) {
	results := DirectorySearchResults{Results: []DirectorySearchResult{}, Next: map[string]string{}}
	var directories []store.JoinedDirectory
	if directoryID != "" {
		directory, _, err := c.joined(ctx, directoryID)
		if err != nil {
			return results, err
		}
		directories = []store.JoinedDirectory{*directory}
	} else {
		var err error
		if directories, err = c.store.ListJoinedDirectories(ctx); err != nil {
			return results, err
		}
	}
	for _, directory := range directories {
		reply, err := c.searchOne(ctx, directory, query)
		if err != nil {
			results.Errors = append(results.Errors, DirectorySearchFailure{DirectoryID: directory.ID, Error: err.Error()})
			continue
		}
		for _, listing := range reply.Cards {
			document, ok := checkListing(listing)
			if !ok {
				results.Dropped++
				continue
			}
			signPublic, _, _ := CheckDescriptor(document.Hub)
			results.Results = append(results.Results, DirectorySearchResult{
				DirectoryID: directory.ID, DirectoryName: directory.Name, HubID: listing.HubID, Handle: listing.Handle,
				Address: document.Card.Address(listing.HubID), Fingerprint: Fingerprint(signPublic),
				Document: document, UpdatedAt: listing.UpdatedAt,
			})
		}
		if reply.Next != "" {
			results.Next[directory.ID] = reply.Next
		}
	}
	return results, nil
}

func (c *DirectoryClient) searchOne(ctx context.Context, directory store.JoinedDirectory, query DirectoryQuery) (DirectorySearchReply, error) {
	signPublic, err := decodeKey(directory.SignKey, 32)
	if err != nil {
		return DirectorySearchReply{}, err
	}
	var reply DirectorySearchReply
	if err := c.call(ctx, directory.URL, signPublic, http.MethodGet, DirectoryCardsPath, query, &reply); err != nil {
		return DirectorySearchReply{}, err
	}
	if reply.Directory != directory.HubID {
		return DirectorySearchReply{}, errors.New("the answer came from another directory")
	}
	return reply, nil
}

// checkListing verifies a listed card and that it is the card listed.
func checkListing(listing DirectoryListing) (core.CardDocument, bool) {
	var document core.CardDocument
	if err := json.Unmarshal(listing.Document, &document); err != nil {
		return document, false
	}
	if VerifyCard(document) != nil {
		return document, false
	}
	if document.Hub.HubID != listing.HubID || document.Card.Handle != listing.Handle {
		return document, false
	}
	return document, true
}

// Import fetches one card from a directory, verifies it and keeps it as a
// remote card that came from that directory. importedBy is the account
// that asked, empty for an administrator.
func (c *DirectoryClient) Import(ctx context.Context, directoryID, hubID, handle, importedBy string) (*core.RemoteCard, error) {
	book := c.cards()
	if book == nil {
		return nil, ErrNoCardBook
	}
	if !core.IsHubID(hubID) || !ValidHandle(handle) {
		return nil, errors.New("name the card by its hub id and handle")
	}
	directory, _, err := c.joined(ctx, directoryID)
	if err != nil {
		return nil, err
	}
	reply, err := c.searchOne(ctx, *directory, DirectoryQuery{Hub: hubID, Handle: handle, Limit: 1})
	if err != nil {
		return nil, err
	}
	for _, listing := range reply.Cards {
		if listing.HubID != hubID || listing.Handle != handle {
			continue
		}
		document, ok := checkListing(listing)
		if !ok {
			return nil, errors.New("the directory's copy of that card does not verify")
		}
		return book.SaveRemoteCard(ctx, document, core.RemoteCardFromDirectory+":"+directory.ID, importedBy)
	}
	return nil, errors.New("the directory does not list that card")
}

// Run syncs every joined directory now and then until ctx ends.
// directoryChangeSettle is how long Run waits after a card changed before it
// publishes, so several edits in a row go out in one sync.
const directoryChangeSettle = 2 * time.Second

// CardsChanged tells Run that a card was created, edited or removed, so the
// joined directories hear of it within seconds instead of at the next
// periodic sync.
func (c *DirectoryClient) CardsChanged() {
	select {
	case c.changed <- struct{}{}:
	default:
	}
}

func (c *DirectoryClient) Run(ctx context.Context, first, every time.Duration) {
	timer := time.NewTimer(first)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		case <-c.changed:
			// Let a burst of edits settle, then publish them together.
			select {
			case <-ctx.Done():
				return
			case <-time.After(directoryChangeSettle):
			}
		}
		if err := c.Sync(ctx); err != nil && ctx.Err() == nil {
			c.log.Warn("network directory sync", "err", err)
		}
		timer.Reset(every)
	}
}
