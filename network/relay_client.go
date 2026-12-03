package network

import (
	"context"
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

	"github.com/gorilla/websocket"

	"github.com/wangning19940904/AgentMux/core"
	"github.com/wangning19940904/AgentMux/link"
	"github.com/wangning19940904/AgentMux/store"
)

// relaySetting names the joined directory whose relay this hub receives
// through; empty or missing, it uses none.
const relaySetting = "network.relay.directory"

const (
	relayRetryFirst = 5 * time.Second
	relayRetryMax   = time.Minute
	relayIdleCheck  = 30 * time.Second
)

// RelayStatus is what the Console shows of the relay a hub uses.
type RelayStatus struct {
	DirectoryID string     `json:"directory_id,omitempty"`
	Endpoint    string     `json:"endpoint,omitempty"`
	Connected   bool       `json:"connected"`
	Since       *time.Time `json:"since,omitempty"`
	LastError   string     `json:"last_error,omitempty"`
}

// RelayClient keeps this hub's connection to a directory's relay and serves
// the hub's network listener routes over it, so other hubs reach it although
// it cannot listen.
type RelayClient struct {
	store   *store.Store
	self    func(ctx context.Context) (*Identity, core.HubDescriptor, error)
	handler func() http.Handler
	dialer  *websocket.Dialer
	now     func() time.Time
	log     *slog.Logger
	changed chan struct{}
	// onEndpoint is told when the relay address this hub gives others
	// changes, so its cards can be published again.
	onEndpoint func()

	mu     sync.Mutex
	status RelayStatus
	cancel context.CancelFunc
}

// RelayClientOptions builds a RelayClient. Handler is the hub's network
// listener mux; the relay serves it whether or not the hub also listens.
type RelayClientOptions struct {
	Store      *store.Store
	Self       func(ctx context.Context) (*Identity, core.HubDescriptor, error)
	Handler    func() http.Handler
	Dialer     *websocket.Dialer
	Now        func() time.Time
	Log        *slog.Logger
	OnEndpoint func()
}

// NewRelayClient makes the hub's relay client.
func NewRelayClient(options RelayClientOptions) *RelayClient {
	client := &RelayClient{store: options.Store, self: options.Self, handler: options.Handler, dialer: options.Dialer,
		now: options.Now, log: options.Log, onEndpoint: options.OnEndpoint, changed: make(chan struct{}, 1)}
	if client.dialer == nil {
		client.dialer = &websocket.Dialer{Proxy: http.ProxyFromEnvironment, HandshakeTimeout: 15 * time.Second}
	}
	if client.now == nil {
		client.now = time.Now
	}
	if client.log == nil {
		client.log = slog.Default()
	}
	return client
}

// Use makes the relay of a joined directory the one this hub receives
// through, or none for an empty id. It takes effect at once.
func (c *RelayClient) Use(ctx context.Context, directoryID string) error {
	directoryID = strings.TrimSpace(directoryID)
	if directoryID != "" {
		directory, err := c.store.GetJoinedDirectory(ctx, directoryID)
		if err != nil {
			return err
		}
		if directory == nil {
			return problem("this hub has not joined directory %q", directoryID)
		}
	}
	if err := c.store.SetSetting(ctx, relaySetting, directoryID); err != nil {
		return err
	}
	c.mu.Lock()
	if c.cancel != nil {
		c.cancel()
	}
	c.status = RelayStatus{DirectoryID: directoryID}
	c.mu.Unlock()
	select {
	case c.changed <- struct{}{}:
	default:
	}
	if c.onEndpoint != nil {
		c.onEndpoint()
	}
	return nil
}

// Using is the joined directory whose relay this hub uses, if any.
func (c *RelayClient) Using(ctx context.Context) (string, error) {
	value, _, err := c.store.GetSetting(ctx, relaySetting)
	return strings.TrimSpace(value), err
}

// Endpoint is the relay address this hub gives other hubs, or "" when it
// uses no relay. It is given while the connection is down too: a sender
// then hears 503 and tries again later.
func (c *RelayClient) Endpoint(ctx context.Context, hubID string) string {
	directoryID, err := c.Using(ctx)
	if err != nil || directoryID == "" {
		return ""
	}
	directory, err := c.store.GetJoinedDirectory(ctx, directoryID)
	if err != nil || directory == nil {
		return ""
	}
	return RelayEndpoint(directory.URL, hubID)
}

// Status says which relay the hub uses and whether it is connected.
func (c *RelayClient) Status() RelayStatus {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.status
}

