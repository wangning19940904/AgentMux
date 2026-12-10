package hubfront

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/wangning19940904/AgentMux/hubha"
	"github.com/wangning19940904/AgentMux/store"
)

// fakeHub answers lease calls the way hubha.Controller does, without a
// database: a standby that takes over must hold a copy, a fenced primary keeps
// its log, and a hub told to follow drops its position.
type fakeHub struct {
	mu      sync.Mutex
	name    string
	role    store.HubRole
	epoch   int64
	applied int64
	head    int64
	hasData bool
	down    bool
	drops   int
}

func (h *fakeHub) ready() bool {
	switch h.role {
	case store.HubRolePrimary, store.HubRoleFenced:
		return true
	case store.HubRoleStandby:
		return h.applied > 0
	default:
		return h.hasData
	}
}

func (h *fakeHub) lease(_ context.Context, request hubha.LeaseRequest) (hubha.LeaseResponse, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.down {
		return hubha.LeaseResponse{}, errors.New("unreachable")
	}
	switch {
	case request.Active:
		if request.Epoch < h.epoch {
			return hubha.LeaseResponse{}, errors.New("older epoch")
		}
		if h.role != store.HubRolePrimary || h.epoch != request.Epoch {
			if !h.ready() {
				return hubha.LeaseResponse{}, errors.New("no copy")
			}
			if h.role == store.HubRoleStandby {
				// Its log continues from what it copied.
				h.head = h.applied
			}
			h.role, h.epoch = store.HubRolePrimary, request.Epoch
		}
	case request.Fence:
		if h.role == store.HubRolePrimary && h.epoch == request.Epoch {
			h.role = store.HubRoleFenced
		}
	default:
		if request.Epoch != 0 && request.Epoch >= h.epoch {
			switch {
			case h.role == store.HubRoleFenced && request.CopiedThrough > 0 && request.CopiedThrough == h.head:
				h.role, h.applied = store.HubRoleStandby, h.head
			case h.role != store.HubRoleStandby:
				h.role, h.applied = store.HubRoleStandby, 0
			}
			h.epoch = request.Epoch
		}
	}
	return hubha.LeaseResponse{Role: h.role, Epoch: h.epoch, AppliedSeq: h.applied, HeadSeq: h.head, Ready: h.ready()}, nil
}

func (h *fakeHub) set(change func(*fakeHub)) {
	h.mu.Lock()
	change(h)
	h.mu.Unlock()
}

// hubView is a copy of a fakeHub's state, read under its lock.
type hubView struct {
	name                 string
	role                 store.HubRole
	epoch, applied, head int64
	drops                int
	down                 bool
}

func (h *fakeHub) get() hubView {
	h.mu.Lock()
	defer h.mu.Unlock()
	return hubView{name: h.name, role: h.role, epoch: h.epoch, applied: h.applied, head: h.head, drops: h.drops, down: h.down}
}

// write is a change to hub data on the primary.
func (h *fakeHub) write(t *testing.T) {
	t.Helper()
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.role != store.HubRolePrimary {
		t.Fatalf("%s wrote as %s", h.name, h.role)
	}
	h.head++
}

func (h *fakeHub) backend() *Backend {
	return &Backend{
		Name:  h.name,
		Lease: h.lease,
		Serve: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(h.name)) }),
		Drop:  func() { h.set(func(h *fakeHub) { h.drops++ }) },
	}
}

// replicate copies the serving hub's log to the other while on, as a
// follower does.
type replicate struct {
	mu sync.Mutex
	on bool
}

func (r *replicate) set(on bool) { r.mu.Lock(); r.on = on; r.mu.Unlock() }

