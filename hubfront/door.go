// Package hubfront is the hub front door (docs/architecture/hub-front-door.md):
// the always-on server that everything connects to keeps answering at its
// public address, but passes the traffic on to whichever of two hubs is the
// primary. One of them is the server's own hub; the other is a machine that
// has no public address and keeps a connection open to the server instead.
//
// The front door does what the relay (hubrelay) does for two hubs behind a
// VPS: it grants one hub a short lease, renews it, and moves it to the other
// hub when the holder stops answering. Unlike the relay it can move the lease
// without losing anything (Switch), and it moves it back to the hub the
// person prefers once that hub has caught up again.
package hubfront

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/wangning19940904/AgentMux/hubha"
	"github.com/wangning19940904/AgentMux/store"
)

// Backend is one of the two hubs.
type Backend struct {
	Name string
	// Lease makes one lease call on the hub (hubha.Controller.Lease).
	Lease func(ctx context.Context, request hubha.LeaseRequest) (hubha.LeaseResponse, error)
	// Serve answers a public request while this hub is the primary.
	Serve http.Handler
	// Drop closes the connections forwarded to this hub, once the lease has
	// moved away from it, so clients reconnect to the new primary.
	Drop func()

	lastAttempt time.Time
	lastSuccess time.Time
	lastGrant   time.Time
	lastErr     string
	lastResp    hubha.LeaseResponse
	ok          bool
	// caughtUpSince is when this hub, not the primary, last became fully
	// caught up with it; zero while it is not.
	caughtUpSince time.Time
}

// Config tunes the front door. Zero values take the defaults.
type Config struct {
	LeaseTTL      time.Duration
	RenewInterval time.Duration
	// ReturnAfter is how long the preferred hub must stay caught up before
	// the lease moves back to it.
	ReturnAfter time.Duration
	// CatchUpTimeout bounds how long a switch waits for the new primary to
	// copy the old one's last changes.
	CatchUpTimeout time.Duration
	// MaxFailovers within FailoverWindow pauses the automatic return, so a
	// preferred hub that keeps dropping off does not flap the role.
	MaxFailovers   int
	FailoverWindow time.Duration
	// StatePath keeps the epoch, the holder and the preferred hub across
	// restarts. Empty keeps them in memory.
	StatePath string
	Log       *slog.Logger
}

const (
	DefaultLeaseTTL       = 15 * time.Second
	DefaultRenewInterval  = 5 * time.Second
	DefaultReturnAfter    = 2 * time.Minute
	DefaultCatchUpTimeout = 30 * time.Second
	DefaultMaxFailovers   = 3
	DefaultFailoverWindow = time.Hour
	catchUpPoll           = 250 * time.Millisecond
)

func (c *Config) normalize() {
	if c.LeaseTTL <= 0 {
		c.LeaseTTL = DefaultLeaseTTL
	}
	if c.RenewInterval <= 0 {
		c.RenewInterval = DefaultRenewInterval
	}
	if c.ReturnAfter <= 0 {
		c.ReturnAfter = DefaultReturnAfter
	}
	if c.CatchUpTimeout <= 0 {
		c.CatchUpTimeout = DefaultCatchUpTimeout
	}
	if c.MaxFailovers <= 0 {
		c.MaxFailovers = DefaultMaxFailovers
	}
	if c.FailoverWindow <= 0 {
		c.FailoverWindow = DefaultFailoverWindow
	}
	if c.Log == nil {
		c.Log = slog.Default()
	}
}

// State is what the front door keeps across restarts.
type State struct {
	Epoch     int64     `json:"epoch"`
	Active    string    `json:"active"`
	Preferred string    `json:"preferred"`
	GrantedAt time.Time `json:"granted_at,omitzero"`
	// Failovers are the times the lease moved because its holder stopped
	// answering, within the last FailoverWindow.
	Failovers []time.Time `json:"failovers,omitempty"`
}

