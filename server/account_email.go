package server

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/wangning19940904/AgentMux/core"
	"github.com/wangning19940904/AgentMux/mailer"
	"github.com/wangning19940904/AgentMux/store"
)

// Email on accounts: an address to sign in with and to receive a password
// reset link at, proved by a link before AgentMux trusts it.
//
//	POST /api/v1/auth/password/forgot — send a reset link to an account's verified address (open, rate-limited)
//	POST /api/v1/auth/password/reset  — set a new password with a reset link's token (open, rate-limited)
//	POST /api/v1/auth/email/verify    — confirm an address with its link's token (open)
//	POST /api/v1/auth/email           — set one's own address and send it a check (signed-in account)
//	POST /api/v1/auth/email/resend    — send the check again (signed-in account)
//
// Links and their emails are made at the account authority (the primary hub),
// so a token's plaintext only ever exists in the email.

const (
	resetTokenTTL  = time.Hour
	verifyTokenTTL = 3 * 24 * time.Hour
)

// Account operations for email (account_authority.go runs them).
const (
	accountOpForgotPassword   = "forgot-password"
	accountOpResetWithToken   = "reset-with-token"
	accountOpVerifyEmail      = "verify-email"
	accountOpSetEmail         = "set-email"
	accountOpSendVerification = "send-verification"
	// accountOpSignupCode mails a code to an address someone is signing up
	// with; registration then needs it.
	accountOpSignupCode = "signup-code"
)

const signupCodeTTL = 15 * time.Minute

// accountCodeMailUnavailable: this AgentMux cannot send email.
const accountCodeMailUnavailable = "mail_unavailable"

func (s *Server) registerAccountEmailRoutes() {
	s.mux.HandleFunc("POST /api/v1/auth/password/forgot", s.handleForgotPassword)
	s.mux.HandleFunc("POST /api/v1/auth/password/reset", s.handlePasswordResetWithToken)
	s.mux.HandleFunc("POST /api/v1/auth/email/verify", s.handleVerifyEmail)
	s.mux.HandleFunc("POST /api/v1/auth/email", s.handleOwnEmail)
	s.mux.HandleFunc("POST /api/v1/auth/email/resend", s.handleResendVerification)
	s.mux.HandleFunc("GET /api/v1/auth/account", s.handleOwnAccount)
	s.mux.HandleFunc("POST /api/v1/auth/register/code", s.handleSignupCode)
}

// signupCodeFailure tells a wrong code, which may be tried again, from one
// that is spent, expired or was never sent.
func signupCodeFailure(err error) error {
	switch {
	case errors.Is(err, store.ErrSignupCodeWrong):
		return accountFailure(http.StatusBadRequest, "code_wrong", err.Error())
	case errors.Is(err, store.ErrTokenInvalid):
		return accountFailure(http.StatusGone, "code_invalid", "this code has expired or was used up; ask for a new one")
	}
	return err
}

// newSignupCode is six random digits.
func newSignupCode() (string, error) {
	n, err := rand.Int(rand.Reader, big.NewInt(1_000_000))
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%06d", n.Int64()), nil
}

// handleSignupCode mails a sign-up code to an address. Every request counts
// against the caller's address and the address asked about.
func (s *Server) handleSignupCode(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !consoleOriginRequest(r) {
		writeErr(w, http.StatusForbidden, "sign up from the AgentMux Console")
		return
	}
	s.serveSignupCode(w, r, s.runAccountOp)
}

func (s *Server) serveSignupCode(w http.ResponseWriter, r *http.Request, run func(context.Context, accountOp) (accountOpResult, error)) {
	var req struct {
		Email string `json:"email"`
	}
	if !decodeJSONInto(w, r, &req) {
		return
	}
	email, addr := core.NormalizeEmail(req.Email), clientAddr(r)
	if err := core.ValidateEmail(email); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if s.limitedAuthRequest(w, "code:"+email, addr) {
		return
	}
	s.signIns.failure("code:"+email, addr)
	if _, err := run(r.Context(), accountOp{Op: accountOpSignupCode, Email: &email}); err != nil {
		writeAccountOpError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "expires_in_minutes": int(signupCodeTTL / time.Minute)})
}

// handleOwnAccount returns the signed-in person's account as its settings
// show it: address, whether it is confirmed, the Google link, whether it has
// a password, and how they can sign in here.
func (s *Server) handleOwnAccount(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	principal := requestPrincipal(r)
	if principal.Account == nil || s.st == nil {
		writeErr(w, http.StatusNotFound, "no account is signed in")
		return
	}
	account, err := s.st.GetAccount(r.Context(), principal.Account.ID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if account == nil {
		writeErr(w, http.StatusNotFound, "no account is signed in")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"account": account, "google_start_url": s.googleStartURL(), "mail_enabled": s.mailEnabled(),
	})
}

