package desktophost

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestParseMode(t *testing.T) {
	for raw, want := range map[string]Mode{"local": ModeLocal, " Hosted ": ModeHosted} {
		got, err := ParseMode(raw)
		if err != nil || got != want {
			t.Fatalf("ParseMode(%q) = %q, %v; want %q", raw, got, err, want)
		}
	}
	for _, raw := range []string{"", "cloud", "remote"} {
		if _, err := ParseMode(raw); err == nil {
			t.Fatalf("ParseMode(%q) accepted", raw)
		}
	}
}

func TestStateRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings", StateFile)
	if _, exists, err := LoadState(path); err != nil || exists {
		t.Fatalf("missing state: exists=%v err=%v", exists, err)
	}
	if err := SaveState(path, State{Mode: ModeHosted}); err != nil {
		t.Fatal(err)
	}
	state, exists, err := LoadState(path)
	if err != nil || !exists || state.Mode != ModeHosted {
		t.Fatalf("LoadState = %+v, %v, %v", state, exists, err)
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("state file mode = %v, %v", info.Mode().Perm(), err)
	}
	if err := os.WriteFile(path, []byte(`{"mode":"cloud"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := LoadState(path); err == nil {
		t.Fatal("unknown saved mode accepted")
	}
}

func TestHostedURL(t *testing.T) {
	t.Setenv(EnvHostedURL, "")
	got, err := HostedURL(State{})
	if err != nil || got.String() != DefaultHostedURL {
		t.Fatalf("default = %v, %v", got, err)
	}
	got, err = HostedURL(State{HostedURL: "https://Example.com/"})
	if err != nil || got.String() != "https://example.com" {
		t.Fatalf("saved = %v, %v", got, err)
	}
	t.Setenv(EnvHostedURL, "http://127.0.0.1:18990")
	got, err = HostedURL(State{HostedURL: "https://example.com"})
	if err != nil || got.String() != "http://127.0.0.1:18990" {
		t.Fatalf("env = %v, %v", got, err)
	}
	for _, bad := range []string{"http://example.com", "https://user@example.com", "https://example.com/console", "ftp://example.com", "example.com"} {
		if _, err := ParseHostedURL(bad); err == nil {
			t.Fatalf("ParseHostedURL(%q) accepted", bad)
		}
	}
}

func TestSessionJarKeepsCookiesPerServer(t *testing.T) {
	path := filepath.Join(t.TempDir(), SessionFile)
	server, _ := url.Parse("https://hub.example")
	jar, err := OpenSessionJar(path, server)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	jar.now = func() time.Time { return now }
	response := &http.Response{Header: http.Header{"Set-Cookie": {
		"agentmux_console=amxs_abc; Path=/; HttpOnly; Secure; Max-Age=3600",
		"short=1; Max-Age=10",
	}}}
	if err := jar.Capture(response); err != nil {
		t.Fatal(err)
	}
	if got := jar.Header(); got != "agentmux_console=amxs_abc; short=1" {
		t.Fatalf("Header = %q", got)
	}
	now = now.Add(time.Minute)
	if got := jar.Header(); got != "agentmux_console=amxs_abc" {
		t.Fatalf("Header after expiry = %q", got)
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("session file mode = %v, %v", info, err)
	}

	reopened, err := OpenSessionJar(path, server)
	if err != nil || !strings.Contains(reopened.Header(), "agentmux_console=amxs_abc") {
		t.Fatalf("reopened jar = %q, %v", reopened.Header(), err)
	}
	other, _ := url.Parse("https://other.example")
	if foreign, _ := OpenSessionJar(path, other); foreign.Header() != "" {
		t.Fatalf("another server's jar = %q", foreign.Header())
	}

	// Signing out clears the cookie, and an empty jar leaves no file.
	clear := &http.Response{Header: http.Header{"Set-Cookie": {"agentmux_console=; Path=/; Max-Age=0", "short=; Max-Age=0"}}}
	if err := reopened.Capture(clear); err != nil {
		t.Fatal(err)
	}
	if reopened.Header() != "" {
		t.Fatalf("Header after sign-out = %q", reopened.Header())
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("session file left after sign-out: %v", err)
	}
}

func TestHostedProxyCarriesSessionAndHidesLocalCredentials(t *testing.T) {
	var seen *http.Request
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = r.Clone(r.Context())
		if r.URL.Path == "/api/v1/auth/sign-in" {
			http.SetCookie(w, &http.Cookie{Name: "agentmux_console", Value: "amxs_new", Path: "/", HttpOnly: true})
		}
		_, _ = io.WriteString(w, `{"ok":true}`)
	}))
	defer upstream.Close()
	server, _ := url.Parse(upstream.URL)
	jar, err := OpenSessionJar(filepath.Join(t.TempDir(), SessionFile), server)
	if err != nil {
		t.Fatal(err)
	}
	proxy := NewHostedProxy(server, jar, nil)

	request := httptest.NewRequest(http.MethodPost, "wails://wails.localhost/api/v1/auth/sign-in", strings.NewReader(`{}`))
	request.Header.Set("Authorization", "Bearer local-bridge-token")
	request.Header.Set("X-AgentMux-Desktop", "1")
	request.Header.Set("X-AgentMux-Console", "1")
	request.Header.Set("Cookie", "webview=1")
	request.Header.Set("Origin", "wails://wails.localhost")
	recorder := httptest.NewRecorder()
	proxy.ServeHTTP(recorder, request)

	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d", recorder.Code)
	}
	if got := recorder.Header().Values("Set-Cookie"); len(got) != 0 {
		t.Fatalf("Set-Cookie reached the WebView: %v", got)
	}
	if seen.Header.Get("Authorization") != "" || seen.Header.Get("X-AgentMux-Desktop") != "" || seen.Header.Get("Cookie") != "" {
		t.Fatalf("local credentials reached the server: %v", seen.Header)
	}
	if seen.Header.Get("X-AgentMux-Console") != "1" {
		t.Fatal("Console header dropped")
	}
	if seen.Header.Get("Origin") != upstream.URL || seen.Host != server.Host {
		t.Fatalf("origin = %q host = %q", seen.Header.Get("Origin"), seen.Host)
	}

	next := httptest.NewRequest(http.MethodGet, "wails://wails.localhost/api/v1/auth/session", nil)
	proxy.ServeHTTP(httptest.NewRecorder(), next)
	if got := seen.Header.Get("Cookie"); got != "agentmux_console=amxs_new" {
		t.Fatalf("session cookie = %q", got)
	}
	if seen.URL.Path != "/api/v1/auth/session" {
		t.Fatalf("path = %q", seen.URL.Path)
	}
}
