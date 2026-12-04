package server

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/wangning19940904/AgentMux/core"
	"github.com/wangning19940904/AgentMux/store"
)

// Sign in with Google (OpenID Connect, authorization code flow with PKCE).
//
//	GET  /api/v1/auth/google/start     — go to Google (open); ?mode=link links Google to the signed-in account;
//	                                     ?app_challenge=<S256> hands the result to an app instead of this browser
//	GET  /api/v1/auth/google/callback  — where Google sends the person back (open; bound to the browser by a cookie)
//	POST /api/v1/auth/google/exchange  — an app collects its sign-in with the verifier (open, rate-limited)
//	POST /api/v1/auth/google/unlink    — stop Google signing in to the signed-in account
//
// A Google account signs in to the account it is linked to. The first time,
// it links to the account whose confirmed address is Google's verified
// address; with none, it registers a new account, which waits for an
// administrator's approval like any registration. Only verified addresses
// Google hosts count as proof of email ownership.
//
// The ID token comes straight from Google's token endpoint over TLS, in
// exchange for the code and this server's client secret, so its signature
// need not be checked (OpenID Connect Core §3.1.3.7); its issuer, audience,
// expiry and nonce are.
//
// Apps (desktop, iOS, Android) open start in a browser with the S256
// challenge of a verifier they keep. The callback leaves a handoff for that
// challenge instead of a cookie, and the app collects the session with the
// verifier. Nobody who sees the browser's address can collect it.

const (
	googleAuthorizeURL = "https://accounts.google.com/o/oauth2/v2/auth"
	googleTokenURL     = "https://oauth2.googleapis.com/token"
	googleCallbackPath = "/api/v1/auth/google/callback"
	googleStateCookie  = "agentmux_google_state"
	googleFlowTTL      = 10 * time.Minute
	handoffTTL         = 5 * time.Minute
	maxGoogleFlows     = 1000
)

// Account operations for Google (account_authority.go runs them).
const (
	accountOpGoogle          = "google"
	accountOpHandoffExchange = "handoff-exchange"
	accountOpGoogleUnlink    = "google-unlink"
	accountOpAuthConfig      = "auth-config"
)

// Outcomes of a Google sign-in, in accountOpResult.State.
const (
	googleSignedIn = "signed-in"
	googlePending  = "pending"
	googleLinked   = "linked"
	googleHandoff  = "handoff"
)

// Where an app's Google sign-in returns once the browser part is done
// (app_return on start). A phone app is opened by its agentmux:// link. The
// desktop app is on the same computer as the browser: that browser is signed
// in too and goes on to the Console, which offers to switch back to the app.
const (
	appReturnPhone   = "agentmux"
	appReturnDesktop = "desktop"
)

// accountCodeHandoffPending: the app's browser sign-in has not finished.
const accountCodeHandoffPending = "handoff_pending"

// googleIdentity is what the authority needs of a verified ID token.
type googleIdentity struct {
	Subject       string `json:"subject"`
	Email         string `json:"email"`
	EmailVerified bool   `json:"email_verified"`
	Name          string `json:"name,omitempty"`
}

// googleFlow is one sign-in on its way through Google, kept until the
// callback.
type googleFlow struct {
	Nonce         string
	Verifier      string
	LinkAccountID string
	AppChallenge  string
	AppReturn     string
	Created       time.Time
}

type googleFlows struct {
	mu    sync.Mutex
	flows map[string]googleFlow
}

func (f *googleFlows) put(state string, flow googleFlow) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.flows == nil {
		f.flows = map[string]googleFlow{}
	}
	now := time.Now()
	for key, old := range f.flows {
		if now.Sub(old.Created) > googleFlowTTL {
			delete(f.flows, key)
		}
	}
	if len(f.flows) >= maxGoogleFlows {
		for key := range f.flows {
			delete(f.flows, key)
			break
		}
	}
	f.flows[state] = flow
}

func (f *googleFlows) take(state string) (googleFlow, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	flow, ok := f.flows[state]
	delete(f.flows, state)
	if !ok || time.Since(flow.Created) > googleFlowTTL {
		return googleFlow{}, false
	}
	return flow, true
}

