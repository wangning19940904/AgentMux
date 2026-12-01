package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"

	"github.com/wangning19940904/AgentMux/core"
)

// The A2A gateway's keys and tasks (core/a2a.go). A key keeps a digest of
// its secret, never the secret. A task is kept whole as JSON beside the
// columns it is looked up by.

const networkA2ASchema = `
CREATE TABLE IF NOT EXISTS network_a2a_keys (
	id TEXT PRIMARY KEY,
	card_id TEXT NOT NULL,
	name TEXT NOT NULL,
	grant_mode TEXT NOT NULL,
	secret_hash TEXT NOT NULL UNIQUE,
	hint TEXT NOT NULL,
	created_by TEXT,
	created_at TEXT NOT NULL,
	last_used_at TEXT,
	revoked_at TEXT
);
CREATE INDEX IF NOT EXISTS idx_network_a2a_keys_card ON network_a2a_keys(card_id, created_at);
CREATE TABLE IF NOT EXISTS network_a2a_tasks (
	id TEXT PRIMARY KEY,
	key_id TEXT NOT NULL,
	context_id TEXT NOT NULL,
	state TEXT NOT NULL,
	data TEXT NOT NULL,
	created_at TEXT NOT NULL,
	updated_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_network_a2a_tasks_key ON network_a2a_tasks(key_id, created_at);
`

// networkA2APostgresMigration is migration 56; SQLite runs the same
// statements in migrateNetworkA2ASQLite.
const networkA2APostgresMigration = networkA2ASchema

func (s *Store) migrateNetworkA2ASQLite() error {
	_, err := s.writer.Exec(networkA2ASchema)
	return err
}

const a2aKeyColumns = `id,card_id,name,grant_mode,secret_hash,hint,created_by,created_at,last_used_at,revoked_at`

// InsertA2AKey stores a new key.
func (s *Store) InsertA2AKey(ctx context.Context, key core.A2AKey) error {
	_, err := s.writer.ExecContext(ctx, `INSERT INTO network_a2a_keys (`+a2aKeyColumns+`) VALUES (?,?,?,?,?,?,?,?,?,?)`,
		key.ID, key.CardID, key.Name, key.Grant, key.SecretHash, key.Hint, nullableString(key.CreatedBy),
		formatControlTime(key.CreatedAt), nullMailTime(key.LastUsedAt), nullMailTime(key.RevokedAt))
	return err
}

// GetA2AKey returns a key or (nil, nil).
func (s *Store) GetA2AKey(ctx context.Context, id string) (*core.A2AKey, error) {
	return s.oneA2AKey(ctx, `SELECT `+a2aKeyColumns+` FROM network_a2a_keys WHERE id=?`, id)
}

// GetA2AKeyBySecretHash returns the key whose secret has a digest, or
// (nil, nil).
func (s *Store) GetA2AKeyBySecretHash(ctx context.Context, hash string) (*core.A2AKey, error) {
	return s.oneA2AKey(ctx, `SELECT `+a2aKeyColumns+` FROM network_a2a_keys WHERE secret_hash=?`, hash)
}

// ListA2AKeys returns a card's keys, oldest first; an empty card id lists
// every key.
func (s *Store) ListA2AKeys(ctx context.Context, cardID string) ([]core.A2AKey, error) {
	query, args := `SELECT `+a2aKeyColumns+` FROM network_a2a_keys ORDER BY created_at, id`, []any{}
	if cardID != "" {
		query, args = `SELECT `+a2aKeyColumns+` FROM network_a2a_keys WHERE card_id=? ORDER BY created_at, id`, []any{cardID}
	}
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []core.A2AKey{}
	for rows.Next() {
		key, err := scanA2AKey(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, key)
	}
	return out, rows.Err()
}

// RevokeA2AKey stops a key from working. A revoked key stays listed.
func (s *Store) RevokeA2AKey(ctx context.Context, id string, at time.Time) error {
	_, err := s.writer.ExecContext(ctx, `UPDATE network_a2a_keys SET revoked_at=? WHERE id=? AND revoked_at IS NULL`, formatControlTime(at), id)
	return err
}

// TouchA2AKey records that a key was used.
func (s *Store) TouchA2AKey(ctx context.Context, id string, at time.Time) error {
	_, err := s.writer.ExecContext(ctx, `UPDATE network_a2a_keys SET last_used_at=? WHERE id=?`, formatControlTime(at), id)
	return err
}

func (s *Store) oneA2AKey(ctx context.Context, query, arg string) (*core.A2AKey, error) {
	key, err := scanA2AKey(s.db.QueryRowContext(ctx, query, arg))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &key, nil
}

func scanA2AKey(row interface{ Scan(...any) error }) (core.A2AKey, error) {
	var key core.A2AKey
	var createdBy, lastUsed, revoked sql.NullString
	var created string
	if err := row.Scan(&key.ID, &key.CardID, &key.Name, &key.Grant, &key.SecretHash, &key.Hint, &createdBy, &created, &lastUsed, &revoked); err != nil {
		return core.A2AKey{}, err
	}
	key.CreatedBy, key.CreatedAt = createdBy.String, parseControlTime(created)
	key.LastUsedAt, key.RevokedAt = mailTime(lastUsed), mailTime(revoked)
	return key, nil
}

// SaveA2ATask stores a task, new or changed.
func (s *Store) SaveA2ATask(ctx context.Context, task core.A2ATask) error {
	encoded, err := json.Marshal(task)
	if err != nil {
		return err
	}
	_, err = s.writer.ExecContext(ctx, `INSERT INTO network_a2a_tasks (id,key_id,context_id,state,data,created_at,updated_at) VALUES (?,?,?,?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET state=excluded.state, data=excluded.data, updated_at=excluded.updated_at`,
		task.ID, task.KeyID, task.ContextID, task.State, string(encoded), formatControlTime(task.CreatedAt), formatControlTime(task.UpdatedAt))
	return err
}

// GetA2ATask returns a task or (nil, nil).
func (s *Store) GetA2ATask(ctx context.Context, id string) (*core.A2ATask, error) {
	var encoded string
	err := s.db.QueryRowContext(ctx, `SELECT data FROM network_a2a_tasks WHERE id=?`, id).Scan(&encoded)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var task core.A2ATask
	if err := json.Unmarshal([]byte(encoded), &task); err != nil {
		return nil, err
	}
	return &task, nil
}

// ListA2ATasks returns a key's latest tasks, oldest first.
func (s *Store) ListA2ATasks(ctx context.Context, keyID string, limit int) ([]core.A2ATask, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT data FROM (SELECT data, created_at, id FROM network_a2a_tasks WHERE key_id=?
		ORDER BY created_at DESC, id DESC LIMIT ?) latest ORDER BY created_at, id`, keyID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []core.A2ATask{}
	for rows.Next() {
		var encoded string
		if err := rows.Scan(&encoded); err != nil {
			return nil, err
		}
		var task core.A2ATask
		if err := json.Unmarshal([]byte(encoded), &task); err != nil {
			return nil, err
		}
		out = append(out, task)
	}
	return out, rows.Err()
}