// mailEnabled reports whether this AgentMux can send email.
func (s *Server) mailEnabled() bool { return s.mailSender() != nil }

// sendAccountMail sends one message, logging rather than returning a failure
// where the caller must not tell whether an address exists.
func (s *Server) sendAccountMail(ctx context.Context, message mailer.Message) error {
	sender := s.mailSender()
	if sender == nil {
		return mailer.ErrNotConfigured
	}
	err := sender.Send(ctx, message)
	if err != nil && s.log != nil {
		s.log.Warn("account email not sent", "to", message.To, "subject", message.Subject, "err", err)
	}
	return err
}

// accountLink is a Console address carrying a token in its query, where the
// Console's sign-in screen picks it up.
func (s *Server) accountLink(param, token string) string {
	base := strings.TrimRight(s.consoleURL(), "/")
	return base + "/?" + url.Values{param: {token}}.Encode()
}

// sendResetLink makes a reset link for an account's verified address and
// mails it. Accounts without one get nothing.
func (s *Server) sendResetLink(ctx context.Context, account *core.Account) {
	if account == nil || !account.Active() || account.Email == "" || !account.EmailVerified {
		return
	}
	token, err := s.st.CreateAccountToken(ctx, account.ID, store.AccountTokenReset, account.Email, "", resetTokenTTL)
	if err != nil {
		if s.log != nil {
			s.log.Warn("reset link not made", "login", account.Login, "err", err)
		}
		return
	}
	_ = s.sendAccountMail(ctx, mailer.Message{
		To:      account.Email,
		Subject: "Reset your AgentMux password",
		Text: fmt.Sprintf("Someone asked to reset the password of the AgentMux account %q.\n\n"+
			"To choose a new password, open this link within an hour:\n%s\n\n"+
			"If it was not you, ignore this email: your password stays as it is.\n",
			account.Login, s.accountLink("reset_token", token)),
	})
}

// sendVerification makes a check for an account's current address and mails
// it.
func (s *Server) sendVerification(ctx context.Context, account *core.Account) error {
	if account == nil || account.Email == "" {
		return accountFailure(http.StatusBadRequest, "", "this account has no email address")
	}
	if !s.mailEnabled() {
		return accountFailure(http.StatusServiceUnavailable, accountCodeMailUnavailable, "this AgentMux cannot send email; ask its administrator")
	}
	token, err := s.st.CreateAccountToken(ctx, account.ID, store.AccountTokenVerifyEmail, account.Email, "", verifyTokenTTL)
	if err != nil {
		return err
	}
	return s.sendAccountMail(ctx, mailer.Message{
		To:      account.Email,
		Subject: "Confirm your email address for AgentMux",
		Text: fmt.Sprintf("Confirm that %s belongs to the AgentMux account %q by opening this link:\n%s\n\n"+
			"Once it is confirmed, password reset links go to this address.\n"+
			"If you did not ask for this, ignore this email.\n",
			account.Email, account.Login, s.accountLink("verify_token", token)),
	})
}

