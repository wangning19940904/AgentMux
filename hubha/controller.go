package hubha

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/wangning19940904/AgentMux/store"
)

// LeasePath is where the relay grants and renews the lease.
const LeasePath = "/hub/v1/lease"

const (
	minLeaseTTL   = time.Second
	maxLeaseTTL   = 2 * time.Minute
	pruneInterval = time.Hour
	// KeepChanges is how long the primary keeps its change log. A standby
	// away longer loads a snapshot.
	KeepChanges = 7 * 24 * time.Hour
)

// ErrNotPrimary is why a hub that is not the primary refuses devices.
var ErrNotPrimary = errors.New("this hub is not the primary right now; devices reach the primary through the relay")

// Mode is how a hub learns whether it is the primary.
type Mode string

const (
	// ModeRelay takes the lease from a relay in front of two hubs. It is
	// the default.
	ModeRelay Mode = ""
	// ModeLead is a hub that is always the primary: an always-on server
	// whose copy another machine keeps (ModeFollow). Nothing grants it a
	// lease, so nothing fences it.
	ModeLead Mode = "lead"
	// ModeFollow follows a ModeLead hub over this machine's link to it and
	// takes over on its own while that hub cannot be reached, so this
	// machine keeps working. Once the lead answers again it follows it
	// once more and reloads its copy: hub data written meanwhile is
	// dropped, except accounts, which BeforeSnapshot hands over first.
	ModeFollow Mode = "follow"
)

const (
	// DefaultIsolateAfter is how long a following hub goes without
	// reaching the lead before it takes over.
	DefaultIsolateAfter = 2 * time.Minute
	probeTimeout        = 10 * time.Second
)

// probeInterval is how often a hub that took over asks whether the lead is
// back. Tests shorten it.
var probeInterval = 15 * time.Second

// ControllerStore is the database half of the controller.
type ControllerStore interface {
	HubReplication(ctx context.Context) (store.HubReplicationState, error)
	SetHubRole(ctx context.Context, role store.HubRole, epoch int64) error
	FollowFrom(ctx context.Context, epoch, applied int64) error
	HubLocalRows(ctx context.Context) (map[string]int, error)
	PruneHubChanges(ctx context.Context, cutoff time.Time) error
}

// Controller decides this hub's role from the relay's lease.
//
// The relay renews the lease of the hub it forwards devices to. That hub is
// the primary: it accepts devices and writes hub data. A primary that hears
// nothing for the lease's length fences itself, because the relay may already
// have moved to the other hub. A hub told it is not the primary follows the
// one that is.
type Controller struct {
	Store    ControllerStore
	Secret   string
	Follower *Follower
	// OnFence runs when this hub stops being the primary: drop the devices'
	// connections so they reconnect through the relay to the new primary.
	OnFence func()
	// OnStandby runs when this hub starts following, so it can open a link
	// to the primary if it has none.
	OnStandby func()
	// OnPromote runs when this hub becomes the primary.
	OnPromote func()
	Log       *slog.Logger
	// Mode says who makes this hub the primary; the zero value is the relay.
	Mode Mode
	// IsolateAfter is, in ModeFollow, how long the lead may go unreached
	// before this hub takes over. Zero means DefaultIsolateAfter.
	IsolateAfter time.Duration
	// Probe asks, in ModeFollow, whether the lead is there and serving.
	Probe func(ctx context.Context) error

	mu         sync.Mutex
	ctx        context.Context
	role       store.HubRole
	epoch      int64
	leaseUntil time.Time
	follow     context.CancelFunc
	// followSince is when this hub last started following, in ModeFollow.
	followSince time.Time
	// isolated is true while a ModeFollow hub serves on its own.
	isolated  bool
	lastProbe time.Time
}

