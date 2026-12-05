package keepawake

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync"
	"testing"
	"time"
)

type fakeProcess struct {
	mu      sync.Mutex
	started bool
	killed  bool
	done    chan struct{}
	once    sync.Once
}

func newFakeProcess() *fakeProcess {
	return &fakeProcess{done: make(chan struct{})}
}

func (p *fakeProcess) Start() error {
	p.mu.Lock()
	p.started = true
	p.mu.Unlock()
	return nil
}

func (p *fakeProcess) Wait() error {
	<-p.done
	return nil
}

func (p *fakeProcess) Kill() error {
	p.mu.Lock()
	p.killed = true
	p.mu.Unlock()
	p.exit()
	return nil
}

func (p *fakeProcess) exit() { p.once.Do(func() { close(p.done) }) }

func (p *fakeProcess) state() (started, killed bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.started, p.killed
}

// fakeActivitySimulator models the HID idle timer. When resets is true a
// nudge sets the idle time back to zero; otherwise it is ignored, like a
// system that drops synthetic input.
type fakeActivitySimulator struct {
	mu     sync.Mutex
	idle   time.Duration
	resets bool
	nudges int
	err    error
}

func (s *fakeActivitySimulator) IdleTime() (time.Duration, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.idle, s.err
}

func (s *fakeActivitySimulator) Nudge() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.nudges++
	if s.resets {
		s.idle = 0
	}
	return nil
}

func (s *fakeActivitySimulator) setIdle(idle time.Duration) {
	s.mu.Lock()
	s.idle = idle
	s.mu.Unlock()
}

func (s *fakeActivitySimulator) nudgeCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.nudges
}

func newTestManager(now time.Time, command func(Options, int) assertionProcess) *Manager {
	return &Manager{
		supported:        true,
		now:              func() time.Time { return now },
		command:          command,
		activityInterval: time.Hour,
		activityIdle:     30 * time.Second,
	}
}

func TestCaffeinateArgsByMode(t *testing.T) {
	tests := []struct {
		name    string
		options Options
		want    []string
	}{
		{
			name:    "display timed",
			options: Options{Mode: ModeDisplay, DurationMinutes: 90},
			want:    []string{"/usr/bin/caffeinate", "-d", "-u", "-i", "-s", "-w", "42", "-t", "5400"},
		},
		{
			name:    "system until stopped",
			options: Options{Mode: ModeSystem},
			want:    []string{"/usr/bin/caffeinate", "-i", "-s", "-w", "42"},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := caffeinateArgs(test.options, 42); !reflect.DeepEqual(got, test.want) {
				t.Fatalf("caffeinate args = %#v, want %#v", got, test.want)
			}
		})
	}
}