// applyAccountEmailOp performs the email operations at the authority.
func (s *Server) applyAccountEmailOp(ctx context.Context, op accountOp) (accountOpResult, error) {
	st := s.st
	switch op.Op {
	case accountOpForgotPassword:
		if !s.mailEnabled() {
			return accountOpResult{}, accountFailure(http.StatusServiceUnavailable, accountCodeMailUnavailable,
				"this AgentMux cannot send email; ask its administrator to reset your password")
		}
		var account *core.Account
		var err error
		if email := derefString(op.Email); core.LooksLikeEmail(email) {
			account, err = st.GetAccountByEmail(ctx, email)
		} else {
			account, err = st.GetAccountByLogin(ctx, op.Login)
		}
		if err != nil {
			return accountOpResult{}, err
		}
		// The answer is the same whether or not the account exists; the
		// mail goes out in the background so its timing tells nothing.
		go s.sendResetLink(context.WithoutCancel(ctx), account)
		return accountOpResult{}, nil

	case accountOpResetWithToken:
		if err := core.ValidatePassword(op.Password); err != nil {
			return accountOpResult{}, accountFailure(http.StatusBadRequest, "", err.Error())
		}
		token, err := st.UseAccountToken(ctx, op.Token, store.AccountTokenReset)
		if err != nil {
			return accountOpResult{}, tokenFailure(err)
		}
		account, err := st.GetAccount(ctx, token.AccountID)
		if err != nil {
			return accountOpResult{}, err
		}
		if !account.Active() {
			return accountOpResult{}, accountFailure(http.StatusForbidden, "", "this account cannot sign in; ask an administrator")
		}
		// Every session ends: whoever knew the old password is out.
		if err := st.SetAccountPassword(ctx, account.ID, op.Password, ""); err != nil {
			return accountOpResult{}, err
		}
		// Reading the link proved the address.
		if err := st.MarkAccountEmailVerified(ctx, account.ID, token.Email); err != nil {
			return accountOpResult{}, err
		}
		result := accountOpResult{Account: account}
		if op.StartSession {
			op.Method = core.SignInMethodResetLink
			if result.Token, err = s.newAccountSession(ctx, account, op); err != nil {
				return accountOpResult{}, err
			}
		}
		return result, nil

	case accountOpVerifyEmail:
		token, err := st.UseAccountToken(ctx, op.Token, store.AccountTokenVerifyEmail)
		if err != nil {
			return accountOpResult{}, tokenFailure(err)
		}
		if err := st.MarkAccountEmailVerified(ctx, token.AccountID, token.Email); err != nil {
			return accountOpResult{}, err
		}
		account, err := st.GetAccount(ctx, token.AccountID)
		if err != nil {
			return accountOpResult{}, err
		}
		if account == nil || account.Email != core.NormalizeEmail(token.Email) {
			return accountOpResult{}, accountFailure(http.StatusConflict, "", "this account's address changed since the link was sent")
		}
		return accountOpResult{Account: account}, nil

	case accountOpSetEmail:
		account, err := st.SetAccountEmail(ctx, strings.TrimSpace(op.AccountID), derefString(op.Email), false)
		if err != nil {
			return accountOpResult{}, err
		}
		if account.Email != "" && s.mailEnabled() {
			if err := s.sendVerification(ctx, account); err != nil {
				return accountOpResult{Account: account}, err
			}
		}
		return accountOpResult{Account: account}, nil

	case accountOpSignupCode:
		if !s.mailEnabled() {
			return accountOpResult{}, accountFailure(http.StatusServiceUnavailable, accountCodeMailUnavailable, "this AgentMux cannot send email")
		}
		email := core.NormalizeEmail(derefString(op.Email))
		if err := core.ValidateEmail(email); err != nil {
			return accountOpResult{}, accountFailure(http.StatusBadRequest, "", err.Error())
		}
		count, err := st.CountAccounts(ctx)
		if err != nil {
			return accountOpResult{}, err
		}
		if count == 0 {
			return accountOpResult{}, accountFailure(http.StatusConflict, accountCodeSetupRequired,
				"this AgentMux has no administrator yet; whoever runs it creates the first account")
		}
		if existing, err := st.GetAccountByEmail(ctx, email); err != nil {
			return accountOpResult{}, err
		} else if existing != nil {
			return accountOpResult{}, accountStoreError(store.ErrEmailTaken)
		}
		code, err := newSignupCode()
		if err != nil {
			return accountOpResult{}, err
		}
		if err := st.CreateSignupCode(ctx, email, code, signupCodeTTL); err != nil {
			return accountOpResult{}, err
		}
		if err := s.sendAccountMail(ctx, mailer.Message{
			To:      email,
			Subject: code + " is your AgentMux verification code",
			Text: fmt.Sprintf("Your AgentMux verification code is:\n\n    %s\n\n"+
				"Enter it where you are signing up. It expires in %d minutes.\n"+
				"If you did not ask for it, ignore this email.\n", code, int(signupCodeTTL/time.Minute)),
		}); err != nil {
			return accountOpResult{}, accountFailure(http.StatusBadGateway, accountCodeMailUnavailable, "the code could not be sent; try again in a minute")
		}
		return accountOpResult{}, nil

	case accountOpSendVerification:
		account, err := st.GetAccount(ctx, strings.TrimSpace(op.AccountID))
		if err != nil {
			return accountOpResult{}, err
		}
		if account == nil {
			return accountOpResult{}, accountFailure(http.StatusNotFound, "", "account not found")
		}
		if account.EmailVerified {
			return accountOpResult{Account: account}, nil
		}
		if err := s.sendVerification(ctx, account); err != nil {
			return accountOpResult{}, err
		}
		return accountOpResult{Account: account}, nil
	}
	return accountOpResult{}, accountFailure(http.StatusBadRequest, "", "unknown account operation "+op.Op)
}

func tokenFailure(err error) error {
	if errors.Is(err, store.ErrTokenInvalid) {
		return accountFailure(http.StatusGone, "token_invalid", err.Error())
	}
	return err
}