// LeaseRequest is the relay's call.
type LeaseRequest struct {
	Epoch  int64 `json:"epoch"`
	Active bool  `json:"active"`
	TTLms  int64 `json:"ttl_ms"`
	// Fence, with Active false, asks the primary of Epoch to stop writing
	// hub data while it keeps serving its change log, so the hub about to
	// take over can copy the last changes before it is granted the lease (a
	// planned switch that loses nothing). Ignored by any other hub.
	Fence bool `json:"fence,omitempty"`
	// CopiedThrough, with Active false after a planned switch, is the last
	// change of this fenced hub that the new primary applied before it took
	// over. A hub whose log ends there keeps its copy and follows from it,
	// rather than loading a snapshot, so it can take over again at once.
	CopiedThrough int64 `json:"copied_through,omitempty"`
}

// LeaseResponse is the hub's answer.
type LeaseResponse struct {
	Role       store.HubRole `json:"role"`
	Epoch      int64         `json:"epoch"`
	AppliedSeq int64         `json:"applied_seq"`
	// HeadSeq is the last change this hub logged as primary: after a fence,
	// what the next primary must have applied.
	HeadSeq int64 `json:"head_seq"`
	Ready   bool  `json:"ready"`
}

// Status is the controller's view, for the Console.
type Status struct {
	store.HubReplicationState
	LeaseUntil *time.Time      `json:"lease_until,omitempty"`
	Ready      bool            `json:"ready"`
	Follower   *FollowerStatus `json:"follower,omitempty"`
	Mode       Mode            `json:"mode,omitempty"`
	// Isolated says a ModeFollow hub serves on its own because it cannot
	// reach the lead.
	Isolated bool `json:"isolated,omitempty"`
}

// Start reads the stored role and runs until ctx ends. A primary starts
// fenced: it cannot know whether its lease survived the restart until the
// relay renews it, which the relay does within seconds.
func (c *Controller) Start(ctx context.Context) error {
	if c.Log == nil {
		c.Log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	state, err := c.Store.HubReplication(ctx)
	if err != nil {
		return err
	}
	c.mu.Lock()
	c.ctx = ctx
	c.role, c.epoch = state.Role, state.Epoch
	c.mu.Unlock()
	switch c.Mode {
	case ModeLead:
		if state.Role != store.HubRolePrimary {
			if err := c.setRole(ctx, store.HubRolePrimary, max(state.Epoch, 1)); err != nil {
				return err
			}
			c.Log.Info("this hub leads: it is the primary", "was", string(state.Role))
		}
		go c.watch(ctx)
		return nil
	case ModeFollow:
		if state.Role == store.HubRolePrimary || state.Role == store.HubRoleFenced {
			// It served on its own before it stopped; it keeps doing so
			// until the lead answers.
			if err := c.setRole(ctx, store.HubRolePrimary, state.Epoch); err != nil {
				return err
			}
			c.mu.Lock()
			c.isolated = true
			c.mu.Unlock()
		} else {
			if state.Role != store.HubRoleStandby {
				if err := c.setRole(ctx, store.HubRoleStandby, state.Epoch); err != nil {
					return err
				}
			}
			c.startFollowing()
		}
		go c.watch(ctx)
		return nil
	}
	if state.Role == store.HubRolePrimary {
		if err := c.setRole(ctx, store.HubRoleFenced, state.Epoch); err != nil {
			return err
		}
	}
	if state.Role == store.HubRoleStandby {
		c.startFollowing()
	}
	go c.watch(ctx)
	return nil
}

// Accepting says whether devices may connect and pair now.
func (c *Controller) Accepting() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	switch {
	case c.role == store.HubRoleNone:
		return nil
	case c.role == store.HubRolePrimary && c.Mode == ModeLead:
		return nil
	case c.role == store.HubRolePrimary && c.Mode == ModeFollow && c.isolated:
		return nil
	case c.role == store.HubRolePrimary && time.Now().Before(c.leaseUntil):
		return nil
	default:
		return ErrNotPrimary
	}
}

