package network

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/wangning19940904/AgentMux/core"
)

// The A2A gateway (docs/architecture/agent-network.md §9, core/a2a.go). It
// serves the agents whose cards have A2A on, at core.A2APath + handle on the
// network listener: the A2A Agent Card, and the JSON-RPC methods message/send,
// tasks/get and tasks/cancel of A2A 0.3. A request becomes mail from the
// caller its key stands for; the agent's reply to that caller completes the
// task.

// A2AProtocolVersion is the version of A2A the gateway speaks.
const A2AProtocolVersion = "0.3.0"

// A2ACardExtension carries what an AgentMux card says that A2A has no field
// for (design §4.3).
const A2ACardExtension = "https://agentmux.dev/ext/card/v1"

const (
	a2aSecretPrefix = "amxa2a_"
	// a2aWait is how long message/send waits for the agent's answer before it
	// returns the task as working. It stays under the listener's write timeout.
	a2aWait           = 25 * time.Second
	a2aTaskScan       = 50
	maxA2AKeyNameRune = 80
	maxA2AKeysPerCard = 32
)

// A2AStore is the part of the store the gateway keeps keys, tasks and the
// callers' contacts in.
type A2AStore interface {
	InsertA2AKey(context.Context, core.A2AKey) error
	GetA2AKey(context.Context, string) (*core.A2AKey, error)
	GetA2AKeyBySecretHash(context.Context, string) (*core.A2AKey, error)
	ListA2AKeys(ctx context.Context, cardID string) ([]core.A2AKey, error)
	RevokeA2AKey(ctx context.Context, id string, at time.Time) error
	TouchA2AKey(ctx context.Context, id string, at time.Time) error
	SaveA2ATask(context.Context, core.A2ATask) error
	GetA2ATask(context.Context, string) (*core.A2ATask, error)
	ListA2ATasks(ctx context.Context, keyID string, limit int) ([]core.A2ATask, error)

	UpsertMailContact(context.Context, core.MailContact) error
	GetMailContact(ctx context.Context, a, b string) (*core.MailContact, error)
	DeleteMailContact(context.Context, string) error
	SetNetworkContactPolicy(context.Context, core.NetworkContactPolicy) error
}

// A2AMail sends a caller's request to the agent behind a card. A Refusal
// (core.IsMailRefusal) is final.
type A2AMail interface {
	Send(ctx context.Context, from, to, text string) (core.MailMessage, error)
}

// A2AOptions holds the gateway's collaborators.
type A2AOptions struct {
	Store A2AStore
	Cards CardBook
	// Enabled reports whether the agent behind a card has A2A on.
	Enabled func(ctx context.Context, card core.Card) bool
	// BaseURL is where callers reach the network listener, without a trailing
	// slash, or "" when the hub does not know. The gateway then names the
	// address the caller used.
	BaseURL func(ctx context.Context) string
	Log     *slog.Logger
	Now     func() time.Time
}

// A2A is the gateway.
type A2A struct {
	store   A2AStore
	cards   CardBook
	enabled func(context.Context, core.Card) bool
	baseURL func(context.Context) string
	log     *slog.Logger
	now     func() time.Time

	mu      sync.Mutex
	mail    A2AMail
	waiters map[string][]chan struct{}
}

// NewA2A makes the gateway.
func NewA2A(options A2AOptions) *A2A {
	a := &A2A{
		store: options.Store, cards: options.Cards, enabled: options.Enabled, baseURL: options.BaseURL,
		log: options.Log, now: options.Now, waiters: map[string][]chan struct{}{},
	}
	if a.log == nil {
		a.log = slog.Default()
	}
	if a.now == nil {
		a.now = time.Now
	}
	if a.enabled == nil {
		a.enabled = func(context.Context, core.Card) bool { return false }
	}
	if a.baseURL == nil {
		a.baseURL = func(context.Context) string { return "" }
	}
	return a
}

// SetMail connects the mailbox.
func (a *A2A) SetMail(mail A2AMail) {
	a.mu.Lock()
	a.mail = mail
	a.mu.Unlock()
}

func (a *A2A) mailbox() A2AMail {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.mail
}