// Run keeps the connection to the chosen relay until ctx ends.
func (c *RelayClient) Run(ctx context.Context) {
	delay := relayRetryFirst
	for ctx.Err() == nil {
		directoryID, err := c.Using(ctx)
		if err != nil || directoryID == "" {
			c.wait(ctx, relayIdleCheck)
			continue
		}
		runCtx, cancel := context.WithCancel(ctx)
		c.mu.Lock()
		c.cancel = cancel
		c.mu.Unlock()
		connected, err := c.connect(runCtx, directoryID)
		cancel()
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			c.setStatus(func(status *RelayStatus) {
				status.Connected, status.Since, status.LastError = false, nil, err.Error()
			})
			c.log.Warn("network relay connection", "directory", directoryID, "err", err)
		}
		if connected {
			delay = relayRetryFirst
		}
		c.wait(ctx, delay)
		delay = min(delay*2, relayRetryMax)
	}
}

func (c *RelayClient) wait(ctx context.Context, delay time.Duration) {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
	case <-timer.C:
	case <-c.changed:
	}
}

func (c *RelayClient) setStatus(change func(*RelayStatus)) {
	c.mu.Lock()
	change(&c.status)
	c.mu.Unlock()
}

// connect dials the relay and serves the hub over it until the connection
// ends. connected reports whether it got as far as serving.
func (c *RelayClient) connect(ctx context.Context, directoryID string) (connected bool, err error) {
	directory, err := c.store.GetJoinedDirectory(ctx, directoryID)
	if err != nil {
		return false, err
	}
	if directory == nil {
		return false, fmt.Errorf("this hub left directory %s", directoryID)
	}
	target, err := relayConnectURL(directory.URL)
	if err != nil {
		return false, err
	}
	identity, _, err := c.self(ctx)
	if err != nil {
		return false, err
	}
	signed, signature, err := identity.NewSignedRequest(http.MethodGet, RelayConnectPath, nil, c.now())
	if err != nil {
		return false, err
	}
	header, err := encodeSignedRequestHeader(signed)
	if err != nil {
		return false, err
	}
	headers := http.Header{}
	headers.Set(DirectoryRequestHeader, header)
	headers.Set(core.EnvelopeSignatureHeader, signature)
	ws, response, err := c.dialer.DialContext(ctx, target, headers)
	if err != nil {
		if response != nil {
			defer response.Body.Close()
			raw, _ := io.ReadAll(io.LimitReader(response.Body, 4<<10))
			if response.StatusCode == http.StatusNotFound || response.StatusCode == http.StatusMethodNotAllowed {
				return false, errRelayNotOffered
			}
			return false, relayRefusal(response.StatusCode, raw)
		}
		return false, fmt.Errorf("the relay cannot be reached: %w", err)
	}
	session, err := link.MuxServer(ws)
	if err != nil {
		_ = ws.Close()
		return false, err
	}
	now := c.now()
	c.setStatus(func(status *RelayStatus) {
		status.DirectoryID, status.Endpoint = directoryID, RelayEndpoint(directory.URL, identity.HubID)
		status.Connected, status.Since, status.LastError = true, &now, ""
	})
	c.log.Info("network relay connected", "directory", directoryID, "url", directory.URL)
	server := &http.Server{
		Handler:           http.MaxBytesHandler(c.handler(), maxRelayedRequestBytes),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       2 * time.Minute,
		MaxHeaderBytes:    16 << 10,
	}
	stop := context.AfterFunc(ctx, func() { _ = session.Close() })
	defer stop()
	err = server.Serve(session)
	_ = session.Close()
	c.setStatus(func(status *RelayStatus) { status.Connected, status.Since = false, nil })
	if ctx.Err() != nil || errors.Is(err, http.ErrServerClosed) {
		return true, nil
	}
	return true, fmt.Errorf("the relay connection ended: %w", err)
}

// maxRelayedRequestBytes matches what the network listener accepts.
const maxRelayedRequestBytes = 1 << 20

func relayConnectURL(base string) (string, error) {
	parsed, err := url.Parse(strings.TrimSpace(base))
	if err != nil || parsed.Host == "" {
		return "", fmt.Errorf("%q is not a directory address", base)
	}
	switch parsed.Scheme {
	case "http":
		parsed.Scheme = "ws"
	case "https":
		parsed.Scheme = "wss"
	default:
		return "", fmt.Errorf("%q is not an http or https address", base)
	}
	parsed.Path = strings.TrimRight(parsed.Path, "/") + RelayConnectPath
	parsed.RawQuery = ""
	return parsed.String(), nil
}

func relayRefusal(status int, raw []byte) error {
	reason := strings.TrimSpace(string(raw))
	var reply DirectoryReply
	if jsonErr := json.Unmarshal(raw, &reply); jsonErr == nil && reply.Reason != "" {
		reason = reply.Reason
	}
	return &DirectoryRefusal{Status: status, Reason: firstNonEmpty(reason, http.StatusText(status))}
}
