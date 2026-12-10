package link

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/rand/v2"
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
)

const (
	minBackoff     = time.Second
	maxBackoff     = time.Minute
	stableDuration = 30 * time.Second
)

// Dialer opens a connection to the hub by some other route than the network,
// such as an SSH tunnel. The address the caller would have dialed is ignored.
type Dialer func(ctx context.Context) (net.Conn, error)

// Pair exchanges a join token's one-time code for this device's membership.
func Pair(ctx context.Context, join JoinToken, info core.DeviceInfo) (State, error) {
	return PairVia(ctx, join, info, nil)
}

// PairVia pairs like Pair, reaching the hub through dial when it is not nil.
func PairVia(ctx context.Context, join JoinToken, info core.DeviceInfo, dial Dialer) (State, error) {
	body, _ := json.Marshal(pairRequest{Code: join.Code, Info: info})
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, join.HubURL+PairPath, bytes.NewReader(body))
	if err != nil {
		return State{}, err
	}
	request.Header.Set("Content-Type", "application/json")
	client := &http.Client{
		Timeout:   30 * time.Second,
		Transport: &http.Transport{Proxy: http.ProxyFromEnvironment, TLSClientConfig: clientTLS(join.Fingerprint)},
	}
	if dial != nil {
		transport := client.Transport.(*http.Transport)
		transport.Proxy = nil
		transport.DialContext = func(ctx context.Context, _, _ string) (net.Conn, error) { return dial(ctx) }
	}
	defer client.CloseIdleConnections()
	response, err := client.Do(request)
	if err != nil {
		return State{}, fmt.Errorf("reach the hub at %s: %w", join.HubURL, err)
	}
	defer response.Body.Close()
	payload, _ := io.ReadAll(io.LimitReader(response.Body, pairBodyLimit))
	if response.StatusCode != http.StatusOK {
		return State{}, fmt.Errorf("the hub refused to pair: %s", linkErrorMessage(payload, response.StatusCode))
	}
	var paired pairResponse
	if err := json.Unmarshal(payload, &paired); err != nil || paired.Token == "" {
		return State{}, errors.New("the hub's pairing answer could not be read; is this address an AgentMux hub?")
	}
	return State{
		HubURL: join.HubURL, Fingerprint: join.Fingerprint, DeviceID: paired.DeviceID,
		Token: paired.Token, Name: paired.Name, JoinedAt: time.Now().UTC(),
	}, nil
}

func linkErrorMessage(payload []byte, status int) string {
	var envelope struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(payload, &envelope) == nil && envelope.Error != "" {
		return envelope.Error
	}
	return http.StatusText(status)
}

// ClientStatus is a node's view of its connection to the hub.
type ClientStatus struct {
	HubURL    string     `json:"hub_url"`
	DeviceID  string     `json:"device_id"`
	Name      string     `json:"name,omitempty"`
	Connected bool       `json:"connected"`
	Since     *time.Time `json:"since,omitempty"`
	Revoked   bool       `json:"revoked,omitempty"`
	LastError string     `json:"last_error,omitempty"`
	// Reports is what this node has sent the hub about itself.
	Reports []ReportStatus `json:"reports,omitempty"`
}

// Client keeps a node connected to its hub and serves the hub's requests.
type Client struct {
	State State
	Info  core.DeviceInfo
	// Handler answers the hub. LocalAPIHandler is the usual one.
	Handler http.Handler
	Log     *slog.Logger
	// Reports are what the node tells the hub about itself. Nil means
	// DefaultReports; an empty list reports nothing.
	Reports        []Report
	ReportInterval time.Duration
	// Dial, when set, opens the connection to the hub instead of the
	// network (State.Via names the route).
	Dial Dialer
	// ConnectPath is where the connection is opened; empty means
	// ConnectPath. The hub front door (hubfront) takes a primary machine's
	// connection at its own path.
	ConnectPath string

	mu           sync.Mutex
	status       ClientStatus
	reportStatus reportStatuses
	session      *yamux.Session
	// started is when Run began. attached is closed and replaced whenever
	// a connection to the hub is made; nil until something waits for one.
	started  time.Time
	attached chan struct{}
}

// StartedAt is when the client began connecting, or zero before Run.
func (c *Client) StartedAt() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.started
}