// URL is a card's A2A address: what callers point an A2A client at. It is ""
// when the hub knows no address to give.
func (a *A2A) URL(ctx context.Context, handle string) string {
	return A2AURL(a.baseURL(ctx), handle)
}

// A2AURL is a card's A2A address under a listener's base URL.
func A2AURL(base, handle string) string {
	base = strings.TrimRight(strings.TrimSpace(base), "/")
	if base == "" || handle == "" {
		return ""
	}
	return base + core.A2APath + handle
}

// Enabled reports whether a card is served over A2A now.
func (a *A2A) Enabled(ctx context.Context, card core.Card) bool {
	return card.Kind == core.CardKindAgent && card.Subject != "" && a.enabled(ctx, card)
}

// ---------------------------------------------------------------- keys

// IssueKey makes a key for a caller of a card's agent and returns it with its
// secret, which is not kept. The caller gets an accepted contact with the
// agent, under the grant the owner chose.
func (a *A2A) IssueKey(ctx context.Context, card core.Card, name, grant, by string) (core.A2AKey, string, error) {
	if card.Kind != core.CardKindAgent || card.Subject == "" {
		return core.A2AKey{}, "", problem("only an agent's card has A2A keys")
	}
	name = clip(strings.TrimSpace(name), maxA2AKeyNameRune)
	if name == "" {
		return core.A2AKey{}, "", problem("a key needs a name: who it is for")
	}
	switch grant = strings.TrimSpace(grant); grant {
	case "":
		grant = core.GrantAsk
	case core.GrantAsk, core.GrantDelegate:
	default:
		return core.A2AKey{}, "", problem("a key grants ask or delegate")
	}
	existing, err := a.store.ListA2AKeys(ctx, card.ID)
	if err != nil {
		return core.A2AKey{}, "", err
	}
	active := 0
	for _, key := range existing {
		if key.RevokedAt == nil {
			active++
		}
	}
	if active >= maxA2AKeysPerCard {
		return core.A2AKey{}, "", problem("a card has at most %d keys; revoke one first", maxA2AKeysPerCard)
	}
	id, err := randomText(10, hex.EncodeToString)
	if err != nil {
		return core.A2AKey{}, "", err
	}
	secretPart, err := randomText(32, base64.RawURLEncoding.EncodeToString)
	if err != nil {
		return core.A2AKey{}, "", err
	}
	secret := a2aSecretPrefix + secretPart
	now := a.now().UTC()
	key := core.A2AKey{
		ID: core.A2ACallerPrefix + id, CardID: card.ID, Name: name, Grant: grant, SecretHash: secretHash(secret),
		Hint: secret[len(secret)-4:], CreatedBy: by, CreatedAt: now,
	}
	if err := a.store.InsertA2AKey(ctx, key); err != nil {
		return core.A2AKey{}, "", err
	}
	if err := a.grantContact(ctx, card, key); err != nil {
		return core.A2AKey{}, "", err
	}
	return key, secret, nil
}

// grantContact lets a key's caller and the card's agent write to each other.
func (a *A2A) grantContact(ctx context.Context, card core.Card, key core.A2AKey) error {
	now := a.now().UTC()
	caller := key.Address()
	contact := core.MailContact{
		ID: "mct_" + uuid.NewString(), A: card.Subject, AName: card.Name, B: caller, BName: callerName(key),
		Status: core.MailContactAccepted, RequestedBy: key.CreatedBy, CreatedAt: now, AcceptedAt: &now,
	}
	if contact.B < contact.A {
		contact.A, contact.AName, contact.B, contact.BName = contact.B, contact.BName, contact.A, contact.AName
	}
	if err := a.store.UpsertMailContact(ctx, contact); err != nil {
		return err
	}
	return a.store.SetNetworkContactPolicy(ctx, core.NetworkContactPolicy{
		Local: card.Subject, Remote: caller, Grant: key.Grant, UpdatedBy: key.CreatedBy, UpdatedAt: now,
	})
}

// Keys lists a card's keys, revoked ones too.
func (a *A2A) Keys(ctx context.Context, cardID string) ([]core.A2AKey, error) {
	return a.store.ListA2AKeys(ctx, cardID)
}

