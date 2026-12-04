// Package desktophost decides where the desktop app's AgentMux runs.
//
// The desktop app runs in one of two modes, chosen at first start and
// switchable at any time:
//
//   - local: AgentMux runs on this machine, in the app's own process, with
//     its own database and accounts (the machine is signed in to an account
//     whose password lives here).
//   - hosted: AgentMux runs on the central server. The app runs nothing
//     locally; its Console talks to the server's hub listener, and the person
//     signs in with an account registered there.
//
// In hosted mode the WebView still loads the Console bundled with the app and
// calls /api on its own wails:// origin. The native asset server hands those
// calls to NewHostedProxy, which forwards them to the server and keeps the
// server's session cookie in Go (WebKit keeps no cookies for a custom
// scheme), saved in a file only this user can read.
package desktophost

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// Mode is where AgentMux runs for the desktop app.
type Mode string

const (
	// ModeUnset is a first start: the person has not chosen yet.
	ModeUnset Mode = ""
	// ModeLocal runs AgentMux on this machine.
	ModeLocal Mode = "local"
	// ModeHosted uses AgentMux on the central server.
	ModeHosted Mode = "hosted"
)

// ParseMode accepts "local" or "hosted".
func ParseMode(raw string) (Mode, error) {
	switch mode := Mode(strings.TrimSpace(strings.ToLower(raw))); mode {
	case ModeLocal, ModeHosted:
		return mode, nil
	default:
		return ModeUnset, fmt.Errorf("unknown hosting mode %q; use %q or %q", raw, ModeLocal, ModeHosted)
	}
}

// DefaultHostedURL is the central server's public address.
const DefaultHostedURL = "https://agentmux.firebringer.cc"

// EnvHostedURL overrides the hosted server, for testing against another one.
const EnvHostedURL = "AGENTMUX_HOSTED_URL"

// State is the saved choice.
type State struct {
	Mode Mode `json:"mode"`
	// HostedURL replaces DefaultHostedURL when set.
	HostedURL string `json:"hosted_url,omitempty"`
}

// StateFile and SessionFile are kept in the app's settings directory.
const (
	StateFile   = "desktop-hosting.json"
	SessionFile = "desktop-hosted-session.json"
)

// LoadState reads the saved choice; exists is false when there is none yet.
func LoadState(path string) (state State, exists bool, err error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return State{}, false, nil
	}
	if err != nil {
		return State{}, false, err
	}
	if err := json.Unmarshal(data, &state); err != nil {
		return State{}, false, fmt.Errorf("read %s: %w", path, err)
	}
	if state.Mode != ModeUnset {
		if state.Mode, err = ParseMode(string(state.Mode)); err != nil {
			return State{}, false, err
		}
	}
	return state, true, nil
}

// SaveState writes the choice.
func SaveState(path string, state State) error {
	data, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(path, append(data, '\n'))
}

// HostedURL is the server hosted mode uses: the environment override, else
// the saved one, else DefaultHostedURL.
func HostedURL(state State) (*url.URL, error) {
	raw := strings.TrimSpace(os.Getenv(EnvHostedURL))
	if raw == "" {
		raw = strings.TrimSpace(state.HostedURL)
	}
	if raw == "" {
		raw = DefaultHostedURL
	}
	return ParseHostedURL(raw)
}

// ParseHostedURL accepts an https origin, or plain http on a loopback host
// (a test server on this machine). Paths, queries and credentials are not
// allowed: the Console's API lives at the server's root.
func ParseHostedURL(raw string) (*url.URL, error) {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || parsed.Host == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" ||
		strings.Trim(parsed.Path, "/") != "" {
		return nil, fmt.Errorf("invalid hosted AgentMux address %q", raw)
	}
	switch parsed.Scheme {
	case "https":
	case "http":
		if !loopbackHost(parsed.Hostname()) {
			return nil, fmt.Errorf("hosted AgentMux address %q must use https", raw)
		}
	default:
		return nil, fmt.Errorf("invalid hosted AgentMux address %q", raw)
	}
	return &url.URL{Scheme: parsed.Scheme, Host: strings.ToLower(parsed.Host)}, nil
}

func loopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// SessionJar keeps the hosted server's cookies for the app: the account
// session above all. It holds the cookies of one server only and saves them
// so the person stays signed in across restarts.
type SessionJar struct {
	mu      sync.Mutex
	path    string
	server  string
	cookies map[string]savedCookie
	now     func() time.Time
}

type savedCookie struct {
	Value   string    `json:"value"`
	Expires time.Time `json:"expires,omitempty"`
}