func (s *Server) registerGoogleRoutes() {
	s.mux.HandleFunc("GET /api/v1/auth/google/start", s.handleGoogleStart)
	s.mux.HandleFunc("GET "+googleCallbackPath, s.handleGoogleCallback)
	s.mux.HandleFunc("POST /api/v1/auth/google/exchange", s.handleGoogleExchange)
	s.mux.HandleFunc("POST /api/v1/auth/google/unlink", s.handleGoogleUnlink)
}

// googleEnabled reports whether this server offers Google sign-in: a client
// is configured and the Console has an address Google can send people back
// to.
func (s *Server) googleEnabled() bool {
	return s.cfg != nil && s.cfg.Auth.Google.Enabled() && strings.TrimSpace(s.cfg.Server.ConsoleURL) != ""
}

// googleStartURL is where an app sends a browser to sign in with Google here.
func (s *Server) googleStartURL() string {
	if !s.googleEnabled() {
		return ""
	}
	return strings.TrimRight(s.cfg.Server.ConsoleURL, "/") + "/api/v1/auth/google/start"
}

func (s *Server) googleRedirectURI() string {
	return strings.TrimRight(s.cfg.Server.ConsoleURL, "/") + googleCallbackPath
}

func googleRandom(bytes int) string {
	raw := make([]byte, bytes)
	if _, err := rand.Read(raw); err != nil {
		panic(err)
	}
	return base64.RawURLEncoding.EncodeToString(raw)
}

func (s *Server) handleGoogleStart(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !s.googleEnabled() || s.st == nil {
		writeErr(w, http.StatusNotFound, "Google sign-in is not set up on this AgentMux")
		return
	}
	query := r.URL.Query()
	flow := googleFlow{Nonce: googleRandom(24), Verifier: googleRandom(48), Created: time.Now()}
	if query.Get("mode") == "link" {
		principal, _ := s.callerPrincipal(r)
		if principal == nil || principal.Account == nil {
			writeErr(w, http.StatusForbidden, "sign in first to link a Google account")
			return
		}
		flow.LinkAccountID = principal.Account.ID
	}
	if challenge := strings.TrimSpace(query.Get("app_challenge")); challenge != "" {
		if len(challenge) != 43 {
			writeErr(w, http.StatusBadRequest, "app_challenge must be the S256 challenge of a verifier")
			return
		}
		flow.AppChallenge = challenge
		switch query.Get("app_return") {
		case appReturnPhone:
			flow.AppReturn = appReturnPhone
		case appReturnDesktop:
			flow.AppReturn = appReturnDesktop
		}
	}
	state := googleRandom(24)
	s.googleFlows.put(state, flow)
	http.SetCookie(w, &http.Cookie{
		Name: googleStateCookie, Value: state, Path: googleCallbackPath, MaxAge: int(googleFlowTTL / time.Second),
		HttpOnly: true, SameSite: http.SameSiteLaxMode, Secure: s.consoleIsHTTPS(),
	})
	params := url.Values{
		"client_id":             {s.cfg.Auth.Google.ClientID},
		"redirect_uri":          {s.googleRedirectURI()},
		"response_type":         {"code"},
		"scope":                 {"openid email profile"},
		"state":                 {state},
		"nonce":                 {flow.Nonce},
		"code_challenge":        {store.PKCEChallenge(flow.Verifier)},
		"code_challenge_method": {"S256"},
		"prompt":                {"select_account"},
	}
	http.Redirect(w, r, s.googleAuthorizeEndpoint()+"?"+params.Encode(), http.StatusFound)
}

func (s *Server) consoleIsHTTPS() bool {
	return s.cfg != nil && strings.HasPrefix(strings.ToLower(s.cfg.Server.ConsoleURL), "https://")
}

func (s *Server) googleAuthorizeEndpoint() string {
	if s.googleEndpoints.authorize != "" {
		return s.googleEndpoints.authorize
	}
	return googleAuthorizeURL
}

func (s *Server) googleTokenEndpoint() string {
	if s.googleEndpoints.token != "" {
		return s.googleEndpoints.token
	}
	return googleTokenURL
}

// googleEndpoints lets tests stand in for Google.
type googleEndpointsConfig struct {
	authorize string
	token     string
	client    *http.Client
}