// handleForgotPassword sends a reset link. It answers the same whether or
// not the address or login has an account, and every request counts against
// the caller's address and the name asked about.
func (s *Server) handleForgotPassword(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !consoleOriginRequest(r) {
		writeErr(w, http.StatusForbidden, "ask from the AgentMux Console")
		return
	}
	var req struct {
		Login string `json:"login"`
	}
	if !decodeJSONInto(w, r, &req) {
		return
	}
	identifier, addr := strings.TrimSpace(req.Login), clientAddr(r)
	op := accountOp{Op: accountOpForgotPassword}
	key := ""
	if core.LooksLikeEmail(identifier) {
		email := core.NormalizeEmail(identifier)
		op.Email, key = &email, email
	} else {
		op.Login = core.NormalizeLogin(identifier)
		key = op.Login
	}
	if key == "" {
		writeErr(w, http.StatusBadRequest, "enter your email address or login name")
		return
	}
	if s.limitedAuthRequest(w, "forgot:"+key, addr) {
		return
	}
	s.signIns.failure("forgot:"+key, addr)
	if _, err := s.runAccountOp(r.Context(), op); err != nil {
		writeAccountOpError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"message": "If an account with a confirmed email address matches, a reset link is on its way. It works for an hour.",
	})
}

// handlePasswordResetWithToken sets a new password with a reset link's
// token and signs the browser in.
func (s *Server) handlePasswordResetWithToken(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !consoleOriginRequest(r) {
		writeErr(w, http.StatusForbidden, "reset from the AgentMux Console")
		return
	}
	var req struct {
		Token    string `json:"token"`
		Password string `json:"password"`
		// SignIn is false for an app that only wants the password set.
		SignIn *bool `json:"sign_in"`
	}
	if !decodeJSONInto(w, r, &req) {
		return
	}
	addr := clientAddr(r)
	if s.limitedAuthRequest(w, "reset-token", addr) {
		return
	}
	if err := core.ValidatePassword(req.Password); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	signIn := req.SignIn == nil || *req.SignIn
	result, err := s.runAccountOp(r.Context(), accountOp{
		Op: accountOpResetWithToken, Token: req.Token, Password: req.Password,
		StartSession: signIn, UserAgent: r.UserAgent(), RemoteAddr: addr,
	})
	if err != nil {
		var opErr *accountOpError
		if errors.As(err, &opErr) && opErr.Code == "token_invalid" {
			s.signIns.failure("reset-token", addr)
		}
		writeAccountOpError(w, err)
		return
	}
	if s.log != nil {
		s.log.Info("password reset by email link", "login", result.Account.Login, "addr", addr)
	}
	if result.Token != "" {
		s.endBrowserSession(r)
		s.setAccountCookie(w, r, result.Account, result.Token)
	}
	writeJSON(w, http.StatusOK, map[string]any{"account": result.Account.Identity(), "signed_in": result.Token != ""})
}

func (s *Server) handleVerifyEmail(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !consoleOriginRequest(r) {
		writeErr(w, http.StatusForbidden, "confirm from the AgentMux Console")
		return
	}
	var req struct {
		Token string `json:"token"`
	}
	if !decodeJSONInto(w, r, &req) {
		return
	}
	addr := clientAddr(r)
	if s.limitedAuthRequest(w, "verify-token", addr) {
		return
	}
	result, err := s.runAccountOp(r.Context(), accountOp{Op: accountOpVerifyEmail, Token: req.Token})
	if err != nil {
		var opErr *accountOpError
		if errors.As(err, &opErr) && opErr.Code == "token_invalid" {
			s.signIns.failure("verify-token", addr)
		}
		writeAccountOpError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"email": result.Account.Email, "email_verified": true})
}

// handleOwnEmail sets the signed-in person's address, unconfirmed, and mails
// it a check. An empty address removes it.
func (s *Server) handleOwnEmail(w http.ResponseWriter, r *http.Request) {
	principal := requestPrincipal(r)
	if principal.Account == nil || s.st == nil {
		writeErr(w, http.StatusForbidden, "sign in to change your email address")
		return
	}
	var req struct {
		Email string `json:"email"`
	}
	if !decodeJSONInto(w, r, &req) {
		return
	}
	email := core.NormalizeEmail(req.Email)
	if email != "" {
		if err := core.ValidateEmail(email); err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	result, err := s.runAccountOp(r.Context(), accountOp{Op: accountOpSetEmail, AccountID: principal.Account.ID, Email: &email})
	if err != nil {
		writeAccountOpError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"account": result.Account, "verification_sent": email != "" && s.mailEnabled()})
}

func (s *Server) handleResendVerification(w http.ResponseWriter, r *http.Request) {
	principal := requestPrincipal(r)
	if principal.Account == nil || s.st == nil {
		writeErr(w, http.StatusForbidden, "sign in first")
		return
	}
	addr := clientAddr(r)
	if s.limitedAuthRequest(w, "resend:"+principal.Account.ID, addr) {
		return
	}
	s.signIns.failure("resend:"+principal.Account.ID, addr)
	result, err := s.runAccountOp(r.Context(), accountOp{Op: accountOpSendVerification, AccountID: principal.Account.ID})
	if err != nil {
		writeAccountOpError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"account": result.Account})
}
