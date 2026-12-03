package store

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/wangning19940904/AgentMux/core"
)

// An account's email address and Google link, and the one-time tokens that
// prove someone reads that address: a password reset, an address check, and
// the handoff that brings a Google sign-in made in a browser back to an app.
// Tokens are stored as SHA-256 hashes, like sessions; whoever holds the
// plaintext holds the link.

// accountTokensSchema is the token table, the same on both stores.
const accountTokensSchema = `
CREATE TABLE IF NOT EXISTS account_tokens (
	id TEXT PRIMARY KEY,
	account_id TEXT NOT NULL,
	purpose TEXT NOT NULL,
	token_hash TEXT NOT NULL,
	email TEXT,
	data TEXT,
	created_at TEXT NOT NULL,
	expires_at TEXT NOT NULL,
	used_at TEXT
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_account_tokens_hash ON account_tokens(token_hash);
CREATE INDEX IF NOT EXISTS idx_account_tokens_account ON account_tokens(account_id, purpose);
`

const accountIdentityIndexes = `
CREATE UNIQUE INDEX IF NOT EXISTS idx_accounts_email ON accounts(email) WHERE email IS NOT NULL;
CREATE UNIQUE INDEX IF NOT EXISTS idx_accounts_google ON accounts(google_subject) WHERE google_subject IS NOT NULL;
`

// accountIdentityPostgresMigration is migration 67. The columns are nullable
// with no default, as hub replication needs (see migration 31).
const accountIdentityPostgresMigration = `
ALTER TABLE accounts ADD COLUMN IF NOT EXISTS email TEXT;
ALTER TABLE accounts ADD COLUMN IF NOT EXISTS email_verified_at TEXT;
ALTER TABLE accounts ADD COLUMN IF NOT EXISTS google_subject TEXT;
` + accountIdentityIndexes + accountTokensSchema

func (s *Store) migrateAccountIdentitySQLite() error {
	for _, column := range []string{"email", "email_verified_at", "google_subject"} {
		if err := s.ensureColumn("accounts", column, "TEXT"); err != nil {
			return err
		}
	}
	if _, err := s.writer.Exec(accountIdentityIndexes); err != nil {
		return err
	}
	_, err := s.writer.Exec(accountTokensSchema)
	return err
}

// Purposes of an account token.
const (
	AccountTokenReset       = "reset"
	AccountTokenVerifyEmail = "verify-email"
	// AccountTokenHandoff brings a Google sign-in made in a browser to the
	// app that opened it. Its hash is of the app's challenge, and the app
	// collects it with the verifier.
	AccountTokenHandoff = "handoff"
)

var (
	// ErrEmailTaken is returned when another account uses the address.
	ErrEmailTaken = errors.New("that email address belongs to another account")
	// ErrTokenInvalid is returned for an unknown, used or expired token.
	ErrTokenInvalid = errors.New("this link is invalid or has expired; ask for a new one")
)

// AccountToken is a stored one-time token, without its plaintext.
type AccountToken struct {
	ID        string
	AccountID string
	Purpose   string
	Email     string
	Data      string
	CreatedAt time.Time
	ExpiresAt time.Time
}

// GetAccountByEmail returns the account with this address, or (nil, nil).
func (s *Store) GetAccountByEmail(ctx context.Context, email string) (*core.Account, error) {
	email = core.NormalizeEmail(email)
	if email == "" {
		return nil, nil
	}
	return s.getAccount(ctx, `email=?`, email)
}

// GetAccountByGoogle returns the account a Google subject signs in to, or
// (nil, nil).
func (s *Store) GetAccountByGoogle(ctx context.Context, subject string) (*core.Account, error) {
	subject = strings.TrimSpace(subject)
	if subject == "" {
		return nil, nil
	}
	return s.getAccount(ctx, `google_subject=?`, subject)
}