// RevokeKey stops a key of a card from working and ends its caller's contact.
func (a *A2A) RevokeKey(ctx context.Context, card core.Card, keyID string) error {
	key, err := a.store.GetA2AKey(ctx, keyID)
	if err != nil {
		return err
	}
	if key == nil || key.CardID != card.ID {
		return ErrNotFound
	}
	if err := a.store.RevokeA2AKey(ctx, key.ID, a.now().UTC()); err != nil {
		return err
	}
	if contact, err := a.store.GetMailContact(ctx, card.Subject, key.Address()); err != nil {
		return err
	} else if contact != nil {
		return a.store.DeleteMailContact(ctx, contact.ID)
	}
	return nil
}

// Parties lists the callers of the keys that work, as the mailbox's directory
// lists parties. Each is its own owner, so the network's controls apply to it
// as to any party of another owner.
func (a *A2A) Parties(ctx context.Context) ([]core.MailParty, error) {
	keys, err := a.store.ListA2AKeys(ctx, "")
	if err != nil {
		return nil, err
	}
	out := []core.MailParty{}
	for _, key := range keys {
		if key.RevokedAt != nil {
			continue
		}
		out = append(out, core.MailParty{
			Address: key.Address(), Kind: core.MailPartyAgent, Name: callerName(key),
			Description: "A caller that reaches an agent over A2A with a key its owner issued.",
			Machine:     "A2A", Owner: "a2a:" + key.ID, OwnerName: key.Name, Online: true,
		})
	}
	return out, nil
}

func callerName(key core.A2AKey) string { return key.Name + " (A2A)" }

func secretHash(secret string) string {
	digest := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(digest[:])
}

func randomText(size int, encode func([]byte) string) (string, error) {
	buf := make([]byte, size)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return encode(buf), nil
}

// ------------------------------------------------------------ answers

// MailAgents is how the mailbox hands a message to an agent of this machine.
type MailAgents interface {
	ReceiveMail(ctx context.Context, agentID string, message core.MailMessage) error
}

// Agents puts the gateway in front of this machine's agents: mail to an A2A
// caller is an answer for the gateway, and everything else goes to next.
func (a *A2A) Agents(next MailAgents) MailAgents { return a2aAgents{gateway: a, next: next} }

type a2aAgents struct {
	gateway *A2A
	next    MailAgents
}

func (g a2aAgents) ReceiveMail(ctx context.Context, agentID string, message core.MailMessage) error {
	if strings.HasPrefix(agentID, core.A2ACallerPrefix) {
		return g.gateway.Receive(ctx, agentID, message)
	}
	if g.next == nil {
		return errors.New("agents are not running on this machine")
	}
	return g.next.ReceiveMail(ctx, agentID, message)
}

// Receive takes mail for the caller of a key: the agent answering its oldest
// open task, which completes it. Mail with no open task is added to the
// caller's latest task, where tasks/get shows it.
func (a *A2A) Receive(ctx context.Context, keyID string, message core.MailMessage) error {
	key, err := a.store.GetA2AKey(ctx, keyID)
	if err != nil {
		return err
	}
	if key == nil || key.RevokedAt != nil {
		return core.RefuseMail("the A2A key %s no longer works", keyID)
	}
	card, err := a.cards.LocalCard(ctx, key.CardID)
	if err != nil {
		return err
	}
	if card == nil || card.Subject != message.From {
		return core.RefuseMail("an A2A caller takes answers only from the agent its key is for")
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	tasks, err := a.store.ListA2ATasks(ctx, key.ID, a2aTaskScan)
	if err != nil {
		return err
	}
	if len(tasks) == 0 {
		a.log.Info("a2a: an answer arrived with no task to put it in", "key", key.ID, "message", message.ID)
		return nil
	}
	task := tasks[len(tasks)-1]
	for _, candidate := range tasks {
		if candidate.State == core.A2AStateSubmitted || candidate.State == core.A2AStateWorking {
			task = candidate
			break
		}
	}
	for _, turn := range task.History {
		if turn.MessageID == message.ID {
			return nil
		}
	}
	now := a.now().UTC()
	task.History = append(task.History, core.A2AMessage{Role: core.A2ARoleAgent, MessageID: message.ID, Text: message.Text, At: now})
	if !core.A2ATaskFinal(task.State) {
		task.State = core.A2AStateCompleted
	}
	task.UpdatedAt = now
	if err := a.store.SaveA2ATask(ctx, task); err != nil {
		return err
	}
	a.wakeLocked(task.ID)
	return nil
}

func (a *A2A) waitFor(taskID string) (<-chan struct{}, func()) {
	ch := make(chan struct{})
	a.mu.Lock()
	a.waiters[taskID] = append(a.waiters[taskID], ch)
	a.mu.Unlock()
	return ch, func() {
		a.mu.Lock()
		defer a.mu.Unlock()
		waiting := a.waiters[taskID]
		if index := slices.Index(waiting, ch); index >= 0 {
			a.waiters[taskID] = slices.Delete(waiting, index, index+1)
		}
		if len(a.waiters[taskID]) == 0 {
			delete(a.waiters, taskID)
		}
	}
}

func (a *A2A) wakeLocked(taskID string) {
	for _, ch := range a.waiters[taskID] {
		close(ch)
	}
	delete(a.waiters, taskID)
}

// ---------------------------------------------------------- the protocol

// Register puts the gateway's routes on the network listener's mux.
func (a *A2A) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET "+core.A2APath+"{handle}"+core.A2AAgentCardPath, a.handleAgentCard)
	// The path A2A clients before 0.3 read the Agent Card from.
	mux.HandleFunc("GET "+core.A2APath+"{handle}/.well-known/agent.json", a.handleAgentCard)
	mux.HandleFunc("POST "+core.A2APath+"{handle}", a.handleRPC)
}

