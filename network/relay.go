package network

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"github.com/hashicorp/yamux"

	"github.com/wangning19940904/AgentMux/core"
	"github.com/wangning19940904/AgentMux/link"
)

// The relay (design §5.5). A hub behind NAT cannot listen, so other hubs
// cannot deliver to it. When it joined a directory that relays, it holds one
// connection to the directory (RelayConnectPath) and names
// <directory>/network/v1/relay/<hub id> among its endpoints. Another hub then
// posts to that address exactly as it would to the hub itself, and the
// directory forwards each request down the held connection and the hub's
// answer back. The relay keeps nothing: a hub that is not connected is
// answered 503, which the sender retries on its usual schedule. Envelopes
// are signed by their sender and sealed to their recipient, so the relay
// learns who writes to whom and nothing else.

const (
	// RelayConnectPath is where a joined hub opens its relay connection: a
	// signed GET, upgraded to a WebSocket.
	RelayConnectPath = "/network/v1/relay/connect"
	// RelayPrefix starts the address the relay serves a hub at:
	// RelayPrefix + hub id, followed by the path the hub itself serves.
	RelayPrefix = "/network/v1/relay/"

	// relayRequestTimeout bounds one forwarded exchange.
	relayRequestTimeout = 30 * time.Second
	// relayMaxReplyBytes bounds what a hub may answer through the relay.
	relayMaxReplyBytes = 4 << 20
	// relayMaxInFlight bounds the exchanges forwarded to one hub at once.
	relayMaxInFlight = 16
)

// RelayEndpoint is the address a hub that holds a connection to a relay at
// base gives other hubs.
func RelayEndpoint(base, hubID string) string {
	return strings.TrimRight(strings.TrimSpace(base), "/") + RelayPrefix + hubID
}

// Relay is the relay role of a directory.
type Relay struct {
	directory *Directory
	log       *slog.Logger
	upgrader  websocket.Upgrader

	mu       sync.Mutex
	sessions map[string]*relaySession
}

// relaySession is one hub's held connection.
type relaySession struct {
	mux       *yamux.Session
	proxy     *httputil.ReverseProxy
	transport *http.Transport
	since     time.Time
	inFlight  chan struct{}
}

// RelayedHub is a hub connected to the relay now.
type RelayedHub struct {
	HubID string    `json:"hub_id"`
	Since time.Time `json:"since"`
}

// NewRelay makes the relay role of a directory: only hubs that joined it,
// and are not banned, may hold a connection.
func NewRelay(directory *Directory) *Relay {
	return &Relay{
		directory: directory,
		log:       directory.log,
		upgrader:  websocket.Upgrader{HandshakeTimeout: 15 * time.Second, CheckOrigin: func(*http.Request) bool { return true }},
		sessions:  map[string]*relaySession{},
	}
}

// Register puts the relay's routes on the network listener's mux.
func (r *Relay) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET "+RelayConnectPath, r.handleConnect)
	mux.HandleFunc(RelayPrefix+"{hub_id}/{rest...}", r.handleForward)
}

// Connected lists the hubs connected now.
func (r *Relay) Connected() []RelayedHub {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]RelayedHub, 0, len(r.sessions))
	for hubID, session := range r.sessions {
		out = append(out, RelayedHub{HubID: hubID, Since: session.since})
	}
	return out
}

// Disconnect closes a hub's connection, as a ban does.
func (r *Relay) Disconnect(hubID string) {
	r.mu.Lock()
	session := r.sessions[hubID]
	r.mu.Unlock()
	if session != nil {
		_ = session.mux.Close()
	}
}