type sessionFile struct {
	Server  string                 `json:"server"`
	Cookies map[string]savedCookie `json:"cookies"`
}

// OpenSessionJar loads the cookies saved for server at path. Cookies saved
// for another server are dropped.
func OpenSessionJar(path string, server *url.URL) (*SessionJar, error) {
	jar := &SessionJar{path: path, server: server.String(), cookies: map[string]savedCookie{}, now: time.Now}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return jar, nil
	}
	if err != nil {
		return jar, err
	}
	var saved sessionFile
	if err := json.Unmarshal(data, &saved); err != nil {
		// A damaged file only means signing in again.
		return jar, nil
	}
	if saved.Server == jar.server {
		for name, cookie := range saved.Cookies {
			jar.cookies[name] = cookie
		}
	}
	return jar, nil
}

// Header is the Cookie header for a request to the server, or "".
func (j *SessionJar) Header() string {
	j.mu.Lock()
	defer j.mu.Unlock()
	now := j.now()
	names := make([]string, 0, len(j.cookies))
	for name, cookie := range j.cookies {
		if !cookie.Expires.IsZero() && !cookie.Expires.After(now) {
			continue
		}
		names = append(names, name)
	}
	sort.Strings(names)
	parts := make([]string, 0, len(names))
	for _, name := range names {
		parts = append(parts, (&http.Cookie{Name: name, Value: j.cookies[name].Value}).String())
	}
	return strings.Join(parts, "; ")
}

// Capture takes the cookies a response sets or clears and saves the jar
// when anything changed.
func (j *SessionJar) Capture(response *http.Response) error {
	set := response.Cookies()
	if len(set) == 0 {
		return nil
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	now := j.now()
	for _, cookie := range set {
		expires := cookie.Expires
		if cookie.MaxAge > 0 {
			expires = now.Add(time.Duration(cookie.MaxAge) * time.Second)
		}
		if cookie.MaxAge < 0 || cookie.Value == "" || (!expires.IsZero() && !expires.After(now)) {
			delete(j.cookies, cookie.Name)
			continue
		}
		j.cookies[cookie.Name] = savedCookie{Value: cookie.Value, Expires: expires}
	}
	return j.saveLocked()
}

// Clear forgets every cookie, signing the app out of the server locally.
func (j *SessionJar) Clear() error {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.cookies = map[string]savedCookie{}
	err := os.Remove(j.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

func (j *SessionJar) saveLocked() error {
	if len(j.cookies) == 0 {
		err := os.Remove(j.path)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	data, err := json.Marshal(sessionFile{Server: j.server, Cookies: j.cookies})
	if err != nil {
		return err
	}
	return writeFileAtomic(j.path, data)
}

// Headers the WebView sends that must not reach the hosted server: the local
// daemon's credentials and the marker that makes a request the machine's own.
var localOnlyHeaders = []string{"Authorization", "Cookie", "X-AgentMux-Desktop"}

// NewHostedProxy forwards the WebView's /api calls to server. The session
// travels as a cookie from jar; cookies the server sets are kept in jar and
// never handed to the WebView. A request lost before it reached the server
// is sent again (unsentRetryTransport). errorHandler answers when the server
// cannot be reached.
func NewHostedProxy(server *url.URL, jar *SessionJar, errorHandler func(http.ResponseWriter, *http.Request, error)) *httputil.ReverseProxy {
	origin := server.String()
	return &httputil.ReverseProxy{
		Transport: newUnsentRetryTransport(http.DefaultTransport),
		Rewrite: func(request *httputil.ProxyRequest) {
			request.SetURL(server)
			out := request.Out
			for _, name := range localOnlyHeaders {
				out.Header.Del(name)
			}
			if cookie := jar.Header(); cookie != "" {
				out.Header.Set("Cookie", cookie)
			}
			// The page's own origin is wails://; to the server the app is a
			// first-party client of its Console.
			if out.Header.Get("Origin") != "" {
				out.Header.Set("Origin", origin)
			}
			out.Header.Del("Referer")
		},
		ModifyResponse: func(response *http.Response) error {
			_ = jar.Capture(response)
			response.Header.Del("Set-Cookie")
			return nil
		},
		ErrorHandler: errorHandler,
	}
}

func writeFileAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	file, err := os.CreateTemp(dir, ".agentmux-hosting-*")
	if err != nil {
		return err
	}
	tmp := file.Name()
	defer os.Remove(tmp)
	if err := file.Chmod(0o600); err != nil {
		_ = file.Close()
		return err
	}
	if _, err := file.Write(data); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