// servedCard finds the card a request names, when it is served over A2A.
func (a *A2A) servedCard(ctx context.Context, handle string) (*core.Card, error) {
	card, err := a.cards.LocalCardByHandle(ctx, handle)
	if err != nil || card == nil || !a.Enabled(ctx, *card) {
		return nil, err
	}
	return card, nil
}

func (a *A2A) handleAgentCard(w http.ResponseWriter, r *http.Request) {
	card, err := a.servedCard(r.Context(), r.PathValue("handle"))
	if err != nil {
		writeDirectoryJSON(w, http.StatusInternalServerError, map[string]string{"error": "the agent could not be read"})
		return
	}
	if card == nil {
		writeDirectoryJSON(w, http.StatusNotFound, map[string]string{"error": "not found"})
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeDirectoryJSON(w, http.StatusOK, a.AgentCard(r.Context(), *card, requestBase(r)))
}

// requestBase is the base URL a request reached the listener at.
func requestBase(r *http.Request) string {
	scheme := "http"
	if r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
		scheme = "https"
	}
	return scheme + "://" + r.Host
}

// A2AAgentCard is the A2A Agent Card of a card's agent.
type A2AAgentCard struct {
	ProtocolVersion    string                       `json:"protocolVersion"`
	Name               string                       `json:"name"`
	Description        string                       `json:"description"`
	URL                string                       `json:"url"`
	PreferredTransport string                       `json:"preferredTransport"`
	Version            string                       `json:"version"`
	IconURL            string                       `json:"iconUrl,omitempty"`
	Capabilities       a2aCapabilities              `json:"capabilities"`
	SecuritySchemes    map[string]a2aSecurityScheme `json:"securitySchemes"`
	Security           []map[string][]string        `json:"security"`
	DefaultInputModes  []string                     `json:"defaultInputModes"`
	DefaultOutputModes []string                     `json:"defaultOutputModes"`
	Skills             []a2aSkill                   `json:"skills"`
}

type a2aCapabilities struct {
	Streaming              bool           `json:"streaming"`
	PushNotifications      bool           `json:"pushNotifications"`
	StateTransitionHistory bool           `json:"stateTransitionHistory"`
	Extensions             []a2aExtension `json:"extensions,omitempty"`
}

type a2aExtension struct {
	URI         string         `json:"uri"`
	Description string         `json:"description,omitempty"`
	Required    bool           `json:"required"`
	Params      map[string]any `json:"params,omitempty"`
}

type a2aSecurityScheme struct {
	Type        string `json:"type"`
	Scheme      string `json:"scheme"`
	Description string `json:"description,omitempty"`
}