func (r *replicate) run(ctx context.Context, hubs ...*fakeHub) {
	for ctx.Err() == nil {
		r.mu.Lock()
		on := r.on
		r.mu.Unlock()
		if on {
			var source *fakeHub
			for _, h := range hubs {
				if s := h.get(); !s.down && (s.role == store.HubRolePrimary || s.role == store.HubRoleFenced) {
					source = h
				}
			}
			if source != nil {
				head := source.get().head
				for _, h := range hubs {
					h.set(func(h *fakeHub) {
						if !h.down && h.role == store.HubRoleStandby && head > 0 {
							h.applied = head
						}
					})
				}
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func testConfig(t *testing.T) Config {
	return Config{
		LeaseTTL: 200 * time.Millisecond, RenewInterval: 40 * time.Millisecond,
		ReturnAfter: 150 * time.Millisecond, CatchUpTimeout: 300 * time.Millisecond,
		StatePath: filepath.Join(t.TempDir(), "front.json"),
	}
}

func waitFor(t *testing.T, what string, check func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !check() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func served(t *testing.T, d *Door) string {
	t.Helper()
	w := httptest.NewRecorder()
	d.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/", nil))
	if w.Code != http.StatusOK {
		return ""
	}
	return w.Body.String()
}

// setup is the server holding the hub data and a machine just joined, with
// nothing copied yet, preferred as the primary.
func setup(t *testing.T, cfg Config) (context.Context, *Door, *fakeHub, *fakeHub, *replicate) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	server := &fakeHub{name: "server", role: store.HubRoleNone, hasData: true}
	machine := &fakeHub{name: "machine", role: store.HubRoleStandby}
	door, err := New(cfg, server.backend(), machine.backend())
	if err != nil {
		t.Fatal(err)
	}
	if err := door.SetPreferred("machine"); err != nil {
		t.Fatal(err)
	}
	copier := &replicate{on: true}
	go copier.run(ctx, server, machine)
	return ctx, door, server, machine, copier
}

func TestFirstLeaseGoesToTheHubWithDataNotAnEmptyMachine(t *testing.T) {
	ctx, door, server, machine, copier := setup(t, testConfig(t))
	copier.set(false)
	// A machine that still says it is a primary from an old life, but holds
	// nothing, must not win: setup makes it an empty standby first.
	door.round(ctx)
	if served(t, door) != "server" || server.get().role != store.HubRolePrimary {
		t.Fatalf("first holder: served %q, server %+v", served(t, door), server.get())
	}
	if machine.get().role != store.HubRoleStandby {
		t.Fatalf("machine = %+v", machine.get())
	}
}

func TestPlannedSwitchCopiesTheLastChangesFirst(t *testing.T) {
	ctx, door, server, machine, _ := setup(t, testConfig(t))
	door.round(ctx)
	server.write(t)
	server.write(t)
	waitFor(t, "the machine's copy", func() bool { return machine.get().applied == 2 })
	door.round(ctx)
	// Written after the machine's last copy: the switch must carry it over.
	server.write(t)
	if err := door.Switch(ctx, "machine"); err != nil {
		t.Fatal(err)
	}
	m, s := machine.get(), server.get()
	if m.role != store.HubRolePrimary || m.applied != 3 || m.head != 3 {
		t.Fatalf("machine after switch = %+v", m)
	}
	// It kept its copy, so it could take over again at once.
	if s.role != store.HubRoleStandby || s.epoch != m.epoch || s.applied != 3 {
		t.Fatalf("server after switch = %+v", s)
	}
	if served(t, door) != "machine" || s.drops == 0 {
		t.Fatalf("forwarding %q, server drops %d", served(t, door), s.drops)
	}
	if status := door.Status(); status.Active != "machine" || status.Epoch != m.epoch {
		t.Fatalf("status = %+v", status)
	}
}

func TestSwitchIsCalledOffWhenTheTargetCannotCatchUp(t *testing.T) {
	ctx, door, server, machine, copier := setup(t, testConfig(t))
	door.round(ctx)
	server.write(t)
	waitFor(t, "the machine's copy", func() bool { return machine.get().applied == 1 })
	door.round(ctx)
	copier.set(false)
	server.write(t)
	err := door.Switch(ctx, "machine")
	if err == nil {
		t.Fatal("switch succeeded without the last change")
	}
	if s := server.get(); s.role != store.HubRolePrimary {
		t.Fatalf("server after a called-off switch = %+v", s)
	}
	if served(t, door) != "server" || door.Status().LastSwitch == "" {
		t.Fatalf("forwarding %q, status %+v", served(t, door), door.Status())
	}
	server.write(t)
}

// A machine that was a hub before carries a higher epoch than the door has
// used: the switch must go above it, or the machine refuses the lease.
func TestSwitchGoesAboveAnEpochTheMachineBrings(t *testing.T) {
	ctx, door, server, machine, _ := setup(t, testConfig(t))
	machine.set(func(h *fakeHub) { h.epoch = 6 })
	door.round(ctx)
	server.write(t)
	waitFor(t, "the machine's copy", func() bool { return machine.get().applied > 0 })
	door.round(ctx)
	if err := door.Switch(ctx, "machine"); err != nil {
		t.Fatal(err)
	}
	if m := machine.get(); m.role != store.HubRolePrimary || m.epoch <= 6 {
		t.Fatalf("machine after switch = %+v", m)
	}
	if served(t, door) != "machine" {
		t.Fatalf("forwarding %q", served(t, door))
	}
}

// A switch whose grant is refused leaves the old primary serving, not nobody.
func TestRefusedGrantGivesTheLeaseBack(t *testing.T) {
	ctx, door, server, machine, _ := setup(t, testConfig(t))
	door.round(ctx)
	server.write(t)
	waitFor(t, "the machine's copy", func() bool { return machine.get().applied > 0 })
	door.round(ctx)
	// The machine answers lease calls but refuses any grant.
	refuse := &Backend{Name: "machine", Lease: func(ctx context.Context, request hubha.LeaseRequest) (hubha.LeaseResponse, error) {
		if request.Active {
			return hubha.LeaseResponse{}, errors.New("refused")
		}
		return machine.lease(ctx, request)
	}, Serve: http.NotFoundHandler()}
	door.byName["machine"].Lease = refuse.Lease
	if err := door.Switch(ctx, "machine"); err == nil {
		t.Fatal("a refused grant reported success")
	}
	if s := server.get(); s.role != store.HubRolePrimary {
		t.Fatalf("server after a refused switch = %+v", s)
	}
	if status := door.Status(); status.Active != "server" || served(t, door) != "server" {
		t.Fatalf("door after a refused switch: active %q, forwarding %q", status.Active, served(t, door))
	}
	server.write(t)
	door.round(ctx)
	if s := server.get(); s.role != store.HubRolePrimary {
		t.Fatalf("server after the next round = %+v", s)
	}
}

func TestSwitchRefusesAHubWithoutACopy(t *testing.T) {
	ctx, door, _, _, copier := setup(t, testConfig(t))
	copier.set(false)
	door.round(ctx)
	if err := door.Switch(ctx, "machine"); !errors.Is(err, ErrNotReady) {
		t.Fatalf("switch to an empty machine = %v", err)
	}
}

func TestFailoverAndReturnToThePreferredHub(t *testing.T) {
	ctx, door, server, machine, _ := setup(t, testConfig(t))
	go door.Run(ctx)
	waitFor(t, "the first grant", func() bool { return served(t, door) == "server" })
	server.write(t)
	// Caught up for ReturnAfter: the lease moves to the preferred machine.
	waitFor(t, "the move to the machine", func() bool { return served(t, door) == "machine" })
	machine.write(t)

	// The machine drops off once the server holds its copy: the server
	// takes over at a higher epoch.
	waitFor(t, "the server's copy", func() bool { return server.get().applied == machine.get().head })
	before := door.Status().Epoch
	machine.set(func(h *fakeHub) { h.down = true })
	waitFor(t, "the failover", func() bool { return served(t, door) == "server" })
	if s := server.get(); s.role != store.HubRolePrimary || s.epoch <= before {
		t.Fatalf("server after failover = %+v (epoch before %d)", s, before)
	}
	if len(door.Status().Failovers) != 1 {
		t.Fatalf("failovers = %+v", door.Status().Failovers)
	}
	server.write(t)

	// It comes back: it follows first, then gets the lease back with what
	// the server wrote meanwhile.
	head := server.get().head
	machine.set(func(h *fakeHub) { h.down = false })
	waitFor(t, "the return", func() bool { return served(t, door) == "machine" })
	if m := machine.get(); m.role != store.HubRolePrimary || m.head < head {
		t.Fatalf("machine after return = %+v, server head was %d", m, head)
	}
}

func TestReturnPausesAfterTooManyFailovers(t *testing.T) {
	cfg := testConfig(t)
	cfg.MaxFailovers = 1
	ctx, door, server, machine, _ := setup(t, cfg)
	go door.Run(ctx)
	waitFor(t, "the first grant", func() bool { return served(t, door) == "server" })
	server.write(t)
	waitFor(t, "the move to the machine", func() bool { return served(t, door) == "machine" })
	machine.write(t)
	waitFor(t, "the server's copy", func() bool { return server.get().applied == machine.get().head })
	machine.set(func(h *fakeHub) { h.down = true })
	waitFor(t, "the failover", func() bool { return served(t, door) == "server" })
	machine.set(func(h *fakeHub) { h.down = false })
	waitFor(t, "the machine to catch up", func() bool { return machine.get().applied > 0 })
	time.Sleep(4 * cfg.ReturnAfter)
	if served(t, door) != "server" || !door.Status().ReturnPaused {
		t.Fatalf("forwarding %q, status %+v", served(t, door), door.Status())
	}
	// Choosing the machine again lets it return.
	if err := door.SetPreferred("machine"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the return after choosing again", func() bool { return served(t, door) == "machine" })
}

func TestStateSurvivesARestart(t *testing.T) {
	cfg := testConfig(t)
	ctx, door, server, machine, _ := setup(t, cfg)
	door.round(ctx)
	server.write(t)
	waitFor(t, "a copy", func() bool { return machine.get().applied > 0 })
	door.round(ctx)
	if err := door.Switch(ctx, "machine"); err != nil {
		t.Fatal(err)
	}
	saved := door.Status()
	again, err := New(cfg, (&fakeHub{name: "server"}).backend(), (&fakeHub{name: "machine"}).backend())
	if err != nil {
		t.Fatal(err)
	}
	if got := again.Status(); got.Epoch != saved.Epoch || got.Active != "machine" || got.Preferred != "machine" {
		t.Fatalf("after restart %+v, before %+v", got.State, saved.State)
	}
}

func TestNoForwardingBeforeAnyGrant(t *testing.T) {
	door, err := New(Config{}, (&fakeHub{name: "a"}).backend(), (&fakeHub{name: "b"}).backend())
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	door.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/", nil))
	if w.Code != http.StatusServiceUnavailable || w.Header().Get("Retry-After") == "" {
		t.Fatalf("before a grant: %d %v", w.Code, w.Header())
	}
}
