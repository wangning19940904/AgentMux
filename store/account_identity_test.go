package store

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestAccountEmailGoogleAndTokens(t *testing.T) {
	pushStores(t, func(t *testing.T, st *Store) {
		ctx := context.Background()
		alice, err := st.CreateAccount(ctx, NewAccount{Login: "alice", Password: "alice-password-1", Email: " Alice@Example.com "})
		if err != nil {
			t.Fatal(err)
		}
		if alice.Email != "alice@example.com" || alice.EmailVerified {
			t.Fatalf("alice = %+v", alice)
		}
		if _, err := st.CreateAccount(ctx, NewAccount{Login: "alias", Password: "alias-password-1", Email: "ALICE@example.com"}); !errors.Is(err, ErrEmailTaken) {
			t.Fatalf("a second account with the address = %v", err)
		}
		if login, err := st.LoginForIdentifier(ctx, "alice@EXAMPLE.com"); err != nil || login != "alice" {
			t.Fatalf("login for address = %q %v", login, err)
		}
		if login, _ := st.LoginForIdentifier(ctx, "nobody@example.com"); login != "" {
			t.Fatalf("an unknown address resolved to %q", login)
		}

		// A newer check replaces an older one; a check is spent once.
		first, err := st.CreateAccountToken(ctx, alice.ID, AccountTokenVerifyEmail, alice.Email, "", time.Hour)
		if err != nil {
			t.Fatal(err)
		}
		second, _ := st.CreateAccountToken(ctx, alice.ID, AccountTokenVerifyEmail, alice.Email, "", time.Hour)
		if _, err := st.UseAccountToken(ctx, first, AccountTokenVerifyEmail); !errors.Is(err, ErrTokenInvalid) {
			t.Fatalf("an older check = %v", err)
		}
		if _, err := st.UseAccountToken(ctx, second, AccountTokenReset); !errors.Is(err, ErrTokenInvalid) {
			t.Fatalf("a check used as a reset = %v", err)
		}
		record, err := st.UseAccountToken(ctx, second, AccountTokenVerifyEmail)
		if err != nil || record.AccountID != alice.ID || record.Email != "alice@example.com" {
			t.Fatalf("check = %+v %v", record, err)
		}
		if _, err := st.UseAccountToken(ctx, second, AccountTokenVerifyEmail); !errors.Is(err, ErrTokenInvalid) {
			t.Fatalf("a spent check = %v", err)
		}
		if err := st.MarkAccountEmailVerified(ctx, alice.ID, record.Email); err != nil {
			t.Fatal(err)
		}
		expired, _ := st.CreateAccountToken(ctx, alice.ID, AccountTokenReset, alice.Email, "", -time.Second)
		if _, err := st.UseAccountToken(ctx, expired, AccountTokenReset); !errors.Is(err, ErrTokenInvalid) {
			t.Fatalf("an expired reset = %v", err)
		}

		// Google links once per subject.
		if err := st.LinkAccountGoogle(ctx, alice.ID, "g-1"); err != nil {
			t.Fatal(err)
		}
		bob, _ := st.CreateAccount(ctx, NewAccount{Login: "bob", Password: "bob-password-11"})
		if err := st.LinkAccountGoogle(ctx, bob.ID, "g-1"); err == nil || !strings.Contains(err.Error(), "another account") {
			t.Fatalf("a subject linked twice = %v", err)
		}
		linked, _ := st.GetAccountByGoogle(ctx, "g-1")
		if linked == nil || linked.ID != alice.ID || !linked.GoogleLinked || !linked.EmailVerified {
			t.Fatalf("by Google = %+v", linked)
		}

		// A handoff is collected with the verifier, once.
		verifier := strings.Repeat("x", 64)
		if err := st.CreateHandoffToken(ctx, alice.ID, PKCEChallenge(verifier), time.Minute); err != nil {
			t.Fatal(err)
		}
		if _, err := st.UseHandoffToken(ctx, strings.Repeat("y", 64)); !errors.Is(err, ErrTokenInvalid) {
			t.Fatalf("a wrong verifier = %v", err)
		}
		if handoff, err := st.UseHandoffToken(ctx, verifier); err != nil || handoff.AccountID != alice.ID {
			t.Fatalf("handoff = %+v %v", handoff, err)
		}
		if _, err := st.UseHandoffToken(ctx, verifier); !errors.Is(err, ErrTokenInvalid) {
			t.Fatalf("a collected handoff = %v", err)
		}

		// Changing the address drops its confirmation and pending checks.
		pending, _ := st.CreateAccountToken(ctx, alice.ID, AccountTokenVerifyEmail, alice.Email, "", time.Hour)
		changed, err := st.SetAccountEmail(ctx, alice.ID, "alice@new.example", false)
		if err != nil || changed.Email != "alice@new.example" || changed.EmailVerified {
			t.Fatalf("changed = %+v %v", changed, err)
		}
		if _, err := st.UseAccountToken(ctx, pending, AccountTokenVerifyEmail); !errors.Is(err, ErrTokenInvalid) {
			t.Fatalf("a check for the old address = %v", err)
		}

		// A handover carries the address and the link, but not one that is
		// already someone else's here.
		exported, err := st.ExportAccountsForHandover(ctx)
		if err != nil {
			t.Fatal(err)
		}
		var handed HandoverAccount
		for _, account := range exported {
			if account.Login == "alice" {
				handed = account
			}
		}
		if handed.Email != "alice@new.example" || handed.GoogleSubject != "g-1" {
			t.Fatalf("exported = %+v", handed)
		}
	})
}