type a2aSkill struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Tags        []string `json:"tags"`
	Examples    []string `json:"examples,omitempty"`
}

// AgentCard describes a card's agent the way A2A clients read it. base is
// where the caller reached the listener, used when the hub knows no address.
func (a *A2A) AgentCard(ctx context.Context, card core.Card, base string) A2AAgentCard {
	url := a.URL(ctx, card.Handle)
	if url == "" {
		url = A2AURL(base, card.Handle)
	}
	description := card.Description
	if description == "" {
		description = card.Name + ", an agent on AgentMux."
	}
	skills := []a2aSkill{}
	for _, skill := range card.Skills {
		tags := skill.Tags
		if tags == nil {
			tags = []string{}
		}
		skills = append(skills, a2aSkill{
			ID: skill.ID, Name: skill.Name, Description: firstNonEmpty(skill.Description, skill.Name), Tags: tags, Examples: skill.Examples,
		})
	}
	if len(skills) == 0 {
		skills = append(skills, a2aSkill{ID: "ask", Name: "Ask " + card.Name, Description: description, Tags: []string{"agentmux"}})
	}
	params := map[string]any{"handle": card.Handle, "accepts": card.Accepts, "inbound_mode": card.InboundMode}
	if card.OwnerName != "" {
		params["owner_name"] = card.OwnerName
	}
	if contacts := otherContacts(card.Contacts, url); len(contacts) > 0 {
		params["contacts"] = contacts
	}
	icon := ""
	if strings.HasPrefix(card.Avatar, "https://") || strings.HasPrefix(card.Avatar, "http://") {
		icon = card.Avatar
	}
	return A2AAgentCard{
		ProtocolVersion: A2AProtocolVersion, Name: card.Name, Description: description, URL: url,
		PreferredTransport: "JSONRPC", Version: strconv.Itoa(max(card.Version, 1)), IconURL: icon,
		Capabilities: a2aCapabilities{Extensions: []a2aExtension{{
			URI: A2ACardExtension, Description: "The AgentMux card this agent is published with.", Params: params,
		}}},
		SecuritySchemes: map[string]a2aSecurityScheme{"bearer": {
			Type: "http", Scheme: "bearer", Description: "A key the agent's owner issued to you.",
		}},
		Security:          []map[string][]string{{"bearer": {}}},
		DefaultInputModes: []string{"text/plain"}, DefaultOutputModes: []string{"text/plain"},
		Skills: skills,
	}
}

// otherContacts are a card's contact methods besides its A2A address.
func otherContacts(contacts []core.CardContact, url string) []core.CardContact {
	out := []core.CardContact{}
	for _, method := range contacts {
		if method.Kind == core.ContactA2A && method.Value == url {
			continue
		}
		out = append(out, method)
	}
	return out
}

// JSON-RPC 2.0 and the A2A error codes.
const (
	rpcParseError          = -32700
	rpcInvalidRequest      = -32600
	rpcMethodNotFound      = -32601
	rpcInvalidParams       = -32602
	rpcInternalError       = -32603
	a2aTaskNotFound        = -32001
	a2aTaskNotCancelable   = -32002
	a2aPushNotSupported    = -32003
	a2aUnsupportedOp       = -32004
	a2aContentNotSupported = -32005
)

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e *rpcError) Error() string { return e.Message }

func rpcFail(code int, message string) *rpcError { return &rpcError{Code: code, Message: message} }

func writeRPC(w http.ResponseWriter, status int, id json.RawMessage, result any, failure *rpcError) {
	if len(id) == 0 {
		id = json.RawMessage("null")
	}
	body := map[string]any{"jsonrpc": "2.0", "id": id}
	if failure != nil {
		body["error"] = failure
	} else {
		body["result"] = result
	}
	w.Header().Set("Cache-Control", "no-store")
	writeDirectoryJSON(w, status, body)
}