func (r *Relay) handleConnect(w http.ResponseWriter, req *http.Request) {
	hub, _, err := r.directory.readSigned(req)
	if err != nil {
		r.directory.fail(w, err)
		return
	}
	ws, err := r.upgrader.Upgrade(w, req, nil)
	if err != nil {
		return
	}
	mux, err := link.MuxClient(ws)
	if err != nil {
		_ = ws.Close()
		return
	}
	session := newRelaySession(mux)
	r.attach(hub.HubID, session)
	r.log.Info("a hub connected to the relay", "hub", hub.HubID, "name", hub.Name)
	<-mux.CloseChan()
	r.detach(hub.HubID, session)
	r.log.Info("a hub left the relay", "hub", hub.HubID)
}

func newRelaySession(mux *yamux.Session) *relaySession {
	transport := &http.Transport{
		// Each stream is one connection to the hub's network listener.
		DialContext:           func(context.Context, string, string) (net.Conn, error) { return mux.Open() },
		MaxIdleConns:          relayMaxInFlight,
		MaxIdleConnsPerHost:   relayMaxInFlight,
		IdleConnTimeout:       time.Minute,
		ResponseHeaderTimeout: relayRequestTimeout,
	}
	session := &relaySession{mux: mux, transport: transport, since: time.Now(), inFlight: make(chan struct{}, relayMaxInFlight)}
	session.proxy = &httputil.ReverseProxy{
		Transport: transport,
		Rewrite: func(out *httputil.ProxyRequest) {
			// handleForward put the hub's own path in the request's URL.
			out.Out.URL.Scheme, out.Out.URL.Host, out.Out.Host = "http", "relayed-hub", "relayed-hub"
		},
		ModifyResponse: func(response *http.Response) error {
			response.Body = limitedBody{Reader: io.LimitReader(response.Body, relayMaxReplyBytes), Closer: response.Body}
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, err error) {
			writeDirectoryJSON(w, http.StatusBadGateway, DirectoryReply{Status: "unavailable", Reason: "the hub did not answer through the relay"})
		},
	}
	return session
}

type limitedBody struct {
	io.Reader
	io.Closer
}

// attach makes session the hub's connection. A hub has one: one that
// reconnects before the old connection was seen to die replaces it.
func (r *Relay) attach(hubID string, session *relaySession) {
	r.mu.Lock()
	previous := r.sessions[hubID]
	r.sessions[hubID] = session
	r.mu.Unlock()
	if previous != nil {
		_ = previous.mux.Close()
	}
}

func (r *Relay) detach(hubID string, session *relaySession) {
	r.mu.Lock()
	if r.sessions[hubID] == session {
		delete(r.sessions, hubID)
	}
	r.mu.Unlock()
	session.transport.CloseIdleConnections()
}

func (r *Relay) handleForward(w http.ResponseWriter, req *http.Request) {
	hubID := req.PathValue("hub_id")
	if !core.IsHubID(hubID) {
		writeDirectoryJSON(w, http.StatusNotFound, DirectoryReply{Status: core.EnvelopeRefused, Reason: "there is no hub at this address"})
		return
	}
	r.mu.Lock()
	session := r.sessions[hubID]
	r.mu.Unlock()
	if session == nil {
		// Not a refusal: the sender keeps the envelope and tries again.
		writeDirectoryJSON(w, http.StatusServiceUnavailable, DirectoryReply{Status: "unavailable", Reason: "the hub is not connected to the relay now"})
		return
	}
	select {
	case session.inFlight <- struct{}{}:
		defer func() { <-session.inFlight }()
	default:
		writeDirectoryJSON(w, http.StatusServiceUnavailable, DirectoryReply{Status: "unavailable", Reason: "the relay is busy for this hub; try again"})
		return
	}
	rest := "/" + req.PathValue("rest")
	ctx, cancel := context.WithTimeout(req.Context(), relayRequestTimeout)
	defer cancel()
	out := req.Clone(ctx)
	out.URL = &url.URL{Path: rest, RawQuery: req.URL.RawQuery}
	out.RequestURI = ""
	session.proxy.ServeHTTP(w, out)
}

// errRelayNotOffered is what a hub sees when a directory relays nothing.
var errRelayNotOffered = errors.New("this directory does not relay")
