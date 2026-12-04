package desktophost

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptrace"
	"strings"
	"testing"
	"time"
)

// scriptedTransport answers each round trip from a script: written says the
// headers went out before the failure.
type scriptedTransport struct {
	steps  []scriptedStep
	bodies []string
}

type scriptedStep struct {
	written bool
	err     error
}

func (s *scriptedTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	body := ""
	if request.Body != nil {
		data, _ := io.ReadAll(request.Body)
		body = string(data)
	}
	s.bodies = append(s.bodies, body)
	step := scriptedStep{}
	if len(s.steps) > 0 {
		step, s.steps = s.steps[0], s.steps[1:]
	}
	if step.written {
		if trace := httptrace.ContextClientTrace(request.Context()); trace != nil && trace.WroteHeaders != nil {
			trace.WroteHeaders()
		}
	}
	if step.err != nil {
		return nil, step.err
	}
	return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("ok")), Request: request}, nil
}

func retryTransportFor(base http.RoundTripper) *unsentRetryTransport {
	transport := newUnsentRetryTransport(base)
	transport.pause = func(int) time.Duration { return 0 }
	return transport
}

func TestUnsentRetryTransportResendsARequestTheServerNeverSaw(t *testing.T) {
	dropped := errors.New("connection reset during TLS handshake")
	base := &scriptedTransport{steps: []scriptedStep{{err: dropped}, {err: dropped}, {}}}
	request, _ := http.NewRequest(http.MethodPost, "https://hub.example/api/v1/auth/google/exchange", strings.NewReader(`{"verifier":"v"}`))
	response, err := retryTransportFor(base).RoundTrip(request)
	if err != nil {
		t.Fatalf("round trip: %v", err)
	}
	if response.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", response.StatusCode)
	}
	if len(base.bodies) != 3 {
		t.Fatalf("attempts = %d, want 3", len(base.bodies))
	}
	for _, body := range base.bodies {
		if body != `{"verifier":"v"}` {
			t.Fatalf("resent body = %q", body)
		}
	}
}

func TestUnsentRetryTransportGivesUpAfterItsAttempts(t *testing.T) {
	dropped := errors.New("dropped")
	base := &scriptedTransport{steps: []scriptedStep{{err: dropped}, {err: dropped}, {err: dropped}, {}}}
	request, _ := http.NewRequest(http.MethodGet, "https://hub.example/api/v1/auth/session", nil)
	if _, err := retryTransportFor(base).RoundTrip(request); !errors.Is(err, dropped) {
		t.Fatalf("err = %v, want the last failure", err)
	}
	if len(base.bodies) != 3 {
		t.Fatalf("attempts = %d, want 3", len(base.bodies))
	}
}

func TestUnsentRetryTransportNeverRepeatsARequestThatWentOut(t *testing.T) {
	lost := errors.New("response lost")
	base := &scriptedTransport{steps: []scriptedStep{{written: true, err: lost}, {}}}
	request, _ := http.NewRequest(http.MethodPost, "https://hub.example/api/v1/auth/google/exchange", strings.NewReader(`{}`))
	if _, err := retryTransportFor(base).RoundTrip(request); !errors.Is(err, lost) {
		t.Fatalf("err = %v, want the failure", err)
	}
	if len(base.bodies) != 1 {
		t.Fatalf("attempts = %d, want 1: the server may have acted on it", len(base.bodies))
	}
}

func TestUnsentRetryTransportSendsALargeBodyOnce(t *testing.T) {
	dropped := errors.New("dropped")
	base := &scriptedTransport{steps: []scriptedStep{{err: dropped}, {}}}
	transport := retryTransportFor(base)
	transport.maxBody = 4
	request, _ := http.NewRequest(http.MethodPost, "https://hub.example/api/v1/upload", strings.NewReader("0123456789"))
	if _, err := transport.RoundTrip(request); !errors.Is(err, dropped) {
		t.Fatalf("err = %v", err)
	}
	if len(base.bodies) != 1 || base.bodies[0] != "0123456789" {
		t.Fatalf("bodies = %q, want the whole body sent once", base.bodies)
	}
}