func (a *A2A) handleRPC(w http.ResponseWriter, r *http.Request) {
	var request rpcRequest
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		writeRPC(w, http.StatusOK, nil, nil, rpcFail(rpcParseError, "the body is not a JSON-RPC request"))
		return
	}
	if request.JSONRPC != "2.0" || request.Method == "" {
		writeRPC(w, http.StatusOK, request.ID, nil, rpcFail(rpcInvalidRequest, "a JSON-RPC 2.0 request needs jsonrpc \"2.0\" and a method"))
		return
	}
	ctx := r.Context()
	card, err := a.servedCard(ctx, r.PathValue("handle"))
	if err != nil {
		writeRPC(w, http.StatusOK, request.ID, nil, rpcFail(rpcInternalError, "the agent could not be read"))
		return
	}
	if card == nil {
		writeRPC(w, http.StatusNotFound, request.ID, nil, rpcFail(rpcMethodNotFound, "there is no A2A agent here"))
		return
	}
	key, err := a.authenticate(ctx, *card, r.Header.Get("Authorization"))
	if err != nil {
		writeRPC(w, http.StatusOK, request.ID, nil, rpcFail(rpcInternalError, "the key could not be checked"))
		return
	}
	if key == nil {
		w.Header().Set("WWW-Authenticate", `Bearer realm="agentmux-a2a"`)
		writeRPC(w, http.StatusUnauthorized, request.ID, nil, rpcFail(rpcInvalidRequest, "send a key this agent's owner issued as Authorization: Bearer <key>"))
		return
	}
	var result any
	var failure *rpcError
	switch request.Method {
	case "message/send":
		result, failure = a.sendMessage(ctx, *card, *key, request.Params)
	case "tasks/get":
		result, failure = a.getTask(ctx, *key, request.Params)
	case "tasks/cancel":
		result, failure = a.cancelTask(ctx, *key, request.Params)
	case "message/stream", "tasks/resubscribe":
		failure = rpcFail(a2aUnsupportedOp, "this agent does not stream; use message/send and tasks/get")
	case "tasks/pushNotificationConfig/set", "tasks/pushNotificationConfig/get",
		"tasks/pushNotificationConfig/list", "tasks/pushNotificationConfig/delete":
		failure = rpcFail(a2aPushNotSupported, "this agent does not send push notifications; poll with tasks/get")
	default:
		failure = rpcFail(rpcMethodNotFound, "unknown method "+strconv.Quote(request.Method))
	}
	writeRPC(w, http.StatusOK, request.ID, result, failure)
}

// authenticate finds the working key of a card a bearer secret belongs to,
// or nil.
func (a *A2A) authenticate(ctx context.Context, card core.Card, header string) (*core.A2AKey, error) {
	scheme, secret, found := strings.Cut(strings.TrimSpace(header), " ")
	if !found || !strings.EqualFold(scheme, "bearer") || !strings.HasPrefix(strings.TrimSpace(secret), a2aSecretPrefix) {
		return nil, nil
	}
	key, err := a.store.GetA2AKeyBySecretHash(ctx, secretHash(strings.TrimSpace(secret)))
	if err != nil || key == nil || key.RevokedAt != nil || key.CardID != card.ID {
		return nil, err
	}
	if err := a.store.TouchA2AKey(ctx, key.ID, a.now().UTC()); err != nil {
		a.log.Warn("a2a: record a key's use", "key", key.ID, "err", err)
	}
	return key, nil
}

// a2aPart is one part of an A2A message. The gateway reads text and data
// parts; a file part is refused.
type a2aPart struct {
	Kind string          `json:"kind"`
	Text string          `json:"text,omitempty"`
	Data json.RawMessage `json:"data,omitempty"`
	File json.RawMessage `json:"file,omitempty"`
}

type a2aMessage struct {
	Kind      string    `json:"kind"`
	Role      string    `json:"role"`
	MessageID string    `json:"messageId"`
	Parts     []a2aPart `json:"parts"`
	TaskID    string    `json:"taskId,omitempty"`
	ContextID string    `json:"contextId,omitempty"`
}

type a2aSendParams struct {
	Message       a2aMessage `json:"message"`
	Configuration *struct {
		Blocking      *bool `json:"blocking"`
		HistoryLength *int  `json:"historyLength"`
	} `json:"configuration"`
}