// Status reports the role, lease and the follower's progress.
func (c *Controller) Status(ctx context.Context) (Status, error) {
	state, err := c.Store.HubReplication(ctx)
	if err != nil {
		return Status{}, err
	}
	out := Status{HubReplicationState: state, Ready: c.ready(ctx, state), Mode: c.Mode}
	c.mu.Lock()
	out.Isolated = c.isolated
	if !c.leaseUntil.IsZero() && state.Role == store.HubRolePrimary {
		until := c.leaseUntil
		out.LeaseUntil = &until
	}
	c.mu.Unlock()
	if c.Follower != nil && state.Role == store.HubRoleStandby {
		follower := c.Follower.Status()
		out.Follower = &follower
	}
	return out, nil
}

// ServeLease answers the relay.
func (c *Controller) ServeLease(w http.ResponseWriter, r *http.Request) {
	if c.Mode != ModeRelay {
		writeError(w, http.StatusConflict, "this hub does not take its lease from a relay")
		return
	}
	token, _ := strings.CutPrefix(strings.TrimSpace(r.Header.Get("Authorization")), "Bearer ")
	if c.Secret == "" || subtle.ConstantTimeCompare([]byte(token), []byte(c.Secret)) != 1 {
		writeError(w, http.StatusUnauthorized, "wrong lease secret")
		return
	}
	var request LeaseRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&request); err != nil {
		writeError(w, http.StatusBadRequest, "invalid lease request")
		return
	}
	response, err := c.Lease(r.Context(), request)
	var unreadable *stateReadError
	switch {
	case errors.As(err, &unreadable):
		writeError(w, http.StatusServiceUnavailable, "the hub could not read its replication state")
	case err != nil:
		writeError(w, http.StatusConflict, err.Error())
	default:
		writeJSON(w, response)
	}
}

type stateReadError struct{ err error }

func (e *stateReadError) Error() string { return "read the replication state: " + e.err.Error() }
func (e *stateReadError) Unwrap() error { return e.err }

// Lease grants, renews, fences or releases this hub's lease, as ServeLease
// does for a relay, for a caller in the same process (the hub front door,
// hubfront) that has already checked who asks.
func (c *Controller) Lease(ctx context.Context, request LeaseRequest) (LeaseResponse, error) {
	if c.Mode != ModeRelay {
		return LeaseResponse{}, errors.New("this hub does not take its lease from a relay")
	}
	ttl := min(max(time.Duration(request.TTLms)*time.Millisecond, minLeaseTTL), maxLeaseTTL)
	received := time.Now()
	var err error
	switch {
	case request.Active:
		err = c.grant(ctx, request.Epoch, received.Add(ttl))
	case request.Fence:
		err = c.fence(ctx, request.Epoch)
	default:
		err = c.release(ctx, request.Epoch, request.CopiedThrough)
	}
	if err != nil {
		c.Log.Warn("hub lease call refused", "active", request.Active, "fence", request.Fence, "epoch", request.Epoch, "err", err)
		return LeaseResponse{}, err
	}
	state, err := c.Store.HubReplication(ctx)
	if err != nil {
		return LeaseResponse{}, &stateReadError{err}
	}
	return LeaseResponse{Role: state.Role, Epoch: state.Epoch, AppliedSeq: state.AppliedSeq, HeadSeq: state.HeadSeq,
		Ready: c.ready(ctx, state)}, nil
}

// fence stops the primary of epoch writing hub data. It keeps serving its
// change log (NewFeedHandler serves a fenced hub) until a grant makes it the
// primary again or a release makes it follow.
func (c *Controller) fence(ctx context.Context, epoch int64) error {
	c.mu.Lock()
	role, current := c.role, c.epoch
	c.mu.Unlock()
	if role != store.HubRolePrimary || epoch != current {
		return nil
	}
	if err := c.setRole(ctx, store.HubRoleFenced, current); err != nil {
		return err
	}
	c.mu.Lock()
	c.leaseUntil = time.Time{}
	c.mu.Unlock()
	c.Log.Info("this hub stops writing hub data for a switch to the other hub", "epoch", current)
	if c.OnFence != nil {
		c.OnFence()
	}
	return nil
}