// LoginForIdentifier resolves what a person typed to sign in, a login name
// or an email address, to the account's login name. An address no account
// uses resolves to "".
func (s *Store) LoginForIdentifier(ctx context.Context, identifier string) (string, error) {
	if !core.LooksLikeEmail(identifier) {
		return core.NormalizeLogin(identifier), nil
	}
	account, err := s.GetAccountByEmail(ctx, identifier)
	if err != nil || account == nil {
		return "", err
	}
	return account.Login, nil
}

// SetAccountEmail gives an account an address, unverified unless verified
// is true. An empty address removes it. Changing the address ends its
// pending checks.
func (s *Store) SetAccountEmail(ctx context.Context, accountID, email string, verified bool) (*core.Account, error) {
	email = core.NormalizeEmail(email)
	if email != "" {
		if err := core.ValidateEmail(email); err != nil {
			return nil, err
		}
	}
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	if email != "" {
		var other int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM accounts WHERE email=? AND id<>?`, email, accountID).Scan(&other); err != nil {
			return nil, err
		}
		if other > 0 {
			return nil, ErrEmailTaken
		}
	}
	stamp := time.Now().UTC().Format(time.RFC3339Nano)
	var verifiedAt any
	if verified && email != "" {
		verifiedAt = stamp
	}
	result, err := tx.ExecContext(ctx, `UPDATE accounts SET email=?,email_verified_at=?,updated_at=? WHERE id=?`,
		nullableString(email), verifiedAt, stamp, accountID)
	if err != nil {
		return nil, uniqueEmailError(err)
	}
	if count, err := result.RowsAffected(); err == nil && count == 0 {
		return nil, ErrAccountNotFound
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM account_tokens WHERE account_id=? AND purpose=? AND used_at IS NULL`,
		accountID, AccountTokenVerifyEmail); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return s.GetAccount(ctx, accountID)
}

// MarkAccountEmailVerified records that the account's current address was
// proved, if it is still email.
func (s *Store) MarkAccountEmailVerified(ctx context.Context, accountID, email string) error {
	stamp := time.Now().UTC().Format(time.RFC3339Nano)
	_, err := s.writer.ExecContext(ctx, `UPDATE accounts SET email_verified_at=?,updated_at=? WHERE id=? AND email=?`,
		stamp, stamp, accountID, core.NormalizeEmail(email))
	return err
}

// LinkAccountGoogle makes a Google subject sign in to an account. A subject
// linked to another account is refused.
func (s *Store) LinkAccountGoogle(ctx context.Context, accountID, subject string) error {
	subject = strings.TrimSpace(subject)
	if subject == "" {
		return errors.New("no Google account to link")
	}
	existing, err := s.GetAccountByGoogle(ctx, subject)
	if err != nil {
		return err
	}
	if existing != nil && existing.ID != accountID {
		return errors.New("that Google account already signs in to another account")
	}
	stamp := time.Now().UTC().Format(time.RFC3339Nano)
	result, err := s.writer.ExecContext(ctx, `UPDATE accounts SET google_subject=?,updated_at=? WHERE id=?`, subject, stamp, accountID)
	if err != nil {
		return err
	}
	if count, err := result.RowsAffected(); err == nil && count == 0 {
		return ErrAccountNotFound
	}
	return nil
}

// UnlinkAccountGoogle stops a Google account signing in to this one.
func (s *Store) UnlinkAccountGoogle(ctx context.Context, accountID string) error {
	stamp := time.Now().UTC().Format(time.RFC3339Nano)
	_, err := s.writer.ExecContext(ctx, `UPDATE accounts SET google_subject=NULL,updated_at=? WHERE id=?`, stamp, accountID)
	return err
}

// CreateAccountToken stores a one-time token and returns its plaintext.
// Issuing a reset or an address check replaces the account's earlier unused
// ones of that purpose, so only the newest link works.
func (s *Store) CreateAccountToken(ctx context.Context, accountID, purpose, email, data string, ttl time.Duration) (string, error) {
	token := generateSecret("amxt_")
	return token, s.storeAccountToken(ctx, accountID, purpose, HashSecret(token), email, data, ttl)
}