func messageText(message a2aMessage) (string, *rpcError) {
	var texts []string
	for _, part := range message.Parts {
		switch {
		case part.Kind == "text" || (part.Kind == "" && part.Text != ""):
			if text := strings.TrimSpace(part.Text); text != "" {
				texts = append(texts, text)
			}
		case part.Kind == "data":
			if len(part.Data) > 0 {
				texts = append(texts, string(part.Data))
			}
		case part.Kind == "file":
			return "", rpcFail(a2aContentNotSupported, "this agent reads text and data parts, not files")
		}
	}
	text := strings.Join(texts, "\n\n")
	if text == "" {
		return "", rpcFail(rpcInvalidParams, "the message needs a text part")
	}
	return text, nil
}

func (a *A2A) sendMessage(ctx context.Context, card core.Card, key core.A2AKey, raw json.RawMessage) (any, *rpcError) {
	var params a2aSendParams
	if err := json.Unmarshal(raw, &params); err != nil {
		return nil, rpcFail(rpcInvalidParams, "params is not a MessageSendParams")
	}
	text, failure := messageText(params.Message)
	if failure != nil {
		return nil, failure
	}
	if params.Message.TaskID != "" {
		task, err := a.ownTask(ctx, key, params.Message.TaskID)
		if err != nil {
			return nil, rpcFail(rpcInternalError, "the task could not be read")
		}
		if task == nil {
			return nil, rpcFail(a2aTaskNotFound, "there is no task "+params.Message.TaskID)
		}
		if core.A2ATaskFinal(task.State) {
			return nil, rpcFail(rpcInvalidParams, "task "+task.ID+" is "+task.State+"; send a new message with its contextId to go on")
		}
		return nil, rpcFail(rpcInvalidParams, "task "+task.ID+" is still working; wait for it with tasks/get")
	}
	mail := a.mailbox()
	if mail == nil {
		return nil, rpcFail(rpcInternalError, "this hub cannot carry messages now")
	}
	now := a.now().UTC()
	contextID := strings.TrimSpace(params.Message.ContextID)
	if contextID == "" {
		contextID = uuid.NewString()
	}
	messageID := firstNonEmpty(strings.TrimSpace(params.Message.MessageID), uuid.NewString())
	task := core.A2ATask{
		ID: uuid.NewString(), ContextID: contextID, KeyID: key.ID, CardID: card.ID, State: core.A2AStateSubmitted,
		History:   []core.A2AMessage{{Role: core.A2ARoleUser, MessageID: messageID, Text: text, At: now}},
		CreatedAt: now, UpdatedAt: now,
	}
	if err := a.store.SaveA2ATask(ctx, task); err != nil {
		return nil, rpcFail(rpcInternalError, "the task could not be kept")
	}
	woken, stop := a.waitFor(task.ID)
	defer stop()
	sent, err := mail.Send(ctx, key.Address(), card.Subject, text)
	a.mu.Lock()
	if stored, readErr := a.store.GetA2ATask(ctx, task.ID); readErr == nil && stored != nil {
		task = *stored
	}
	switch {
	case err != nil && core.IsMailRefusal(err):
		task.State, task.Reason = core.A2AStateRejected, err.Error()
	case err != nil:
		a.log.Warn("a2a: send a request to an agent", "card", card.Handle, "err", err)
		task.State, task.Reason = core.A2AStateFailed, "the request could not be passed to the agent; try again later"
	case task.State == core.A2AStateSubmitted:
		task.State, task.MailID = core.A2AStateWorking, sent.ID
	default:
		task.MailID = sent.ID
	}
	task.UpdatedAt = a.now().UTC()
	saveErr := a.store.SaveA2ATask(ctx, task)
	a.mu.Unlock()
	if saveErr != nil {
		return nil, rpcFail(rpcInternalError, "the task could not be kept")
	}
	blocking := params.Configuration == nil || params.Configuration.Blocking == nil || *params.Configuration.Blocking
	if blocking && task.State == core.A2AStateWorking {
		timer := time.NewTimer(a2aWait)
		select {
		case <-woken:
		case <-timer.C:
		case <-ctx.Done():
		}
		timer.Stop()
		if stored, err := a.store.GetA2ATask(context.WithoutCancel(ctx), task.ID); err == nil && stored != nil {
			task = *stored
		}
	}
	return renderTask(task, historyLength(params)), nil
}

func historyLength(params a2aSendParams) int {
	if params.Configuration == nil || params.Configuration.HistoryLength == nil {
		return -1
	}
	return *params.Configuration.HistoryLength
}