// grant makes or keeps this hub the primary for epoch until until.
func (c *Controller) grant(ctx context.Context, epoch int64, until time.Time) error {
	c.mu.Lock()
	role, current := c.role, c.epoch
	c.mu.Unlock()
	if epoch < current {
		return errors.New("the lease is for an older epoch than this hub has seen")
	}
	if role != store.HubRolePrimary || epoch != current {
		state, err := c.Store.HubReplication(ctx)
		if err != nil {
			return err
		}
		if !c.ready(ctx, state) {
			return errors.New("this hub has no copy of hub data to serve yet")
		}
		c.stopFollowing()
		if err := c.setRole(ctx, store.HubRolePrimary, epoch); err != nil {
			return err
		}
		c.Log.Info("this hub is now the primary", "epoch", epoch, "was", string(role))
		if c.OnPromote != nil {
			c.OnPromote()
		}
	}
	c.mu.Lock()
	c.leaseUntil = until
	c.mu.Unlock()
	return nil
}

// release follows the relay's word that another hub is the primary.
// copiedThrough, when this hub was fenced for a planned switch, lets it keep
// its copy (LeaseRequest.CopiedThrough).
func (c *Controller) release(ctx context.Context, epoch, copiedThrough int64) error {
	c.mu.Lock()
	role, current := c.role, c.epoch
	c.mu.Unlock()
	// The relay before it chose anyone, or a relay that has not caught up,
	// says nothing about this hub.
	if epoch == 0 || epoch < current {
		return nil
	}
	if role == store.HubRoleStandby {
		if epoch != current {
			if err := c.setRole(ctx, store.HubRoleStandby, epoch); err != nil {
				return err
			}
		}
		c.startFollowing()
		return nil
	}
	kept := false
	if role == store.HubRoleFenced && copiedThrough > 0 {
		state, err := c.Store.HubReplication(ctx)
		if err != nil {
			return err
		}
		if state.HeadSeq == copiedThrough {
			if err := c.Store.FollowFrom(ctx, epoch, copiedThrough); err != nil {
				return err
			}
			c.mu.Lock()
			c.role, c.epoch = store.HubRoleStandby, epoch
			c.mu.Unlock()
			kept = true
		}
	}
	if !kept {
		if err := c.setRole(ctx, store.HubRoleStandby, epoch); err != nil {
			return err
		}
	}
	c.mu.Lock()
	c.leaseUntil = time.Time{}
	c.mu.Unlock()
	c.Log.Info("this hub now follows the primary", "epoch", epoch, "was", string(role), "kept_copy", kept)
	if c.OnFence != nil {
		c.OnFence()
	}
	if c.OnStandby != nil {
		c.OnStandby()
	}
	c.startFollowing()
	return nil
}

// ready says whether this hub may be made the primary: it holds hub data.
func (c *Controller) ready(ctx context.Context, state store.HubReplicationState) bool {
	switch state.Role {
	case store.HubRolePrimary, store.HubRoleFenced:
		return true
	case store.HubRoleStandby:
		return state.AppliedSeq > 0
	default:
		rows, err := c.Store.HubLocalRows(ctx)
		return err == nil && len(rows) > 0
	}
}

func (c *Controller) setRole(ctx context.Context, role store.HubRole, epoch int64) error {
	if err := c.Store.SetHubRole(ctx, role, epoch); err != nil {
		return err
	}
	c.mu.Lock()
	c.role, c.epoch = role, epoch
	c.mu.Unlock()
	return nil
}