func TestKeepAwakeManagerStartsReplacesAndStopsAssertion(t *testing.T) {
	now := time.Date(2026, time.August, 8, 12, 0, 0, 0, time.Local)
	var requested []Options
	var processes []*fakeProcess
	manager := newTestManager(now, func(options Options, _ int) assertionProcess {
		requested = append(requested, options)
		process := newFakeProcess()
		processes = append(processes, process)
		return process
	})

	status, err := manager.Start(Options{DurationMinutes: 90})
	if err != nil {
		t.Fatal(err)
	}
	if !status.Supported || !status.Enabled || status.Mode != ModeDisplay || status.DurationMinutes != 90 || status.RemainingSeconds != 90*60 {
		t.Fatalf("started status = %+v", status)
	}
	if started, killed := processes[0].state(); !started || killed {
		t.Fatalf("first process = started %t, killed %t", started, killed)
	}

	status, err = manager.Start(Options{Mode: ModeSystem, SimulateActivity: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, killed := processes[0].state(); !killed {
		t.Fatal("replaced process was not stopped")
	}
	if !status.Enabled || status.Mode != ModeSystem || status.DurationMinutes != 0 || status.RemainingSeconds != 0 || status.EndsAt != "" {
		t.Fatalf("until-stopped status = %+v", status)
	}
	if status.SimulateActivity || requested[1].SimulateActivity {
		t.Fatalf("system mode must not simulate activity: status %+v, request %+v", status, requested[1])
	}

	manager.Stop()
	status = manager.Status()
	if status.Enabled {
		t.Fatalf("stopped status = %+v", status)
	}
	if status.Mode != ModeSystem {
		t.Fatalf("stopped status should keep the last mode, got %+v", status)
	}
	if _, killed := processes[1].state(); !killed {
		t.Fatal("active process was not stopped")
	}
}

func TestKeepAwakeManagerClearsStateWhenCaffeinateExits(t *testing.T) {
	process := newFakeProcess()
	manager := newTestManager(time.Now(), func(Options, int) assertionProcess { return process })
	if _, err := manager.Start(Options{DurationMinutes: 1}); err != nil {
		t.Fatal(err)
	}
	process.exit()
	deadline := time.Now().Add(time.Second)
	for manager.Status().Enabled {
		if time.Now().After(deadline) {
			t.Fatal("status still enabled after caffeinate exited")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestKeepAwakeActivitySimulation(t *testing.T) {
	tests := []struct {
		name       string
		idle       time.Duration
		resets     bool
		err        error
		wantState  string
		wantNudges int
	}{
		{name: "user active", idle: 5 * time.Second, resets: true, wantState: activityWaiting, wantNudges: 0},
		{name: "idle and nudge works", idle: 40 * time.Second, resets: true, wantState: activityActive, wantNudges: 1},
		{name: "idle and nudge ignored", idle: 40 * time.Second, resets: false, wantState: activityBlocked, wantNudges: 1},
		{name: "idle time unreadable", err: errors.New("no ioreg"), wantState: activityError, wantNudges: 0},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			process := newFakeProcess()
			simulator := &fakeActivitySimulator{idle: test.idle, resets: test.resets, err: test.err}
			manager := newTestManager(time.Now(), func(Options, int) assertionProcess { return process })
			manager.simulator = simulator
			// Run ticks synchronously instead of through the background loop.
			manager.activityInterval = time.Hour
			if _, err := manager.Start(Options{SimulateActivity: true}); err != nil {
				t.Fatal(err)
			}
			defer manager.Stop()
			manager.mu.Lock()
			runID := manager.runID
			manager.mu.Unlock()
			// The background loop also runs one immediate tick; wait for it
			// so the counts below are deterministic.
			waitFor(t, func() bool {
				return manager.Status().ActivityState != activityWaiting || test.wantState == activityWaiting
			})
			simulator.setIdle(test.idle)
			before := simulator.nudgeCount()
			manager.nudgeIfIdle(runID, make(chan struct{}))

			status := manager.Status()
			if status.ActivityState != test.wantState {
				t.Fatalf("activity state = %q, want %q (status %+v)", status.ActivityState, test.wantState, status)
			}
			if got := simulator.nudgeCount() - before; got != test.wantNudges {
				t.Fatalf("nudges = %d, want %d", got, test.wantNudges)
			}
			if (status.LastActivityAt != "") != (test.wantState == activityActive) {
				t.Fatalf("last activity = %q for state %q", status.LastActivityAt, status.ActivityState)
			}
		})
	}
}

// doJSON sends body as JSON to mux and returns the recorded response.
func doJSON(t *testing.T, mux http.Handler, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		reader = bytes.NewReader(data)
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(method, path, reader))
	return rec
}

func waitFor(t *testing.T, done func() bool) {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for !done() {
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for keep-awake state")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestKeepAwakeAPIValidatesRequestAndReturnsStatus(t *testing.T) {
	var requested []Options
	manager := newTestManager(time.Now(), func(options Options, _ int) assertionProcess {
		requested = append(requested, options)
		return newFakeProcess()
	})
	manager.simulator = &fakeActivitySimulator{}
	t.Cleanup(manager.Stop)
	s := http.NewServeMux()
	manager.Register(s)

	rec := doJSON(t, s, http.MethodPut, "/api/v1/system/keep-awake", map[string]any{
		"enabled": true, "duration_minutes": 0, "mode": "display", "simulate_activity": true,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("put status = %d body = %s", rec.Code, rec.Body.String())
	}
	var status Status
	if err := json.Unmarshal(rec.Body.Bytes(), &status); err != nil {
		t.Fatal(err)
	}
	if !status.Supported || !status.Enabled || status.DurationMinutes != 0 || !status.SimulateActivity || status.Mode != ModeDisplay {
		t.Fatalf("put response = %+v", status)
	}

	// Legacy shape: a positive duration starts a timed assertion.
	rec = doJSON(t, s, http.MethodPut, "/api/v1/system/keep-awake", map[string]int{"duration_minutes": 45})
	if rec.Code != http.StatusOK {
		t.Fatalf("legacy put status = %d body = %s", rec.Code, rec.Body.String())
	}
	if last := requested[len(requested)-1]; last.DurationMinutes != 45 || last.Mode != ModeDisplay {
		t.Fatalf("legacy request = %+v", last)
	}

	rec = doJSON(t, s, http.MethodGet, "/api/v1/system/keep-awake", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("get status = %d body = %s", rec.Code, rec.Body.String())
	}

	for _, body := range []any{
		map[string]any{"enabled": true, "duration_minutes": MaxMinutes + 1},
		map[string]any{"enabled": true, "mode": "screensaver"},
		map[string]int{},
	} {
		rec = doJSON(t, s, http.MethodPut, "/api/v1/system/keep-awake", body)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("body %v: status = %d body = %s", body, rec.Code, rec.Body.String())
		}
	}

	rec = doJSON(t, s, http.MethodPut, "/api/v1/system/keep-awake", map[string]bool{"enabled": false})
	if rec.Code != http.StatusOK {
		t.Fatalf("stop status = %d body = %s", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &status); err != nil {
		t.Fatal(err)
	}
	if status.Enabled {
		t.Fatalf("stop response = %+v", status)
	}
}

func TestKeepAwakeIsNoOpWhenUnsupported(t *testing.T) {
	manager := &Manager{supported: false, now: time.Now}
	status, err := manager.Start(Options{DurationMinutes: 60})
	if err != nil {
		t.Fatal(err)
	}
	if status.Supported || status.Enabled {
		t.Fatalf("unsupported status = %+v", status)
	}
}