// Status is the front door as the Console shows it.
type Status struct {
	State
	Forwarding string `json:"forwarding"`
	// Switching names the hub a switch is moving the lease to.
	Switching string `json:"switching,omitempty"`
	// ReturnPaused says the automatic return to the preferred hub waits for
	// the person, after too many failovers.
	ReturnPaused bool            `json:"return_paused,omitempty"`
	LastSwitch   string          `json:"last_switch_error,omitempty"`
	Backends     []BackendStatus `json:"backends"`
}

type BackendStatus struct {
	Name        string               `json:"name"`
	OK          bool                 `json:"ok"`
	LastSuccess *time.Time           `json:"last_success,omitempty"`
	LastError   string               `json:"last_error,omitempty"`
	Lease       *hubha.LeaseResponse `json:"lease,omitempty"`
	CaughtUp    bool                 `json:"caught_up"`
}

// Door is the front door.
type Door struct {
	cfg      Config
	backends []*Backend
	byName   map[string]*Backend

	// opMu serializes lease rounds and switches.
	opMu          sync.Mutex
	mu            sync.Mutex
	state         State
	forward       string
	switching     string
	lastSwitchErr string
	started       time.Time
}

// New builds a front door over two hubs and reads its saved state.
func New(cfg Config, backends ...*Backend) (*Door, error) {
	cfg.normalize()
	d := &Door{cfg: cfg, backends: backends, byName: map[string]*Backend{}, started: time.Now()}
	for _, b := range backends {
		if b.Name == "" || b.Lease == nil || b.Serve == nil {
			return nil, errors.New("hubfront: a backend needs a name, Lease and Serve")
		}
		if d.byName[b.Name] != nil {
			return nil, fmt.Errorf("hubfront: two backends named %q", b.Name)
		}
		d.byName[b.Name] = b
	}
	if err := d.load(); err != nil {
		return nil, err
	}
	if d.state.Active != "" && d.byName[d.state.Active] == nil {
		d.state.Active = ""
	}
	return d, nil
}

func (d *Door) load() error {
	if d.cfg.StatePath == "" {
		return nil
	}
	data, err := os.ReadFile(d.cfg.StatePath)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("hubfront: read state: %w", err)
	}
	if err := json.Unmarshal(data, &d.state); err != nil {
		return fmt.Errorf("hubfront: read state: %w", err)
	}
	return nil
}

func (d *Door) persistLocked() error {
	if d.cfg.StatePath == "" {
		return nil
	}
	data, _ := json.MarshalIndent(d.state, "", "  ")
	tmp := d.cfg.StatePath + ".tmp"
	if err := os.MkdirAll(filepath.Dir(d.cfg.StatePath), 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, d.cfg.StatePath)
}

// SetPreferred names the hub the lease returns to after a failover.
func (d *Door) SetPreferred(name string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.byName[name] == nil {
		return fmt.Errorf("hubfront: no hub named %q", name)
	}
	d.state.Preferred = name
	// A person choosing again starts the count of failovers afresh.
	d.state.Failovers = nil
	return d.persistLocked()
}

