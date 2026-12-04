package server

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wangning19940904/AgentMux/core"
	mailerpkg "github.com/wangning19940904/AgentMux/mailer"
	"github.com/wangning19940904/AgentMux/store"
)

// Email addresses, password resets and Google sign-in on accounts.

type fakeMailer struct {
	mu   sync.Mutex
	sent []mailerpkg.Message
}

func (m *fakeMailer) Send(_ context.Context, message mailerpkg.Message) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sent = append(m.sent, message)
	return nil
}

func (m *fakeMailer) all() []mailerpkg.Message {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]mailerpkg.Message(nil), m.sent...)
}

// waitFor a message to an address; forgot-password sends in the background.
func (m *fakeMailer) waitFor(t *testing.T, to string) mailerpkg.Message {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		for _, message := range m.all() {
			if message.To == to {
				return message
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("no mail to %s; sent %+v", to, m.all())
	return mailerpkg.Message{}
}

var linkToken = regexp.MustCompile(`(reset_token|verify_token)=([A-Za-z0-9_\-]+)`)

func tokenIn(t *testing.T, message mailerpkg.Message) string {
	t.Helper()
	match := linkToken.FindStringSubmatch(message.Text)
	if match == nil {
		t.Fatalf("no link in %q", message.Text)
	}
	return match[2]
}

func newIdentityHost(t *testing.T) (accountHost, *fakeMailer) {
	t.Helper()
	host := newAccountHost(t, true)
	mail := &fakeMailer{}
	host.srv.mailer = mail
	host.srv.cfg.Server.ConsoleURL = host.url
	if _, err := host.st.CreateFirstAdmin(context.Background(), store.NewAccount{Login: "root", Password: "root-password-1"}); err != nil {
		t.Fatal(err)
	}
	return host, mail
}

func approve(t *testing.T, host accountHost, login string) {
	t.Helper()
	account, err := host.st.GetAccountByLogin(context.Background(), login)
	if err != nil || account == nil {
		t.Fatalf("account %s: %v", login, err)
	}
	active := core.AccountStatusActive
	if _, err := host.st.UpdateAccount(context.Background(), account.ID, store.AccountUpdate{Status: &active}); err != nil {
		t.Fatal(err)
	}
}

var signupCode = regexp.MustCompile(`\b(\d{6})\b`)

func TestSigningUpProvesTheAddressWithACodeAndSignsInByIt(t *testing.T) {
	host, mail := newIdentityHost(t)
	alice := host.browser(t)
	if state := alice.session(); !state.PasswordReset {
		t.Fatalf("a hub that can send email offers a reset: %+v", state)
	}

	var identified identifyResponse
	alice.mustOK(http.MethodPost, "/api/v1/auth/identify", map[string]string{"login": "Alice@Example.com"}, &identified)
	if identified.State != store.LoginUnregistered || identified.Email != "alice@example.com" || identified.Login != "alice" {
		t.Fatalf("an unknown address suggests a login: %+v", identified)
	}
	// Where email works, a sign-up needs an address and its code.
	if code := alice.do(http.MethodPost, "/api/v1/auth/register", map[string]any{"login": "alice", "password": "alice-password-1"}, nil); code != http.StatusBadRequest {
		t.Fatalf("a sign-up without an address = %d", code)
	}
	alice.mustOK(http.MethodPost, "/api/v1/auth/register/code", map[string]string{"email": "Alice@Example.com"}, nil)
	message := mail.waitFor(t, "alice@example.com")
	match := signupCode.FindStringSubmatch(message.Subject)
	if match == nil || !strings.Contains(message.Text, match[1]) {
		t.Fatalf("code mail = %+v", message)
	}
	if code := alice.do(http.MethodPost, "/api/v1/auth/register", map[string]any{"login": "alice", "password": "alice-password-1", "email": "alice@example.com", "email_code": "000000"}, nil); code != http.StatusBadRequest {
		t.Fatalf("a wrong code = %d", code)
	}
	alice.mustOK(http.MethodPost, "/api/v1/auth/register", map[string]any{"login": "alice", "password": "alice-password-1", "email": "alice@example.com", "email_code": match[1]}, nil)
	account, _ := host.st.GetAccountByLogin(context.Background(), "alice")
	if account.Email != "alice@example.com" || !account.EmailVerified || account.Status != core.AccountStatusPending {
		t.Fatalf("registered = %+v", account)
	}
	// The code is spent, and the address is taken.
	bob := host.browser(t)
	if code := bob.do(http.MethodPost, "/api/v1/auth/register", map[string]any{"login": "bob", "password": "bob-password-11", "email": "alice@example.com", "email_code": match[1]}, nil); code != http.StatusGone && code != http.StatusConflict {
		t.Fatalf("reusing the code = %d", code)
	}
	if code := bob.do(http.MethodPost, "/api/v1/auth/register/code", map[string]string{"email": "ALICE@example.com"}, nil); code != http.StatusConflict {
		t.Fatalf("a code for a taken address = %d", code)
	}

	approve(t, host, "alice")
	alice.mustOK(http.MethodPost, "/api/v1/auth/identify", map[string]string{"login": "alice@example.com"}, &identified)
	if identified.State != store.LoginRegistered || identified.Login != "alice" {
		t.Fatalf("a known address names its login: %+v", identified)
	}
	if code := alice.signIn("ALICE@example.com", "alice-password-1"); code != http.StatusOK {
		t.Fatalf("sign-in by address = %d", code)
	}
	if state := alice.session(); state.Account == nil || state.Account.Login != "alice" {
		t.Fatalf("signed in as %+v", state.Account)
	}
}

func TestAForgottenPasswordIsResetByAnEmailedLink(t *testing.T) {
	host, mail := newIdentityHost(t)
	ctx := context.Background()
	account, err := host.st.CreateAccount(ctx, store.NewAccount{Login: "carol", Password: "carol-password-1", Email: "carol@example.com", EmailVerified: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := host.st.CreateAccount(ctx, store.NewAccount{Login: "dave", Password: "dave-password-11", Email: "dave@example.com"}); err != nil {
		t.Fatal(err)
	}
	old := host.browser(t)
	if code := old.signIn("carol", "carol-password-1"); code != http.StatusOK {
		t.Fatalf("sign-in = %d", code)
	}

	// The answer does not say whether an address has an account, and an
	// unconfirmed address gets no link.
	visitor := host.browser(t)
	var known, unknown, unconfirmed map[string]any
	visitor.mustOK(http.MethodPost, "/api/v1/auth/password/forgot", map[string]string{"login": "carol@example.com"}, &known)
	visitor.mustOK(http.MethodPost, "/api/v1/auth/password/forgot", map[string]string{"login": "nobody@example.com"}, &unknown)
	visitor.mustOK(http.MethodPost, "/api/v1/auth/password/forgot", map[string]string{"login": "dave@example.com"}, &unconfirmed)
	if known["message"] != unknown["message"] || known["message"] != unconfirmed["message"] {
		t.Fatalf("answers differ: %v / %v / %v", known, unknown, unconfirmed)
	}
	reset := mail.waitFor(t, "carol@example.com")
	time.Sleep(50 * time.Millisecond)
	for _, message := range mail.all() {
		if message.To != "carol@example.com" {
			t.Fatalf("mail went to %s", message.To)
		}
	}

	token := tokenIn(t, reset)
	if code := visitor.do(http.MethodPost, "/api/v1/auth/password/reset", map[string]string{"token": token, "password": "short"}, nil); code != http.StatusBadRequest {
		t.Fatalf("a short password = %d", code)
	}
	var done map[string]any
	visitor.mustOK(http.MethodPost, "/api/v1/auth/password/reset", map[string]string{"token": token, "password": "carol-new-password"}, &done)
	if done["signed_in"] != true {
		t.Fatalf("reset = %v", done)
	}
	if state := visitor.session(); state.Account == nil || state.Account.ID != account.ID {
		t.Fatalf("the reset signs the browser in: %+v", state)
	}
	// The session that knew the old password is over, the link is spent,
	// and only the new password works.
	if state := old.session(); state.Authenticated {
		t.Fatal("the old session survived the reset")
	}
	if code := visitor.do(http.MethodPost, "/api/v1/auth/password/reset", map[string]string{"token": token, "password": "another-password-1"}, nil); code != http.StatusGone {
		t.Fatalf("a used link = %d", code)
	}
	if code := host.browser(t).signIn("carol", "carol-password-1"); code != http.StatusUnauthorized {
		t.Fatalf("old password = %d", code)
	}
	if code := host.browser(t).signIn("carol@example.com", "carol-new-password"); code != http.StatusOK {
		t.Fatalf("new password = %d", code)
	}
}

func TestChangingOwnEmailSendsACheck(t *testing.T) {
	host, mail := newIdentityHost(t)
	if _, err := host.st.CreateAccount(context.Background(), store.NewAccount{Login: "erin", Password: "erin-password-11"}); err != nil {
		t.Fatal(err)
	}
	erin := host.browser(t)
	if code := erin.signIn("erin", "erin-password-11"); code != http.StatusOK {
		t.Fatalf("sign-in = %d", code)
	}
	var changed struct {
		Account          core.Account `json:"account"`
		VerificationSent bool         `json:"verification_sent"`
	}
	erin.mustOK(http.MethodPost, "/api/v1/auth/email", map[string]string{"email": "erin@example.com"}, &changed)
	if changed.Account.Email != "erin@example.com" || changed.Account.EmailVerified || !changed.VerificationSent {
		t.Fatalf("changed = %+v", changed)
	}
	first := tokenIn(t, mail.waitFor(t, "erin@example.com"))
	erin.mustOK(http.MethodPost, "/api/v1/auth/email/resend", nil, nil)
	// Only the newest link works.
	if code := erin.do(http.MethodPost, "/api/v1/auth/email/verify", map[string]string{"token": first}, nil); code != http.StatusGone {
		t.Fatalf("an older link = %d", code)
	}
	messages := mail.all()
	erin.mustOK(http.MethodPost, "/api/v1/auth/email/verify", map[string]string{"token": tokenIn(t, messages[len(messages)-1])}, nil)
}

// fakeGoogle answers the token endpoint with an ID token for the claims a
// test sets per code.
type fakeGoogle struct {
	mu     sync.Mutex
	claims map[string]map[string]any
	server *httptest.Server
}

func newFakeGoogle(t *testing.T) *fakeGoogle {
	g := &fakeGoogle{claims: map[string]map[string]any{}}
	g.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		g.mu.Lock()
		claims, ok := g.claims[r.PostForm.Get("code")]
		g.mu.Unlock()
		if !ok || r.PostForm.Get("client_secret") != "google-secret" || r.PostForm.Get("code_verifier") == "" {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":"invalid_grant"}`))
			return
		}
		header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"RS256"}`))
		payload, _ := json.Marshal(claims)
		_ = json.NewEncoder(w).Encode(map[string]string{"id_token": header + "." + base64.RawURLEncoding.EncodeToString(payload) + ".sig"})
	}))
	t.Cleanup(g.server.Close)
	return g
}

func withGoogle(t *testing.T, host accountHost) *fakeGoogle {
	t.Helper()
	google := newFakeGoogle(t)
	host.srv.cfg.Auth.Google.ClientID = "client-1"
	host.srv.cfg.Auth.Google.ClientSecret = "google-secret"
	host.srv.googleEndpoints = googleEndpointsConfig{authorize: "https://accounts.example/auth", token: google.server.URL}
	return google
}

// noRedirects returns the browser's client that stops at redirects.
func (b *browser) noRedirects() *http.Client {
	return &http.Client{Jar: b.client.Jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

// googleSignIn runs a browser through start and callback, as Google would
// with an account of these claims, and returns where the callback sent it.
func (g *fakeGoogle) signIn(t *testing.T, b *browser, start string, claims map[string]any) *http.Response {
	t.Helper()
	client := b.noRedirects()
	// A navigation from the Console's own page, as the link button is.
	request, _ := http.NewRequest(http.MethodGet, b.host.url+start, nil)
	request.Header.Set("Sec-Fetch-Site", "same-origin")
	response, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusFound {
		t.Fatalf("start = %d", response.StatusCode)
	}
	location, _ := url.Parse(response.Header.Get("Location"))
	query := location.Query()
	if query.Get("client_id") != "client-1" || query.Get("redirect_uri") != b.host.url+googleCallbackPath || query.Get("code_challenge_method") != "S256" {
		t.Fatalf("authorize = %s", location)
	}
	code := "code-" + query.Get("state")
	full := map[string]any{"iss": "https://accounts.google.com", "aud": "client-1", "exp": time.Now().Add(time.Hour).Unix(), "nonce": query.Get("nonce")}
	for key, value := range claims {
		full[key] = value
	}
	g.mu.Lock()
	g.claims[code] = full
	g.mu.Unlock()
	callback, err := client.Get(b.host.url + googleCallbackPath + "?" + url.Values{"state": {query.Get("state")}, "code": {code}}.Encode())
	if err != nil {
		t.Fatal(err)
	}
	callback.Body.Close()
	return callback
}

func TestGoogleRegistersWaitsForApprovalThenSignsIn(t *testing.T) {
	host, _ := newIdentityHost(t)
	google := withGoogle(t, host)
	frank := host.browser(t)
	state := frank.session()
	if state.GoogleStartURL != host.url+"/api/v1/auth/google/start" {
		t.Fatalf("session = %+v", state)
	}
	claims := map[string]any{"sub": "g-frank", "email": "Frank@Example.com", "email_verified": true, "hd": "example.com", "name": "Frank"}

	back := google.signIn(t, frank, "/api/v1/auth/google/start", claims)
	if back.StatusCode != http.StatusSeeOther || back.Header.Get("Location") != "/?google=pending" {
		t.Fatalf("first sign-in = %d %s", back.StatusCode, back.Header.Get("Location"))
	}
	account, _ := host.st.GetAccountByGoogle(context.Background(), "g-frank")
	if account == nil || account.Login != "frank" || account.Email != "frank@example.com" || !account.EmailVerified || account.Status != core.AccountStatusPending || account.HasPassword {
		t.Fatalf("registered = %+v", account)
	}
	approve(t, host, "frank")
	back = google.signIn(t, frank, "/api/v1/auth/google/start", claims)
	if back.Header.Get("Location") != "/" {
		t.Fatalf("after approval = %s", back.Header.Get("Location"))
	}
	if state := frank.session(); state.Account == nil || state.Account.Login != "frank" {
		t.Fatalf("signed in as %+v", state.Account)
	}

	// An account with only Google sets its first password without a
	// current one.
	frank.mustOK(http.MethodPost, "/api/v1/auth/password", map[string]string{"new_password": "frank-password-1"}, nil)
	if code := host.browser(t).signIn("frank@example.com", "frank-password-1"); code != http.StatusOK {
		t.Fatalf("password sign-in = %d", code)
	}
	// From then on the current password is needed.
	if code := frank.do(http.MethodPost, "/api/v1/auth/password", map[string]string{"new_password": "frank-password-2"}, nil); code != http.StatusForbidden {
		t.Fatalf("change without current = %d", code)
	}
}

func TestGoogleLinksByConfirmedAddressOnly(t *testing.T) {
	host, _ := newIdentityHost(t)
	google := withGoogle(t, host)
	ctx := context.Background()
	if _, err := host.st.CreateAccount(ctx, store.NewAccount{Login: "gina", Password: "gina-password-1", Email: "gina@example.com", EmailVerified: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := host.st.CreateAccount(ctx, store.NewAccount{Login: "hank", Password: "hank-password-1", Email: "hank@example.com"}); err != nil {
		t.Fatal(err)
	}
	gina := host.browser(t)
	// A non-hosted Google account is not proof of current mailbox ownership.
	if back := google.signIn(t, gina, "/api/v1/auth/google/start", map[string]any{"sub": "g-other", "email": "gina@example.com", "email_verified": true}); !strings.Contains(back.Header.Get("Location"), "google_error=") {
		t.Fatalf("non-hosted address = %s", back.Header.Get("Location"))
	}
	if account, _ := host.st.GetAccountByLogin(ctx, "gina"); account.GoogleLinked {
		t.Fatal("non-hosted address was linked")
	}
	if back := google.signIn(t, gina, "/api/v1/auth/google/start", map[string]any{"sub": "g-gina", "email": "gina@example.com", "email_verified": true, "hd": "example.com"}); back.Header.Get("Location") != "/" {
		t.Fatalf("gina = %s", back.Header.Get("Location"))
	}
	if account, _ := host.st.GetAccountByLogin(ctx, "gina"); !account.GoogleLinked {
		t.Fatalf("gina not linked: %+v", account)
	}
	hank := host.browser(t)
	back := google.signIn(t, hank, "/api/v1/auth/google/start", map[string]any{"sub": "g-hank", "email": "hank@example.com", "email_verified": true, "hd": "example.com"})
	if !strings.Contains(back.Header.Get("Location"), "google_error=") || !strings.Contains(back.Header.Get("Location"), "never+confirmed") {
		t.Fatalf("an unconfirmed address = %s", back.Header.Get("Location"))
	}
	if account, _ := host.st.GetAccountByLogin(ctx, "hank"); account.GoogleLinked {
		t.Fatal("an unconfirmed address was linked")
	}
	// Signed in, hank links Google himself.
	if code := hank.signIn("hank", "hank-password-1"); code != http.StatusOK {
		t.Fatal(code)
	}
	if back := google.signIn(t, hank, "/api/v1/auth/google/start?mode=link", map[string]any{"sub": "g-hank", "email": "hank@example.com", "email_verified": true}); back.Header.Get("Location") != "/?google=linked" {
		t.Fatalf("link = %s", back.Header.Get("Location"))
	}
	if account, _ := host.st.GetAccountByLogin(ctx, "hank"); !account.GoogleLinked {
		t.Fatal("not linked")
	}
	hank.mustOK(http.MethodPost, "/api/v1/auth/google/unlink", nil, nil)
}

func TestGoogleCallbackNeedsTheBrowserThatStarted(t *testing.T) {
	host, _ := newIdentityHost(t)
	withGoogle(t, host)
	attacker, victim := host.browser(t), host.browser(t)
	response, err := attacker.noRedirects().Get(host.url + "/api/v1/auth/google/start")
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	location, _ := url.Parse(response.Header.Get("Location"))
	back, err := victim.noRedirects().Get(host.url + googleCallbackPath + "?" + url.Values{"state": {location.Query().Get("state")}, "code": {"x"}}.Encode())
	if err != nil {
		t.Fatal(err)
	}
	back.Body.Close()
	if !strings.Contains(back.Header.Get("Location"), "another+browser") {
		t.Fatalf("a callback in another browser = %s", back.Header.Get("Location"))
	}
}

func TestAnAppCollectsItsGoogleSignInWithTheVerifier(t *testing.T) {
	host, _ := newIdentityHost(t)
	google := withGoogle(t, host)
	if _, err := host.st.CreateAccount(context.Background(), store.NewAccount{Login: "ivy", Password: "ivy-password-11", Email: "ivy@example.com", EmailVerified: true}); err != nil {
		t.Fatal(err)
	}
	verifier := strings.Repeat("v", 50)
	challenge := store.PKCEChallenge(verifier)
	app := host.browser(t)
	if code := app.do(http.MethodPost, "/api/v1/auth/google/exchange", map[string]string{"verifier": verifier}, nil); code != http.StatusAccepted {
		t.Fatalf("before the browser finished = %d", code)
	}
	// The system browser, which shares no cookies with the app.
	systemBrowser := host.browser(t)
	back := google.signIn(t, systemBrowser, "/api/v1/auth/google/start?app_return=agentmux&app_challenge="+challenge,
		map[string]any{"sub": "g-ivy", "email": "ivy@example.com", "email_verified": true, "hd": "example.com"})
	if back.StatusCode != http.StatusOK {
		t.Fatalf("app outcome page = %d", back.StatusCode)
	}
	if state := systemBrowser.session(); state.Authenticated {
		t.Fatal("the browser was signed in instead of the app")
	}
	if code := app.do(http.MethodPost, "/api/v1/auth/google/exchange", map[string]string{"verifier": strings.Repeat("w", 50)}, nil); code != http.StatusAccepted {
		t.Fatalf("a wrong verifier = %d", code)
	}
	app.mustOK(http.MethodPost, "/api/v1/auth/google/exchange", map[string]string{"verifier": verifier}, nil)
	if state := app.session(); state.Account == nil || state.Account.Login != "ivy" {
		t.Fatalf("app signed in as %+v", state.Account)
	}
	if code := host.browser(t).do(http.MethodPost, "/api/v1/auth/google/exchange", map[string]string{"verifier": verifier}, nil); code != http.StatusAccepted {
		t.Fatalf("a second collection = %d", code)
	}
}

func TestTheDesktopAppsGoogleSignInAlsoSignsInItsBrowser(t *testing.T) {
	host, _ := newIdentityHost(t)
	google := withGoogle(t, host)
	if _, err := host.st.CreateAccount(context.Background(), store.NewAccount{Login: "jo", Password: "jo-password-111", Email: "jo@example.com", EmailVerified: true}); err != nil {
		t.Fatal(err)
	}
	claims := map[string]any{"sub": "g-jo", "email": "jo@example.com", "email_verified": true, "hd": "example.com"}
	verifier := strings.Repeat("d", 50)
	start := "/api/v1/auth/google/start?app_return=desktop&app_challenge=" + store.PKCEChallenge(verifier)

	// The browser the desktop app opened finishes the sign-in: it is signed
	// in too and goes on to the Console, and the app still collects its own.
	systemBrowser := host.browser(t)
	back := google.signIn(t, systemBrowser, start, claims)
	if back.StatusCode != http.StatusSeeOther || back.Header.Get("Location") != "/?google=app" {
		t.Fatalf("desktop outcome = %d %s", back.StatusCode, back.Header.Get("Location"))
	}
	if state := systemBrowser.session(); state.Account == nil || state.Account.Login != "jo" {
		t.Fatalf("browser signed in as %+v", state.Account)
	}
	app := host.browser(t)
	app.mustOK(http.MethodPost, "/api/v1/auth/google/exchange", map[string]string{"verifier": verifier}, nil)
	if state := app.session(); state.Account == nil || state.Account.Login != "jo" {
		t.Fatalf("app signed in as %+v", state.Account)
	}

	// Finished in a browser that did not start it, only the app is signed
	// in, and the page links back to the app.
	verifier = strings.Repeat("e", 50)
	starter, other := host.browser(t), host.browser(t)
	request, _ := http.NewRequest(http.MethodGet, host.url+"/api/v1/auth/google/start?app_return=desktop&app_challenge="+store.PKCEChallenge(verifier), nil)
	response, err := starter.noRedirects().Do(request)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	location, _ := url.Parse(response.Header.Get("Location"))
	code := "code-" + location.Query().Get("state")
	full := map[string]any{"iss": "https://accounts.google.com", "aud": "client-1", "exp": time.Now().Add(time.Hour).Unix(), "nonce": location.Query().Get("nonce")}
	for key, value := range claims {
		full[key] = value
	}
	google.mu.Lock()
	google.claims[code] = full
	google.mu.Unlock()
	page, err := other.noRedirects().Get(host.url + googleCallbackPath + "?" + url.Values{"state": {location.Query().Get("state")}, "code": {code}}.Encode())
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(page.Body)
	page.Body.Close()
	if page.StatusCode != http.StatusOK || !strings.Contains(string(body), "agentmux://auth/google?") {
		t.Fatalf("other browser outcome = %d %s", page.StatusCode, body)
	}
	if state := other.session(); state.Authenticated {
		t.Fatal("a browser that did not start the sign-in was signed in")
	}
	host.browser(t).mustOK(http.MethodPost, "/api/v1/auth/google/exchange", map[string]string{"verifier": verifier}, nil)
}

func TestGoogleIDTokenChecks(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	token := func(claims map[string]any) string {
		payload, _ := json.Marshal(claims)
		return "h." + base64.RawURLEncoding.EncodeToString(payload) + ".s"
	}
	good := map[string]any{"iss": "https://accounts.google.com", "aud": "client-1", "exp": now.Unix() + 60, "nonce": "n1", "sub": "123", "email": "A@Gmail.com", "email_verified": "true"}
	identity, err := checkGoogleIDToken(token(good), "client-1", "n1", now)
	if err != nil || identity.Subject != "123" || identity.Email != "a@gmail.com" || !identity.EmailVerified {
		t.Fatalf("good = %+v %v", identity, err)
	}
	for name, change := range map[string]map[string]any{
		"issuer":   {"iss": "https://evil.example"},
		"audience": {"aud": []string{"other"}},
		"expired":  {"exp": now.Unix() - 3600},
		"nonce":    {"nonce": "n2"},
		"subject":  {"sub": ""},
	} {
		claims := map[string]any{}
		for key, value := range good {
			claims[key] = value
		}
		for key, value := range change {
			claims[key] = value
		}
		if _, err := checkGoogleIDToken(token(claims), "client-1", "n1", now); err == nil {
			t.Fatalf("%s accepted", name)
		}
	}
}

func TestGoogleTokenExchangeDoesNotReplayCredentialsAfterRedirect(t *testing.T) {
	host, _ := newIdentityHost(t)
	withGoogle(t, host)
	var redirected atomic.Bool
	otherOrigin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		redirected.Store(true)
		w.WriteHeader(http.StatusBadRequest)
	}))
	defer otherOrigin.Close()
	tokenOrigin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, otherOrigin.URL, http.StatusTemporaryRedirect)
	}))
	defer tokenOrigin.Close()
	host.srv.googleEndpoints.token = tokenOrigin.URL
	_, err := host.srv.exchangeGoogleCode(t.Context(), "test-code", googleFlow{Verifier: "test-verifier"})
	if err == nil || !strings.Contains(err.Error(), "307") || redirected.Load() {
		t.Fatalf("redirected = %v; exchange error = %v", redirected.Load(), err)
	}
}
