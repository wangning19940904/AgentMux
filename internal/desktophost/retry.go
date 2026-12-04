package desktophost

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptrace"
	"sync/atomic"
	"time"
)

// Some networks drop a share of new HTTPS connections to the hosted server
// (seen on 2026-12-04: about one request in ten from a Mac behind a
// proxy/TUN failed before reaching Cloudflare). unsentRetryTransport sends
// such a request again. It only repeats a request whose headers were never
// written, so the server cannot have seen it and even a POST is safe to
// repeat; once anything was sent, the error goes back to the Console.
type unsentRetryTransport struct {
	base     http.RoundTripper
	attempts int
	// maxBody is the largest body kept for a resend; a larger one is sent
	// once.
	maxBody int64
	// pause is the wait before the given retry (1, 2, …).
	pause func(retry int) time.Duration
}

func newUnsentRetryTransport(base http.RoundTripper) *unsentRetryTransport {
	return &unsentRetryTransport{
		base: base, attempts: 3, maxBody: 1 << 20,
		pause: func(retry int) time.Duration { return time.Duration(retry) * 250 * time.Millisecond },
	}
}

func (t *unsentRetryTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	var body []byte
	if request.Body != nil && request.Body != http.NoBody {
		head, err := io.ReadAll(io.LimitReader(request.Body, t.maxBody+1))
		if err != nil {
			_ = request.Body.Close()
			return nil, err
		}
		if int64(len(head)) > t.maxBody {
			// Too large to keep: send it once, as read so far plus the rest.
			once := request.Clone(request.Context())
			once.Body = struct {
				io.Reader
				io.Closer
			}{io.MultiReader(bytes.NewReader(head), request.Body), request.Body}
			return t.base.RoundTrip(once)
		}
		_ = request.Body.Close()
		body = head
	}

	for attempt := 1; ; attempt++ {
		var wrote atomic.Bool
		trace := &httptrace.ClientTrace{WroteHeaders: func() { wrote.Store(true) }}
		out := request.Clone(httptrace.WithClientTrace(request.Context(), trace))
		if body != nil {
			out.Body = io.NopCloser(bytes.NewReader(body))
			out.GetBody = func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(body)), nil }
			out.ContentLength = int64(len(body))
		}
		response, err := t.base.RoundTrip(out)
		if err == nil || wrote.Load() || attempt >= t.attempts || request.Context().Err() != nil {
			return response, err
		}
		timer := time.NewTimer(t.pause(attempt))
		select {
		case <-request.Context().Done():
			timer.Stop()
			return nil, request.Context().Err()
		case <-timer.C:
		}
	}
}