// Run keeps the lease until ctx ends.
func (d *Door) Run(ctx context.Context) {
	tick := time.NewTicker(d.cfg.RenewInterval)
	defer tick.Stop()
	for {
		d.round(ctx)
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// round renews the holder, tells the other hub to follow, then fails over or
// starts a return to the preferred hub when that is due.
func (d *Door) round(ctx context.Context) {
	d.opMu.Lock()
	if ctx.Err() != nil {
		d.opMu.Unlock()
		return
	}
	d.mu.Lock()
	epoch, active := d.state.Epoch, d.state.Active
	d.mu.Unlock()
	var wg sync.WaitGroup
	for _, b := range d.backends {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = d.lease(ctx, b, hubha.LeaseRequest{Epoch: epoch, Active: b.Name == active})
		}()
	}
	wg.Wait()
	returnTo := d.decide(ctx)
	d.opMu.Unlock()
	if returnTo != "" {
		if err := d.Switch(ctx, returnTo); err != nil {
			d.cfg.Log.Warn("hubfront: moving the lease back to the preferred hub failed", "hub", returnTo, "err", err)
		}
	}
}

// lease makes one call and records it. A grant at the current epoch to the
// holder moves forwarding to it.
func (d *Door) lease(ctx context.Context, b *Backend, request hubha.LeaseRequest) (hubha.LeaseResponse, error) {
	if request.Active && request.TTLms == 0 {
		request.TTLms = d.cfg.LeaseTTL.Milliseconds()
	}
	call, cancel := context.WithTimeout(ctx, d.cfg.RenewInterval)
	response, err := b.Lease(call, request)
	cancel()
	var drop []*Backend
	d.mu.Lock()
	now := time.Now()
	b.lastAttempt, b.ok = now, err == nil
	if err != nil {
		b.lastErr = err.Error()
		b.caughtUpSince = time.Time{}
	} else {
		b.lastErr, b.lastSuccess, b.lastResp = "", now, response
		if request.Active {
			b.lastGrant = now
			if d.state.Active == b.Name && d.state.Epoch == request.Epoch && d.forward != b.Name {
				previous := d.forward
				d.forward = b.Name
				for _, other := range d.backends {
					if other.Name != b.Name && other.Drop != nil {
						drop = append(drop, other)
					}
				}
				d.cfg.Log.Info("hubfront: forwarding to hub", "hub", b.Name, "epoch", request.Epoch, "previous", previous)
			}
		}
	}
	d.mu.Unlock()
	for _, other := range drop {
		other.Drop()
	}
	return response, err
}

// decide grants a first lease, fails over from a holder whose lease has
// certainly lapsed, and returns the preferred hub's name when the lease
// should move back to it.
func (d *Door) decide(ctx context.Context) string {
	d.mu.Lock()
	now := time.Now()
	if d.state.Active == "" {
		target := d.chooseLocked("", false)
		if target == nil {
			d.mu.Unlock()
			return ""
		}
		d.state.Epoch = max(d.state.Epoch, d.maxEpochLocked()) + 1
		d.state.Active, d.state.GrantedAt = target.Name, now
		if err := d.persistLocked(); err != nil {
			d.state.Active = ""
			d.mu.Unlock()
			d.cfg.Log.Error("hubfront: cannot save the first grant", "err", err)
			return ""
		}
		epoch := d.state.Epoch
		d.mu.Unlock()
		d.cfg.Log.Info("hubfront: granting the first lease", "hub", target.Name, "epoch", epoch)
		_, _ = d.lease(ctx, target, hubha.LeaseRequest{Epoch: epoch, Active: true})
		return ""
	}
	current := d.byName[d.state.Active]
	last := current.lastSuccess
	if last.Before(d.started) {
		last = d.started
	}
	if now.Sub(last) > d.cfg.LeaseTTL+d.cfg.RenewInterval {
		target := d.chooseLocked(current.Name, true)
		if target == nil {
			d.mu.Unlock()
			return ""
		}
		previous := d.state
		// Above any epoch either hub has seen: a hub refuses an older one.
		d.state.Epoch = max(d.state.Epoch, d.maxEpochLocked()) + 1
		d.state.Active, d.state.GrantedAt = target.Name, now
		d.state.Failovers = append(d.recentFailoversLocked(now), now)
		if err := d.persistLocked(); err != nil {
			d.state = previous
			d.mu.Unlock()
			d.cfg.Log.Error("hubfront: cannot save the failover; not granting", "err", err)
			return ""
		}
		epoch := d.state.Epoch
		d.mu.Unlock()
		d.cfg.Log.Warn("hubfront: failing over", "from", current.Name, "to", target.Name, "epoch", epoch, "last_success", current.lastSuccess)
		_, _ = d.lease(ctx, target, hubha.LeaseRequest{Epoch: epoch, Active: true})
		return ""
	}
	// Track how long the other hub has been fully caught up with the holder.
	for _, b := range d.backends {
		if b.Name == current.Name {
			b.caughtUpSince = time.Time{}
			continue
		}
		caughtUp := b.ok && b.lastResp.Ready && b.lastResp.Role == store.HubRoleStandby &&
			current.ok && b.lastResp.AppliedSeq >= current.lastResp.HeadSeq
		switch {
		case !caughtUp:
			b.caughtUpSince = time.Time{}
		case b.caughtUpSince.IsZero():
			b.caughtUpSince = now
		}
	}
	preferred := d.byName[d.state.Preferred]
	due := preferred != nil && preferred.Name != current.Name && !preferred.caughtUpSince.IsZero() &&
		now.Sub(preferred.caughtUpSince) >= d.cfg.ReturnAfter && !d.returnPausedLocked(now)
	d.mu.Unlock()
	if due {
		return preferred.Name
	}
	return ""
}

func (d *Door) recentFailoversLocked(now time.Time) []time.Time {
	var recent []time.Time
	for _, at := range d.state.Failovers {
		if now.Sub(at) < d.cfg.FailoverWindow {
			recent = append(recent, at)
		}
	}
	return recent
}

func (d *Door) returnPausedLocked(now time.Time) bool {
	return len(d.recentFailoversLocked(now)) >= d.cfg.MaxFailovers
}

func (d *Door) maxEpochLocked() int64 {
	var epoch int64
	for _, b := range d.backends {
		if b.ok {
			epoch = max(epoch, b.lastResp.Epoch)
		}
	}
	return epoch
}

// chooseLocked picks a hub to hold the lease other than exclude: one that
// says it is the primary first, then the preferred hub, then any. Without
// requireReady a hub that already serves qualifies.
func (d *Door) chooseLocked(exclude string, requireReady bool) *Backend {
	var best *Backend
	score := func(b *Backend) int {
		s := 0
		if b.lastResp.Role == store.HubRolePrimary {
			s += 2
		}
		if b.Name == d.state.Preferred {
			s++
		}
		return s
	}
	for _, b := range d.backends {
		if b.Name == exclude || !b.ok {
			continue
		}
		if !b.lastResp.Ready && (requireReady || b.lastResp.Role != store.HubRolePrimary) {
			continue
		}
		if best == nil || score(b) > score(best) {
			best = b
		}
	}
	return best
}

// ErrNotReady is a switch to a hub that holds no copy or has not answered.
var ErrNotReady = errors.New("hubfront: that hub has no copy of the hub data, or has not answered lately")

// Switch moves the lease to name without losing what the current primary
// wrote: the primary is fenced (it stops writing but keeps serving its log),
// name copies its last changes, and only then is granted the lease. If name
// cannot catch up in time the old primary is granted the lease again.
func (d *Door) Switch(ctx context.Context, name string) error {
	d.opMu.Lock()
	defer d.opMu.Unlock()
	err := d.switchLocked(ctx, name)
	d.mu.Lock()
	d.switching = ""
	d.lastSwitchErr = ""
	if err != nil {
		d.lastSwitchErr = err.Error()
	}
	d.mu.Unlock()
	return err
}

func (d *Door) switchLocked(ctx context.Context, name string) error {
	d.mu.Lock()
	target := d.byName[name]
	if target == nil {
		d.mu.Unlock()
		return fmt.Errorf("hubfront: no hub named %q", name)
	}
	if d.state.Active == name {
		d.mu.Unlock()
		return nil
	}
	if !target.ok || !target.lastResp.Ready || time.Since(target.lastSuccess) > d.cfg.LeaseTTL {
		d.mu.Unlock()
		return ErrNotReady
	}
	d.switching = name
	old := d.byName[d.state.Active]
	epoch := d.state.Epoch
	d.mu.Unlock()

	// Stop the old primary writing; it reports the last change it logged.
	var head int64 = -1
	if old != nil {
		fenced, err := d.lease(ctx, old, hubha.LeaseRequest{Epoch: epoch, Fence: true})
		if err == nil && fenced.Role == store.HubRoleFenced {
			head = fenced.HeadSeq
		} else {
			// It cannot be told. Grant name only once its lease has
			// certainly run out; what it wrote and name never copied is lost.
			d.mu.Lock()
			until := old.lastGrant.Add(d.cfg.LeaseTTL)
			d.mu.Unlock()
			d.cfg.Log.Warn("hubfront: the primary did not stop writing; waiting for its lease to run out", "hub", old.Name, "until", until, "err", err)
			if err := sleepCtx(ctx, time.Until(until)); err != nil {
				return err
			}
		}
	}
	if head >= 0 {
		deadline := time.Now().Add(d.cfg.CatchUpTimeout)
		for {
			response, err := d.lease(ctx, target, hubha.LeaseRequest{Epoch: epoch})
			if err == nil && response.AppliedSeq >= head {
				break
			}
			if time.Now().After(deadline) || ctx.Err() != nil {
				// Called off: the old primary serves again.
				if _, err := d.lease(context.WithoutCancel(ctx), old, hubha.LeaseRequest{Epoch: epoch, Active: true}); err != nil {
					d.cfg.Log.Error("hubfront: the switch was called off, but the old primary could not be granted again", "hub", old.Name, "err", err)
				}
				return fmt.Errorf("hubfront: %s did not copy the last changes within %s", name, d.cfg.CatchUpTimeout)
			}
			if err := sleepCtx(ctx, catchUpPoll); err != nil {
				continue
			}
		}
	}

	d.mu.Lock()
	previous := d.state
	// Above any epoch either hub has seen: a hub refuses an older one, and a
	// machine may bring a high epoch from an earlier life as a hub.
	d.state.Epoch = max(d.state.Epoch, d.maxEpochLocked()) + 1
	d.state.Active, d.state.GrantedAt = name, time.Now()
	if err := d.persistLocked(); err != nil {
		d.state = previous
		d.mu.Unlock()
		if old != nil {
			_, _ = d.lease(context.WithoutCancel(ctx), old, hubha.LeaseRequest{Epoch: epoch, Active: true})
		}
		return fmt.Errorf("hubfront: save the switch: %w", err)
	}
	newEpoch := d.state.Epoch
	d.mu.Unlock()
	if _, err := d.lease(ctx, target, hubha.LeaseRequest{Epoch: newEpoch, Active: true}); err != nil {
		// Nobody may be left without the lease: the old primary, fenced and
		// holding everything, gets it back at the new epoch.
		if old != nil {
			d.mu.Lock()
			d.state.Active = old.Name
			persistErr := d.persistLocked()
			d.mu.Unlock()
			if _, regrant := d.lease(context.WithoutCancel(ctx), old, hubha.LeaseRequest{Epoch: newEpoch, Active: true}); regrant != nil || persistErr != nil {
				d.cfg.Log.Error("hubfront: the switch failed and the old primary could not be granted again", "hub", old.Name, "err", regrant, "save", persistErr)
			}
		}
		return fmt.Errorf("hubfront: grant %s: %w", name, err)
	}
	if old != nil {
		// What it wrote, the new primary has: it follows from there.
		release := hubha.LeaseRequest{Epoch: newEpoch}
		if head > 0 {
			release.CopiedThrough = head
		}
		_, _ = d.lease(ctx, old, release)
	}
	d.cfg.Log.Info("hubfront: switched", "to", name, "epoch", newEpoch, "copied_through", head)
	return nil
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// ServeHTTP passes a public request to the primary.
func (d *Door) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	d.mu.Lock()
	target := d.byName[d.forward]
	d.mu.Unlock()
	if target == nil {
		w.Header().Set("Retry-After", "5")
		http.Error(w, "the hub is switching; try again in a few seconds", http.StatusServiceUnavailable)
		return
	}
	target.Serve.ServeHTTP(w, r)
}

// Forwarding names the hub public requests go to now.
func (d *Door) Forwarding() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.forward
}

// Status reports the front door.
func (d *Door) Status() Status {
	d.mu.Lock()
	defer d.mu.Unlock()
	now := time.Now()
	out := Status{State: d.state, Forwarding: d.forward, Switching: d.switching, LastSwitch: d.lastSwitchErr,
		ReturnPaused: d.state.Preferred != "" && d.returnPausedLocked(now)}
	out.Failovers = d.recentFailoversLocked(now)
	for _, b := range d.backends {
		status := BackendStatus{Name: b.Name, OK: b.ok, LastError: b.lastErr, CaughtUp: !b.caughtUpSince.IsZero()}
		if !b.lastSuccess.IsZero() {
			at := b.lastSuccess
			status.LastSuccess = &at
			resp := b.lastResp
			status.Lease = &resp
		}
		out.Backends = append(out.Backends, status)
	}
	return out
}