// watch fences a primary whose lease ran out and prunes its change log.
func (c *Controller) watch(ctx context.Context) {
	tick := time.NewTicker(500 * time.Millisecond)
	defer tick.Stop()
	lastPrune := time.Time{}
	for {
		select {
		case <-ctx.Done():
			c.stopFollowing()
			return
		case <-tick.C:
		}
		c.mu.Lock()
		role, epoch, until := c.role, c.epoch, c.leaseUntil
		c.mu.Unlock()
		if c.Mode == ModeFollow {
			c.checkFollow(ctx, role, epoch)
		}
		if role != store.HubRolePrimary {
			continue
		}
		if c.Mode == ModeRelay && time.Now().After(until) {
			if err := c.setRole(ctx, store.HubRoleFenced, epoch); err != nil {
				c.Log.Warn("fence the hub failed", "err", err)
				continue
			}
			c.Log.Warn("the relay stopped renewing this hub's lease; it no longer accepts devices", "epoch", epoch)
			if c.OnFence != nil {
				c.OnFence()
			}
			continue
		}
		if time.Since(lastPrune) >= pruneInterval {
			lastPrune = time.Now()
			if err := c.Store.PruneHubChanges(ctx, time.Now().Add(-KeepChanges)); err != nil {
				c.Log.Warn("prune hub changes failed", "err", err)
			}
		}
	}
}

// checkFollow is ModeFollow's part of the watch: take over when the lead
// has been out of reach too long, and follow it again once it answers.
func (c *Controller) checkFollow(ctx context.Context, role store.HubRole, epoch int64) {
	now := time.Now()
	c.mu.Lock()
	isolated, since, lastProbe := c.isolated, c.followSince, c.lastProbe
	c.mu.Unlock()
	switch {
	case role == store.HubRoleStandby && !isolated:
		after := c.IsolateAfter
		if after <= 0 {
			after = DefaultIsolateAfter
		}
		reached := since
		if c.Follower != nil {
			if last := c.Follower.Status().LastSync; last != nil && last.After(reached) {
				reached = *last
			}
		}
		if now.Sub(reached) < after {
			return
		}
		c.stopFollowing()
		if err := c.setRole(ctx, store.HubRolePrimary, epoch); err != nil {
			c.Log.Warn("take over from the lead hub failed", "err", err)
			c.startFollowing()
			return
		}
		c.mu.Lock()
		c.isolated = true
		c.mu.Unlock()
		c.Log.Warn("the lead hub has been out of reach; this hub serves on its own until it answers", "since", reached)
		if c.OnPromote != nil {
			c.OnPromote()
		}
	case role == store.HubRolePrimary && isolated:
		if c.Probe == nil || now.Sub(lastProbe) < probeInterval {
			return
		}
		c.mu.Lock()
		c.lastProbe = now
		c.mu.Unlock()
		probeCtx, cancel := context.WithTimeout(ctx, probeTimeout)
		err := c.Probe(probeCtx)
		cancel()
		if err != nil {
			return
		}
		// The lead is back. What this hub wrote alone is dropped when the
		// copy reloads; BeforeSnapshot hands its accounts over first.
		if err := c.setRole(ctx, store.HubRoleStandby, epoch); err != nil {
			c.Log.Warn("follow the lead hub again failed", "err", err)
			return
		}
		c.mu.Lock()
		c.isolated = false
		c.mu.Unlock()
		c.Log.Info("the lead hub answers again; this hub follows it and reloads its copy")
		if c.OnFence != nil {
			c.OnFence()
		}
		c.startFollowing()
	}
}

func (c *Controller) startFollowing() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.followSince = time.Now()
	if c.follow != nil || c.Follower == nil || c.ctx == nil {
		return
	}
	ctx, cancel := context.WithCancel(c.ctx)
	c.follow = cancel
	go c.Follower.Run(ctx)
}

func (c *Controller) stopFollowing() {
	c.mu.Lock()
	cancel := c.follow
	c.follow = nil
	c.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}