// CreateHandoffToken stores a Google sign-in for an app to collect with the
// verifier whose S256 challenge it sent.
func (s *Store) CreateHandoffToken(ctx context.Context, accountID, challenge string, ttl time.Duration) error {
	return s.storeAccountToken(ctx, accountID, AccountTokenHandoff, "challenge:"+strings.TrimSpace(challenge), "", "", ttl)
}

func (s *Store) storeAccountToken(ctx context.Context, accountID, purpose, hash, email, data string, ttl time.Duration) error {
	now := time.Now().UTC()
	stamp := now.Format(time.RFC3339Nano)
	if _, err := s.writer.ExecContext(ctx, `DELETE FROM account_tokens WHERE expires_at<? OR used_at IS NOT NULL`, stamp); err != nil {
		return err
	}
	if purpose != AccountTokenHandoff {
		if _, err := s.writer.ExecContext(ctx, `DELETE FROM account_tokens WHERE account_id=? AND purpose=?`, accountID, purpose); err != nil {
			return err
		}
	}
	_, err := s.writer.ExecContext(ctx, `INSERT INTO account_tokens (id,account_id,purpose,token_hash,email,data,created_at,expires_at)
		VALUES (?,?,?,?,?,?,?,?)`,
		newRecordID("atok"), accountID, purpose, hash, nullableString(core.NormalizeEmail(email)), nullableString(data),
		stamp, now.Add(ttl).Format(time.RFC3339Nano))
	return err
}

// UseAccountToken spends a token of one purpose: it returns the token's
// record once, and ErrTokenInvalid for an unknown, used or expired one.
func (s *Store) UseAccountToken(ctx context.Context, token, purpose string) (*AccountToken, error) {
	return s.useAccountToken(ctx, HashSecret(strings.TrimSpace(token)), purpose)
}

// UseHandoffToken spends the handoff whose challenge the verifier answers.
func (s *Store) UseHandoffToken(ctx context.Context, verifier string) (*AccountToken, error) {
	verifier = strings.TrimSpace(verifier)
	if len(verifier) < 43 || len(verifier) > 128 {
		return nil, ErrTokenInvalid
	}
	return s.useAccountToken(ctx, "challenge:"+PKCEChallenge(verifier), AccountTokenHandoff)
}