func TestSignupCodes(t *testing.T) {
	pushStores(t, func(t *testing.T, st *Store) {
		ctx := context.Background()
		if err := st.CreateSignupCode(ctx, "New@Example.com", "111111", time.Minute); err != nil {
			t.Fatal(err)
		}
		// A newer code replaces the older one.
		if err := st.CreateSignupCode(ctx, "new@example.com", "222222", time.Minute); err != nil {
			t.Fatal(err)
		}
		if err := st.UseSignupCode(ctx, "new@example.com", "111111"); !errors.Is(err, ErrSignupCodeWrong) {
			t.Fatalf("the replaced code = %v", err)
		}
		if err := st.UseSignupCode(ctx, "other@example.com", "222222"); !errors.Is(err, ErrTokenInvalid) {
			t.Fatalf("another address = %v", err)
		}
		if err := st.UseSignupCode(ctx, "NEW@example.com", " 222222 "); err != nil {
			t.Fatalf("the right code = %v", err)
		}
		if err := st.UseSignupCode(ctx, "new@example.com", "222222"); !errors.Is(err, ErrTokenInvalid) {
			t.Fatalf("a spent code = %v", err)
		}
		// Five wrong guesses spend a code.
		if err := st.CreateSignupCode(ctx, "guess@example.com", "333333", time.Minute); err != nil {
			t.Fatal(err)
		}
		for attempt := 1; attempt <= 4; attempt++ {
			if err := st.UseSignupCode(ctx, "guess@example.com", "000000"); !errors.Is(err, ErrSignupCodeWrong) {
				t.Fatalf("wrong guess %d = %v", attempt, err)
			}
		}
		if err := st.UseSignupCode(ctx, "guess@example.com", "000000"); !errors.Is(err, ErrTokenInvalid) {
			t.Fatalf("the fifth wrong guess = %v", err)
		}
		if err := st.UseSignupCode(ctx, "guess@example.com", "333333"); !errors.Is(err, ErrTokenInvalid) {
			t.Fatalf("the right code after five wrong ones = %v", err)
		}
		// An expired code is spent.
		_ = st.CreateSignupCode(ctx, "late@example.com", "444444", -time.Second)
		if err := st.UseSignupCode(ctx, "late@example.com", "444444"); !errors.Is(err, ErrTokenInvalid) {
			t.Fatalf("an expired code = %v", err)
		}
	})
}