type a2aTaskParams struct {
	ID            string `json:"id"`
	HistoryLength *int   `json:"historyLength"`
}

func (a *A2A) ownTask(ctx context.Context, key core.A2AKey, id string) (*core.A2ATask, error) {
	task, err := a.store.GetA2ATask(ctx, id)
	if err != nil || task == nil || task.KeyID != key.ID {
		return nil, err
	}
	return task, nil
}

func (a *A2A) getTask(ctx context.Context, key core.A2AKey, raw json.RawMessage) (any, *rpcError) {
	var params a2aTaskParams
	if err := json.Unmarshal(raw, &params); err != nil || params.ID == "" {
		return nil, rpcFail(rpcInvalidParams, "params needs the task's id")
	}
	task, err := a.ownTask(ctx, key, params.ID)
	if err != nil {
		return nil, rpcFail(rpcInternalError, "the task could not be read")
	}
	if task == nil {
		return nil, rpcFail(a2aTaskNotFound, "there is no task "+params.ID)
	}
	length := -1
	if params.HistoryLength != nil {
		length = *params.HistoryLength
	}
	return renderTask(*task, length), nil
}

func (a *A2A) cancelTask(ctx context.Context, key core.A2AKey, raw json.RawMessage) (any, *rpcError) {
	var params a2aTaskParams
	if err := json.Unmarshal(raw, &params); err != nil || params.ID == "" {
		return nil, rpcFail(rpcInvalidParams, "params needs the task's id")
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	task, err := a.ownTask(ctx, key, params.ID)
	if err != nil {
		return nil, rpcFail(rpcInternalError, "the task could not be read")
	}
	if task == nil {
		return nil, rpcFail(a2aTaskNotFound, "there is no task "+params.ID)
	}
	if core.A2ATaskFinal(task.State) {
		return nil, rpcFail(a2aTaskNotCancelable, "task "+task.ID+" is already "+task.State)
	}
	// The agent may still answer; its answer is added to the task.
	task.State, task.Reason, task.UpdatedAt = core.A2AStateCanceled, "canceled by the caller", a.now().UTC()
	if err := a.store.SaveA2ATask(ctx, *task); err != nil {
		return nil, rpcFail(rpcInternalError, "the task could not be kept")
	}
	a.wakeLocked(task.ID)
	return renderTask(*task, -1), nil
}

// renderTask writes a task the way A2A 0.3 does. Each answer of the agent is
// an artifact, and the latest is the status message. historyLength below
// zero keeps the whole history.
func renderTask(task core.A2ATask, historyLength int) map[string]any {
	message := func(turn core.A2AMessage) map[string]any {
		return map[string]any{
			"kind": "message", "role": turn.Role, "messageId": turn.MessageID,
			"parts": []map[string]any{{"kind": "text", "text": turn.Text}}, "taskId": task.ID, "contextId": task.ContextID,
		}
	}
	history := []map[string]any{}
	artifacts := []map[string]any{}
	var answer *core.A2AMessage
	for index, turn := range task.History {
		history = append(history, message(turn))
		if turn.Role == core.A2ARoleAgent {
			answer = &task.History[index]
			artifacts = append(artifacts, map[string]any{
				"artifactId": turn.MessageID, "name": "answer",
				"parts": []map[string]any{{"kind": "text", "text": turn.Text}},
			})
		}
	}
	if historyLength >= 0 && len(history) > historyLength {
		history = history[len(history)-historyLength:]
	}
	status := map[string]any{"state": task.State, "timestamp": task.UpdatedAt.UTC().Format(time.RFC3339Nano)}
	switch {
	case task.Reason != "" && (task.State == core.A2AStateRejected || task.State == core.A2AStateFailed || task.State == core.A2AStateCanceled):
		status["message"] = message(core.A2AMessage{Role: core.A2ARoleAgent, MessageID: task.ID + "-status", Text: task.Reason})
	case answer != nil:
		status["message"] = message(*answer)
	}
	out := map[string]any{"kind": "task", "id": task.ID, "contextId": task.ContextID, "status": status, "history": history}
	if len(artifacts) > 0 {
		out["artifacts"] = artifacts
	}
	return out
}