// Connected reports whether the node has a connection to the hub now.
func (c *Client) Connected() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.session != nil && !c.session.IsClosed()
}

// WaitConnected waits until the node has a connection to the hub, and
// reports whether it got one before ctx ended.
func (c *Client) WaitConnected(ctx context.Context) bool {
	for {
		c.mu.Lock()
		session := c.session
		if c.attached == nil {
			c.attached = make(chan struct{})
		}
		attached := c.attached
		c.mu.Unlock()
		if session != nil && !session.IsClosed() {
			return true
		}
		select {
		case <-attached:
		case <-ctx.Done():
			return false
		}
	}
}

// Uplink returns an HTTP client whose requests travel up the link to the
// hub, which answers them knowing which device asked. Requests fail with
// ErrOffline while the node is not connected. Use any host in the URL.
func (c *Client) Uplink() *http.Client {
	return &http.Client{Timeout: time.Minute, Transport: &http.Transport{
		Proxy: nil, DisableKeepAlives: true,
		DialContext: func(context.Context, string, string) (net.Conn, error) {
			c.mu.Lock()
			session := c.session
			c.mu.Unlock()
			if session == nil {
				return nil, ErrOffline
			}
			return session.Open()
		},
	}}
}

// Status reports whether the node is connected now.
func (c *Client) Status() ClientStatus {
	c.mu.Lock()
	defer c.mu.Unlock()
	status := c.status
	status.HubURL, status.DeviceID, status.Name = c.State.HubURL, c.State.DeviceID, c.State.Name
	status.Reports = c.reportStatusList()
	return status
}

func (c *Client) setStatus(update func(*ClientStatus)) {
	c.mu.Lock()
	update(&c.status)
	c.mu.Unlock()
}

// Run connects and reconnects until ctx ends or the hub revokes the device.
func (c *Client) Run(ctx context.Context) error {
	if c.Log == nil {
		c.Log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	c.mu.Lock()
	c.started = time.Now()
	c.mu.Unlock()
	backoff := minBackoff
	for {
		started := time.Now()
		err := c.connect(ctx)
		c.setStatus(func(status *ClientStatus) {
			status.Connected, status.Since = false, nil
			if err != nil {
				status.LastError = err.Error()
			}
		})
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if errors.Is(err, ErrRevoked) {
			c.setStatus(func(status *ClientStatus) { status.Revoked = true })
			c.Log.Warn("hub link stopped: the hub no longer accepts this device", "hub", c.State.HubURL)
			return err
		}
		if time.Since(started) >= stableDuration {
			backoff = minBackoff
		}
		c.Log.Warn("hub link lost; reconnecting", "hub", c.State.HubURL, "in", backoff.String(), "err", err)
		// Jitter keeps a hub restart from being met by every node at once.
		wait := time.Duration(float64(backoff) * (0.5 + rand.Float64()/2))
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(wait):
		}
		backoff = min(backoff*2, maxBackoff)
	}
}

func (c *Client) connect(ctx context.Context) error {
	path := c.ConnectPath
	if path == "" {
		path = ConnectPath
	}
	target, err := url.Parse(c.State.HubURL + path)
	if err != nil {
		return err
	}
	if target.Scheme == "https" {
		target.Scheme = "wss"
	} else {
		target.Scheme = "ws"
	}
	dialer := websocket.Dialer{
		Proxy: http.ProxyFromEnvironment, HandshakeTimeout: 20 * time.Second,
		TLSClientConfig: clientTLS(c.State.Fingerprint),
	}
	if c.Dial != nil {
		dial := c.Dial
		dialer.Proxy = nil
		dialer.NetDialContext = func(ctx context.Context, _, _ string) (net.Conn, error) { return dial(ctx) }
	}
	header := http.Header{}
	header.Set("Authorization", "Bearer "+c.State.Token)
	header.Set(headerProtocol, ProtocolVersion)
	header.Set(headerInfo, encodeInfo(c.Info))
	ws, response, err := dialer.DialContext(ctx, target.String(), header)
	if err != nil {
		if response != nil {
			payload, _ := io.ReadAll(io.LimitReader(response.Body, pairBodyLimit))
			_ = response.Body.Close()
			if response.StatusCode == http.StatusUnauthorized {
				return ErrRevoked
			}
			return fmt.Errorf("the hub answered %d: %s", response.StatusCode, linkErrorMessage(payload, response.StatusCode))
		}
		return err
	}
	return c.serveSession(ctx, ws)
}