// PKCEChallenge is the S256 challenge of a verifier (RFC 7636).
func PKCEChallenge(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func (s *Store) useAccountToken(ctx context.Context, hash, purpose string) (*AccountToken, error) {
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	var record AccountToken
	var storedHash string
	var email, data sql.NullString
	var created, expires string
	err = tx.QueryRowContext(ctx, `SELECT id,account_id,purpose,token_hash,email,data,created_at,expires_at FROM account_tokens
		WHERE token_hash=? AND used_at IS NULL`, hash).Scan(&record.ID, &record.AccountID, &record.Purpose, &storedHash,
		&email, &data, &created, &expires)
	if err == sql.ErrNoRows {
		return nil, ErrTokenInvalid
	}
	if err != nil {
		return nil, err
	}
	record.Email, record.Data = email.String, data.String
	record.CreatedAt, _ = time.Parse(time.RFC3339Nano, created)
	record.ExpiresAt, _ = time.Parse(time.RFC3339Nano, expires)
	now := time.Now().UTC()
	if record.Purpose != purpose || subtle.ConstantTimeCompare([]byte(storedHash), []byte(hash)) != 1 || !now.Before(record.ExpiresAt) {
		return nil, ErrTokenInvalid
	}
	result, err := tx.ExecContext(ctx, `UPDATE account_tokens SET used_at=? WHERE id=? AND used_at IS NULL`, now.Format(time.RFC3339Nano), record.ID)
	if err != nil {
		return nil, err
	}
	if count, err := result.RowsAffected(); err == nil && count == 0 {
		return nil, ErrTokenInvalid
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return &record, nil
}

// uniqueEmailError turns a unique-index violation on the address into
// ErrEmailTaken, for a race the count above did not see.
func uniqueEmailError(err error) error {
	if err != nil && (strings.Contains(err.Error(), "idx_accounts_email") || strings.Contains(err.Error(), "accounts.email")) {
		return ErrEmailTaken
	}
	return err
}

// AccountTokenSignupCode is a code mailed to an address before the account
// exists: whoever types it back proves they read that address. It has no
// account, so it is found by its address, and five wrong guesses spend it.
const AccountTokenSignupCode = "signup-code"

// maxSignupCodeAttempts is how many wrong codes spend a signup code.
const maxSignupCodeAttempts = 5

// ErrSignupCodeWrong is returned for a wrong code that may be tried again.
var ErrSignupCodeWrong = errors.New("that code is not right; check the email and try again")

// CreateSignupCode stores the code for an address, replacing an earlier one.
func (s *Store) CreateSignupCode(ctx context.Context, email, code string, ttl time.Duration) error {
	email = core.NormalizeEmail(email)
	now := time.Now().UTC()
	stamp := now.Format(time.RFC3339Nano)
	if _, err := s.writer.ExecContext(ctx, `DELETE FROM account_tokens WHERE expires_at<? OR used_at IS NOT NULL OR (purpose=? AND email=?)`,
		stamp, AccountTokenSignupCode, email); err != nil {
		return err
	}
	_, err := s.writer.ExecContext(ctx, `INSERT INTO account_tokens (id,account_id,purpose,token_hash,email,data,created_at,expires_at)
		VALUES (?,?,?,?,?,?,?,?)`,
		newRecordID("atok"), "", AccountTokenSignupCode, HashSecret(email+"\x00"+strings.TrimSpace(code)), email, "0",
		stamp, now.Add(ttl).Format(time.RFC3339Nano))
	return err
}

// UseSignupCode spends the code for an address. A wrong code counts against
// it and returns ErrSignupCodeWrong; an unknown, expired or spent one
// returns ErrTokenInvalid.
func (s *Store) UseSignupCode(ctx context.Context, email, code string) error {
	email = core.NormalizeEmail(email)
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var id, hash, expires string
	var attempts sql.NullString
	err = tx.QueryRowContext(ctx, `SELECT id,token_hash,expires_at,data FROM account_tokens
		WHERE purpose=? AND email=? AND used_at IS NULL ORDER BY created_at DESC LIMIT 1`, AccountTokenSignupCode, email).
		Scan(&id, &hash, &expires, &attempts)
	if err == sql.ErrNoRows {
		return ErrTokenInvalid
	}
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	if expiresAt, err := time.Parse(time.RFC3339Nano, expires); err != nil || !now.Before(expiresAt) {
		return ErrTokenInvalid
	}
	want := HashSecret(email + "\x00" + strings.TrimSpace(code))
	if subtle.ConstantTimeCompare([]byte(hash), []byte(want)) != 1 {
		tried := 1
		if attempts.Valid {
			var previous int
			if _, scanErr := fmt.Sscan(attempts.String, &previous); scanErr == nil {
				tried = previous + 1
			}
		}
		if tried >= maxSignupCodeAttempts {
			_, err = tx.ExecContext(ctx, `DELETE FROM account_tokens WHERE id=?`, id)
		} else {
			_, err = tx.ExecContext(ctx, `UPDATE account_tokens SET data=? WHERE id=?`, fmt.Sprint(tried), id)
		}
		if err != nil {
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
		if tried >= maxSignupCodeAttempts {
			return ErrTokenInvalid
		}
		return ErrSignupCodeWrong
	}
	if _, err := tx.ExecContext(ctx, `UPDATE account_tokens SET used_at=? WHERE id=?`, now.Format(time.RFC3339Nano), id); err != nil {
		return err
	}
	return tx.Commit()
}