// Token exchanges must not follow redirects: a 307/308 can replay the client
// secret and authorization code to a different endpoint.
var googleTokenClient = &http.Client{
	Timeout:       20 * time.Second,
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

func (s *Server) handleGoogleCallback(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	query := r.URL.Query()
	state := query.Get("state")
	cookie, err := r.Cookie(googleStateCookie)
	http.SetCookie(w, &http.Cookie{Name: googleStateCookie, Value: "", Path: googleCallbackPath, MaxAge: -1, HttpOnly: true, SameSite: http.SameSiteLaxMode, Secure: s.consoleIsHTTPS()})
	if !s.googleEnabled() || s.st == nil {
		writeErr(w, http.StatusNotFound, "Google sign-in is not set up on this AgentMux")
		return
	}
	flow, ok := s.googleFlows.take(state)
	if !ok || state == "" {
		s.googleOutcome(w, r, googleFlow{}, "", "This sign-in has expired. Start again.")
		return
	}
	// The browser that started the sign-in must be the one finishing it, or
	// someone could send a victim their own half-finished sign-in. An app's
	// flow is bound by its verifier instead: the app's browser may not
	// share cookies with the one it opened.
	sameBrowser := err == nil && cookie.Value == state
	if flow.AppChallenge == "" && !sameBrowser {
		s.googleOutcome(w, r, flow, "", "This sign-in was started in another browser. Start again here.")
		return
	}
	if problem := query.Get("error"); problem != "" {
		message := "Google sign-in was cancelled."
		if problem != "access_denied" {
			message = "Google refused the sign-in: " + problem
		}
		s.googleOutcome(w, r, flow, "", message)
		return
	}
	identity, err := s.exchangeGoogleCode(r.Context(), query.Get("code"), flow)
	if err != nil {
		if s.log != nil {
			s.log.Warn("Google sign-in failed", "err", err)
		}
		s.googleOutcome(w, r, flow, "", "Google sign-in failed: "+err.Error())
		return
	}
	result, err := s.runAccountOp(r.Context(), accountOp{
		Op: accountOpGoogle, Google: identity, LinkAccountID: flow.LinkAccountID, AppChallenge: flow.AppChallenge,
		StartSession: flow.AppChallenge == "" || (flow.AppReturn == appReturnDesktop && sameBrowser),
		UserAgent:    r.UserAgent(), RemoteAddr: clientAddr(r),
	})
	if err != nil {
		var opErr *accountOpError
		message := err.Error()
		if errors.As(accountStoreError(err), &opErr) {
			message = opErr.Message
		}
		s.googleOutcome(w, r, flow, "", message)
		return
	}
	if result.Token != "" {
		s.endBrowserSession(r)
		s.setAccountCookie(w, r, result.Account, result.Token)
	}
	if s.log != nil && result.Account != nil {
		s.log.Info("Google sign-in", "login", result.Account.Login, "outcome", result.State, "addr", clientAddr(r))
	}
	if flow.AppReturn == appReturnDesktop && result.State == googleHandoff && result.Token != "" {
		// The desktop app collects its own session with the verifier; this
		// browser, which started the sign-in, is signed in as well and opens
		// the Console, which offers to switch back to the app.
		http.Redirect(w, r, "/?google=app", http.StatusSeeOther)
		return
	}
	s.googleOutcome(w, r, flow, result.State, "")
}

// googleOutcome ends the browser's part: back to the Console for a sign-in
// made here, or a page that sends the person back to their app.
func (s *Server) googleOutcome(w http.ResponseWriter, r *http.Request, flow googleFlow, state, problem string) {
	if flow.AppChallenge == "" {
		values := url.Values{}
		switch {
		case problem != "":
			values.Set("google_error", problem)
		case state == googlePending:
			values.Set("google", "pending")
		case state == googleLinked:
			values.Set("google", "linked")
		}
		target := "/"
		if len(values) > 0 {
			target += "?" + values.Encode()
		}
		http.Redirect(w, r, target, http.StatusSeeOther)
		return
	}
	status := "ok"
	if problem != "" {
		status = "error"
	} else if state == googlePending {
		status = "pending"
	}
	page := googleOutcomeCopy(status, problem, outcomeLanguage(r))
	appURL := ""
	if flow.AppReturn == appReturnPhone || flow.AppReturn == appReturnDesktop {
		appURL = "agentmux://auth/google?" + url.Values{"status": {status}, "message": {page.Message}}.Encode()
	}
	page.AppURL = template.URL(appURL)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; img-src data:")
	_ = googleOutcomePage.Execute(w, page)
}

// exchangeGoogleCode trades the code for tokens and checks the ID token.
func (s *Server) exchangeGoogleCode(ctx context.Context, code string, flow googleFlow) (*googleIdentity, error) {
	if strings.TrimSpace(code) == "" {
		return nil, errors.New("Google sent no code")
	}
	form := url.Values{
		"code":          {code},
		"client_id":     {s.cfg.Auth.Google.ClientID},
		"client_secret": {s.cfg.Auth.Google.ClientSecret},
		"redirect_uri":  {s.googleRedirectURI()},
		"grant_type":    {"authorization_code"},
		"code_verifier": {flow.Verifier},
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, s.googleTokenEndpoint(), strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	client := s.googleEndpoints.client
	if client == nil {
		client = googleTokenClient
	}
	response, err := client.Do(request)
	if err != nil {
		return nil, fmt.Errorf("could not reach Google: %w", err)
	}
	defer response.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	var tokens struct {
		IDToken string `json:"id_token"`
		Error   string `json:"error"`
		Detail  string `json:"error_description"`
	}
	_ = json.Unmarshal(raw, &tokens)
	if response.StatusCode != http.StatusOK || tokens.IDToken == "" {
		return nil, fmt.Errorf("Google answered %d %s %s", response.StatusCode, tokens.Error, tokens.Detail)
	}
	return checkGoogleIDToken(tokens.IDToken, s.cfg.Auth.Google.ClientID, flow.Nonce, time.Now())
}

// checkGoogleIDToken reads an ID token that came straight from Google's token
// endpoint and checks what OpenID Connect requires besides the signature.
func checkGoogleIDToken(token, clientID, nonce string, now time.Time) (*googleIdentity, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return nil, errors.New("the ID token is malformed")
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil, errors.New("the ID token is malformed")
	}
	var claims struct {
		Issuer        string          `json:"iss"`
		Audience      json.RawMessage `json:"aud"`
		Expires       int64           `json:"exp"`
		Nonce         string          `json:"nonce"`
		Subject       string          `json:"sub"`
		Email         string          `json:"email"`
		EmailVerified any             `json:"email_verified"`
		HostedDomain  string          `json:"hd"`
		Name          string          `json:"name"`
	}
	if err := json.Unmarshal(payload, &claims); err != nil {
		return nil, errors.New("the ID token is malformed")
	}
	if claims.Issuer != "https://accounts.google.com" && claims.Issuer != "accounts.google.com" {
		return nil, errors.New("the ID token is not from Google")
	}
	var audiences []string
	if err := json.Unmarshal(claims.Audience, &audiences); err != nil {
		var single string
		if json.Unmarshal(claims.Audience, &single) != nil {
			return nil, errors.New("the ID token has no audience")
		}
		audiences = []string{single}
	}
	found := false
	for _, audience := range audiences {
		found = found || audience == clientID
	}
	if !found {
		return nil, errors.New("the ID token is for another application")
	}
	if now.Unix() > claims.Expires+60 {
		return nil, errors.New("the ID token has expired")
	}
	if claims.Nonce != nonce || nonce == "" {
		return nil, errors.New("the ID token does not belong to this sign-in")
	}
	if strings.TrimSpace(claims.Subject) == "" {
		return nil, errors.New("the ID token names no account")
	}
	verified := false
	switch value := claims.EmailVerified.(type) {
	case bool:
		verified = value
	case string:
		verified = value == "true"
	}
	email := core.NormalizeEmail(claims.Email)
	// A non-hosted Google account may still have email_verified from an old
	// ownership check. Use AgentMux's email code, not that claim, in this case.
	verified = verified && (strings.HasSuffix(email, "@gmail.com") || strings.TrimSpace(claims.HostedDomain) != "")
	return &googleIdentity{Subject: claims.Subject, Email: email, EmailVerified: verified, Name: strings.TrimSpace(claims.Name)}, nil
}

// applyGoogleOp performs a Google sign-in at the authority.
func (s *Server) applyGoogleOp(ctx context.Context, op accountOp) (accountOpResult, error) {
	st := s.st
	switch op.Op {
	case accountOpGoogle:
		identity := op.Google
		if identity == nil || identity.Subject == "" {
			return accountOpResult{}, accountFailure(http.StatusBadRequest, "", "no Google account")
		}
		op.Method = core.SignInMethodGoogle
		if op.LinkAccountID != "" {
			if err := st.LinkAccountGoogle(ctx, op.LinkAccountID, identity.Subject); err != nil {
				return accountOpResult{}, accountFailure(http.StatusConflict, "", err.Error())
			}
			account, err := st.GetAccount(ctx, op.LinkAccountID)
			if err != nil {
				return accountOpResult{}, err
			}
			if account != nil && account.Email == "" && identity.EmailVerified {
				if updated, err := st.SetAccountEmail(ctx, account.ID, identity.Email, true); err == nil {
					account = updated
				}
			}
			return accountOpResult{Account: account, State: googleLinked}, nil
		}
		account, err := st.GetAccountByGoogle(ctx, identity.Subject)
		if err != nil {
			return accountOpResult{}, err
		}
		if account == nil && identity.EmailVerified && identity.Email != "" {
			byEmail, err := st.GetAccountByEmail(ctx, identity.Email)
			if err != nil {
				return accountOpResult{}, err
			}
			if byEmail != nil {
				if !byEmail.EmailVerified {
					// Someone may have typed this address into an account
					// that is not theirs; linking it would hand Google's
					// owner that account, or the account's maker Google's.
					return accountOpResult{}, accountFailure(http.StatusConflict, "",
						"an account uses this address but never confirmed it: sign in with its password and link Google from your account settings")
				}
				if err := st.LinkAccountGoogle(ctx, byEmail.ID, identity.Subject); err != nil {
					return accountOpResult{}, accountFailure(http.StatusConflict, "", err.Error())
				}
				account = byEmail
			}
		}
		if account == nil {
			if !identity.EmailVerified || identity.Email == "" {
				return accountOpResult{}, accountFailure(http.StatusForbidden, "", "Google cannot vouch for this email address: register with an email code or sign in and link Google in your account settings")
			}
			count, err := st.CountAccounts(ctx)
			if err != nil {
				return accountOpResult{}, err
			}
			if count == 0 {
				return accountOpResult{}, accountFailure(http.StatusConflict, accountCodeSetupRequired,
					"this AgentMux has no administrator yet; whoever runs it creates the first account")
			}
			account, err = s.createGoogleAccount(ctx, identity)
			if err != nil {
				return accountOpResult{}, err
			}
			if s.log != nil {
				s.log.Info("account registration from Google waiting for approval", "login", account.Login)
			}
		}
		switch account.Status {
		case core.AccountStatusPending:
			if op.AppChallenge != "" {
				if err := st.CreateHandoffToken(ctx, account.ID, op.AppChallenge, handoffTTL); err != nil {
					return accountOpResult{}, err
				}
			}
			return accountOpResult{Account: account, State: googlePending}, nil
		case core.AccountStatusDisabled:
			return accountOpResult{}, accountFailure(http.StatusForbidden, "", "this account is disabled")
		}
		if op.AppChallenge != "" {
			if err := st.CreateHandoffToken(ctx, account.ID, op.AppChallenge, handoffTTL); err != nil {
				return accountOpResult{}, err
			}
			result := accountOpResult{Account: account, State: googleHandoff}
			// The desktop app's own browser may be signed in alongside it.
			if op.StartSession {
				if result.Token, err = s.newAccountSession(ctx, account, op); err != nil {
					return accountOpResult{}, err
				}
			}
			return result, nil
		}
		result := accountOpResult{Account: account, State: googleSignedIn}
		if op.StartSession {
			if result.Token, err = s.newAccountSession(ctx, account, op); err != nil {
				return accountOpResult{}, err
			}
		}
		return result, nil

	case accountOpHandoffExchange:
		token, err := st.UseHandoffToken(ctx, op.Verifier)
		if err != nil {
			if errors.Is(err, store.ErrTokenInvalid) {
				return accountOpResult{}, accountFailure(http.StatusAccepted, accountCodeHandoffPending, "the sign-in in the browser has not finished")
			}
			return accountOpResult{}, err
		}
		account, err := st.GetAccount(ctx, token.AccountID)
		if err != nil {
			return accountOpResult{}, err
		}
		switch {
		case account == nil || account.Status == core.AccountStatusDisabled:
			return accountOpResult{}, accountFailure(http.StatusForbidden, "", "this account cannot sign in")
		case account.Status == core.AccountStatusPending:
			return accountOpResult{}, accountFailure(http.StatusForbidden, accountCodePending,
				"your registration is waiting for an administrator's approval")
		}
		op.Method = core.SignInMethodGoogle
		session, err := s.newAccountSession(ctx, account, op)
		if err != nil {
			return accountOpResult{}, err
		}
		return accountOpResult{Account: account, Token: session}, nil

	case accountOpGoogleUnlink:
		account, err := st.GetAccount(ctx, op.AccountID)
		if err != nil {
			return accountOpResult{}, err
		}
		if account == nil {
			return accountOpResult{}, accountFailure(http.StatusNotFound, "", "account not found")
		}
		if !account.HasPassword {
			return accountOpResult{}, accountFailure(http.StatusConflict, "", "set a password first, or you could not sign in at all")
		}
		if err := st.UnlinkAccountGoogle(ctx, account.ID); err != nil {
			return accountOpResult{}, err
		}
		account.GoogleLinked = false
		return accountOpResult{Account: account}, nil

	case accountOpAuthConfig:
		return accountOpResult{GoogleStartURL: s.googleStartURL(), MailEnabled: s.mailEnabled()}, nil
	}
	return accountOpResult{}, accountFailure(http.StatusBadRequest, "", "unknown account operation "+op.Op)
}

// createGoogleAccount registers an account for a Google account, waiting for
// approval, with a login made from its address.
func (s *Server) createGoogleAccount(ctx context.Context, identity *googleIdentity) (*core.Account, error) {
	base := core.LoginFromEmail(identity.Email)
	login := base
	for attempt := 2; ; attempt++ {
		account, err := s.st.CreateAccount(ctx, store.NewAccount{
			Login: login, DisplayName: identity.Name, Pending: true,
			Email: identity.Email, EmailVerified: true, GoogleSubject: identity.Subject,
		})
		if !errors.Is(err, store.ErrLoginTaken) || attempt > 50 {
			return account, err
		}
		login = fmt.Sprintf("%s%d", base, attempt)
	}
}

// handleGoogleExchange lets an app collect the sign-in it started in a
// browser. 202 means the browser part has not finished; the app asks again.
func (s *Server) handleGoogleExchange(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !consoleOriginRequest(r) {
		writeErr(w, http.StatusForbidden, "sign in from an AgentMux app")
		return
	}
	var req struct {
		Verifier string `json:"verifier"`
	}
	if !decodeJSONInto(w, r, &req) {
		return
	}
	addr := clientAddr(r)
	if s.limitedAuthRequest(w, "handoff", addr) {
		return
	}
	result, err := s.runAccountOp(r.Context(), accountOp{
		Op: accountOpHandoffExchange, Verifier: req.Verifier, UserAgent: r.UserAgent(), RemoteAddr: addr,
	})
	if err != nil {
		writeAccountOpError(w, err)
		return
	}
	s.endBrowserSession(r)
	s.setAccountCookie(w, r, result.Account, result.Token)
	writeJSON(w, http.StatusOK, map[string]any{"account": result.Account.Identity()})
}

func (s *Server) handleGoogleUnlink(w http.ResponseWriter, r *http.Request) {
	principal := requestPrincipal(r)
	if principal.Account == nil || s.st == nil {
		writeErr(w, http.StatusForbidden, "sign in first")
		return
	}
	result, err := s.runAccountOp(r.Context(), accountOp{Op: accountOpGoogleUnlink, AccountID: principal.Account.ID})
	if err != nil {
		writeAccountOpError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"account": result.Account})
}