// serveSession serves the hub over one connection until it ends. From here on
// it does not matter who dialed: this node (connect) or the hub, reaching a
// node that listens (PassiveNode). Either way the node is the multiplexer's
// server: it answers the streams the hub opens and opens its own uplink
// streams to the hub.
func (c *Client) serveSession(ctx context.Context, ws *websocket.Conn) error {
	if c.Log == nil {
		c.Log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	session, err := yamux.Server(&wsStream{ws: ws}, muxConfig())
	if err != nil {
		_ = ws.Close()
		return err
	}
	now := time.Now()
	c.setStatus(func(status *ClientStatus) {
		status.Connected, status.Since, status.LastError, status.Revoked = true, &now, "", false
	})
	c.Log.Info("hub link connected", "hub", c.State.HubURL, "device", c.State.DeviceID)
	c.mu.Lock()
	c.session = session
	if c.attached != nil {
		close(c.attached)
		c.attached = nil
	}
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		if c.session == session {
			c.session = nil
		}
		c.mu.Unlock()
	}()

	// Each stream the hub opens is one connection to this server.
	server := &http.Server{Handler: c.Handler, ReadHeaderTimeout: 30 * time.Second}
	stop := context.AfterFunc(ctx, func() { _ = session.Close() })
	defer stop()
	// Reporting lasts as long as this connection: a new connection starts
	// again from what the hub then holds.
	reportCtx, stopReports := context.WithCancel(ctx)
	reported := make(chan struct{})
	go func() {
		defer close(reported)
		c.report(reportCtx, session)
	}()
	err = server.Serve(session)
	stopReports()
	_ = server.Close()
	_ = session.Close()
	<-reported
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err == nil || errors.Is(err, http.ErrServerClosed) {
		err = errors.New("the connection closed")
	}
	return err
}

// LoopbackAddr is where a server listening on addr answers on this machine:
// a listen-on-everything host becomes loopback.
func LoopbackAddr(addr string) string {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return addr
	}
	if ip := net.ParseIP(host); host == "" || (ip != nil && ip.IsUnspecified()) {
		host = "127.0.0.1"
	}
	return net.JoinHostPort(host, port)
}

// LocalAPIHandler forwards the hub's requests to this node's own API on addr.
// The hub does not hold the node's API token: the node adds it here, so a hub
// reaches the node only while the node chooses to stay connected.
func LocalAPIHandler(addr, token string) http.Handler {
	target := &url.URL{Scheme: "http", Host: addr}
	proxy := &httputil.ReverseProxy{
		Transport:     &http.Transport{Proxy: nil, MaxIdleConnsPerHost: 8, IdleConnTimeout: 60 * time.Second},
		FlushInterval: -1,
		Rewrite: func(request *httputil.ProxyRequest) {
			request.SetURL(target)
			request.Out.Host = addr
			request.Out.Header.Del("Cookie")
			// Observability has its own credentials, which the caller carries.
			if !strings.HasPrefix(request.Out.URL.Path, "/api/v1/observability/") {
				request.Out.Header.Del("Authorization")
				if token != "" {
					request.Out.Header.Set("Authorization", "Bearer "+token)
				}
			}
			request.Out.Header.Set("X-AgentMux-Hub-Link", "1")
			// The desktop marker makes a machine answer as its own device
			// account; a forwarded request acts with the token above
			// instead. Observability keeps it for its native session.
			if !strings.HasPrefix(request.Out.URL.Path, "/api/v1/observability/") {
				request.Out.Header.Del("X-AgentMux-Desktop")
			}
		},
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, err error) {
			writeLinkError(w, http.StatusBadGateway, "this device's AgentMux API did not answer: "+err.Error())
		},
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/api/") && !strings.HasPrefix(r.URL.Path, "/v1/") {
			writeLinkError(w, http.StatusNotFound, "only the AgentMux API is reachable through the hub link")
			return
		}
		proxy.ServeHTTP(w, r)
	})
}
