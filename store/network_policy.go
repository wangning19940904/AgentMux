package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"

	"github.com/wangning19940904/AgentMux/core"
)

// The Agent Network's controls (design §6): limits at each level, blocks,
// the state of conversations between parties of different owners, daily
// counts per sender and recipient, and the origin of messages from another
// owner while they travel.

// networkPolicySchema runs on both stores: migration 53 on PostgreSQL and
// migrateSQLite on SQLite.
const networkPolicySchema = `
CREATE TABLE IF NOT EXISTS network_limits (
	scope TEXT NOT NULL,
	scope_key TEXT NOT NULL,
	limits TEXT NOT NULL,
	grant_mode TEXT,
	updated_by TEXT,
	updated_at TEXT NOT NULL,
	PRIMARY KEY (scope, scope_key)
);
CREATE TABLE IF NOT EXISTS network_blocks (
	id TEXT PRIMARY KEY,
	owner_key TEXT NOT NULL,
	scope TEXT NOT NULL,
	block_value TEXT NOT NULL,
	note TEXT,
	created_by TEXT,
	created_at TEXT NOT NULL,
	UNIQUE (owner_key, scope, block_value)
);
CREATE TABLE IF NOT EXISTS network_threads (
	id TEXT PRIMARY KEY,
	pair TEXT NOT NULL,
	a_address TEXT NOT NULL,
	b_address TEXT NOT NULL,
	turns INTEGER NOT NULL DEFAULT 0,
	extra_turns INTEGER NOT NULL DEFAULT 0,
	paused_at TEXT,
	person_at TEXT,
	last_at TEXT NOT NULL,
	created_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_network_threads_pair ON network_threads(pair, last_at);
CREATE INDEX IF NOT EXISTS idx_network_threads_a ON network_threads(a_address);
CREATE INDEX IF NOT EXISTS idx_network_threads_b ON network_threads(b_address);
CREATE TABLE IF NOT EXISTS network_daily (
	from_address TEXT NOT NULL,
	to_address TEXT NOT NULL,
	day_key TEXT NOT NULL,
	messages INTEGER NOT NULL DEFAULT 0,
	turns INTEGER NOT NULL DEFAULT 0,
	tokens BIGINT NOT NULL DEFAULT 0,
	PRIMARY KEY (from_address, to_address, day_key)
);
CREATE TABLE IF NOT EXISTS network_mail_origins (
	message_id TEXT PRIMARY KEY,
	origin TEXT NOT NULL,
	created_at TEXT NOT NULL
);
`

// networkPolicyPostgresMigration is migration 53.
const networkPolicyPostgresMigration = networkPolicySchema

// migrateNetworkPolicySQLite is the SQLite side of migration 53.
func (s *Store) migrateNetworkPolicySQLite() error {
	_, err := s.writer.Exec(networkPolicySchema)
	return err
}

// Levels of network_limits.
const (
	networkLimitsHub     = "hub"
	networkLimitsCard    = "card"
	networkLimitsContact = "contact"
)

func contactLimitsKey(local, remote string) string { return local + " " + remote }

// GetNetworkHubLimits returns the limits the administrators set; zero fields
// were not set.
func (s *Store) GetNetworkHubLimits(ctx context.Context) (core.NetworkLimits, error) {
	limits, _, err := s.networkLimits(ctx, networkLimitsHub, "")
	if limits == nil {
		return core.NetworkLimits{}, err
	}
	return *limits, err
}

// SetNetworkHubLimits replaces the administrators' limits.
func (s *Store) SetNetworkHubLimits(ctx context.Context, limits core.NetworkLimits, by string) error {
	return s.setNetworkLimits(ctx, networkLimitsHub, "", limits, "", by)
}

// GetNetworkCardLimits returns one card's limits; zero fields were not set.
func (s *Store) GetNetworkCardLimits(ctx context.Context, cardID string) (core.NetworkLimits, error) {
	limits, _, err := s.networkLimits(ctx, networkLimitsCard, cardID)
	if limits == nil {
		return core.NetworkLimits{}, err
	}
	return *limits, err
}

// SetNetworkCardLimits replaces one card's limits.
func (s *Store) SetNetworkCardLimits(ctx context.Context, cardID string, limits core.NetworkLimits, by string) error {
	return s.setNetworkLimits(ctx, networkLimitsCard, cardID, limits, "", by)
}

// ListNetworkCardLimits returns every card's limits by card id.
func (s *Store) ListNetworkCardLimits(ctx context.Context) (map[string]core.NetworkLimits, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT scope_key, limits FROM network_limits WHERE scope=? ORDER BY scope_key`, networkLimitsCard)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]core.NetworkLimits{}
	for rows.Next() {
		var key, data string
		if err := rows.Scan(&key, &data); err != nil {
			return nil, err
		}
		var limits core.NetworkLimits
		_ = json.Unmarshal([]byte(data), &limits)
		out[key] = limits
	}
	return out, rows.Err()
}

// GetNetworkContactPolicy returns what the owner of local allows remote, or
// (nil, nil) when they set nothing.
func (s *Store) GetNetworkContactPolicy(ctx context.Context, local, remote string) (*core.NetworkContactPolicy, error) {
	var data string
	var grant, by sql.NullString
	var updated string
	err := s.db.QueryRowContext(ctx, `SELECT limits, grant_mode, updated_by, updated_at FROM network_limits WHERE scope=? AND scope_key=?`,
		networkLimitsContact, contactLimitsKey(local, remote)).Scan(&data, &grant, &by, &updated)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	policy := core.NetworkContactPolicy{Local: local, Remote: remote, Grant: grant.String, UpdatedBy: by.String, UpdatedAt: parseControlTime(updated)}
	_ = json.Unmarshal([]byte(data), &policy.Limits)
	return &policy, nil
}

// SetNetworkContactPolicy replaces what the owner of policy.Local allows
// policy.Remote.
func (s *Store) SetNetworkContactPolicy(ctx context.Context, policy core.NetworkContactPolicy) error {
	return s.setNetworkLimits(ctx, networkLimitsContact, contactLimitsKey(policy.Local, policy.Remote), policy.Limits, policy.Grant, policy.UpdatedBy)
}

func (s *Store) networkLimits(ctx context.Context, scope, key string) (*core.NetworkLimits, string, error) {
	var data string
	var grant sql.NullString
	err := s.db.QueryRowContext(ctx, `SELECT limits, grant_mode FROM network_limits WHERE scope=? AND scope_key=?`, scope, key).Scan(&data, &grant)
	if err == sql.ErrNoRows {
		return nil, "", nil
	}
	if err != nil {
		return nil, "", err
	}
	var limits core.NetworkLimits
	if err := json.Unmarshal([]byte(data), &limits); err != nil {
		return nil, "", err
	}
	return &limits, grant.String, nil
}

func (s *Store) setNetworkLimits(ctx context.Context, scope, key string, limits core.NetworkLimits, grant, by string) error {
	data, err := json.Marshal(limits)
	if err != nil {
		return err
	}
	_, err = s.writer.ExecContext(ctx, `INSERT INTO network_limits (scope, scope_key, limits, grant_mode, updated_by, updated_at)
		VALUES (?,?,?,?,?,?) ON CONFLICT(scope, scope_key) DO UPDATE SET limits=excluded.limits, grant_mode=excluded.grant_mode,
		updated_by=excluded.updated_by, updated_at=excluded.updated_at`,
		scope, key, string(data), nullableString(grant), nullableString(by), formatControlTime(time.Now().UTC()))
	return err
}

const networkBlockColumns = `id, owner_key, scope, block_value, note, created_by, created_at`

// InsertNetworkBlock stores a block and returns the one stored: blocking
// the same thing twice keeps the first.
func (s *Store) InsertNetworkBlock(ctx context.Context, block core.NetworkBlock) (*core.NetworkBlock, error) {
	if _, err := s.writer.ExecContext(ctx, `INSERT INTO network_blocks (`+networkBlockColumns+`) VALUES (?,?,?,?,?,?,?)
		ON CONFLICT(owner_key, scope, block_value) DO NOTHING`,
		block.ID, block.Owner, block.Scope, block.Value, nullableString(block.Note), nullableString(block.CreatedBy), formatControlTime(block.CreatedAt)); err != nil {
		return nil, err
	}
	blocks, err := s.listNetworkBlocks(ctx, `WHERE owner_key=? AND scope=? AND block_value=?`, block.Owner, block.Scope, block.Value)
	if err != nil || len(blocks) == 0 {
		return nil, err
	}
	return &blocks[0], nil
}

// GetNetworkBlock returns one block or (nil, nil).
func (s *Store) GetNetworkBlock(ctx context.Context, id string) (*core.NetworkBlock, error) {
	blocks, err := s.listNetworkBlocks(ctx, `WHERE id=?`, id)
	if err != nil || len(blocks) == 0 {
		return nil, err
	}
	return &blocks[0], nil
}

// ListNetworkBlocks returns every block, oldest first.
func (s *Store) ListNetworkBlocks(ctx context.Context) ([]core.NetworkBlock, error) {
	return s.listNetworkBlocks(ctx, ``)
}

// DeleteNetworkBlock lifts a block.
func (s *Store) DeleteNetworkBlock(ctx context.Context, id string) error {
	_, err := s.writer.ExecContext(ctx, `DELETE FROM network_blocks WHERE id=?`, id)
	return err
}

func (s *Store) listNetworkBlocks(ctx context.Context, where string, args ...any) ([]core.NetworkBlock, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+networkBlockColumns+` FROM network_blocks `+where+` ORDER BY created_at, id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []core.NetworkBlock{}
	for rows.Next() {
		var block core.NetworkBlock
		var note, by sql.NullString
		var created string
		if err := rows.Scan(&block.ID, &block.Owner, &block.Scope, &block.Value, &note, &by, &created); err != nil {
			return nil, err
		}
		block.Note, block.CreatedBy, block.CreatedAt = note.String, by.String, parseControlTime(created)
		out = append(out, block)
	}
	return out, rows.Err()
}

const networkThreadColumns = `id, a_address, b_address, turns, extra_turns, paused_at, person_at, last_at, created_at`

// CreateNetworkThread stores a new thread unless one with its id exists.
func (s *Store) CreateNetworkThread(ctx context.Context, thread core.NetworkThread) error {
	a, b := thread.A, thread.B
	if b < a {
		a, b = b, a
	}
	_, err := s.writer.ExecContext(ctx, `INSERT INTO network_threads (id, pair, a_address, b_address, turns, extra_turns, paused_at, person_at, last_at, created_at)
		VALUES (?,?,?,?,?,?,?,?,?,?) ON CONFLICT(id) DO NOTHING`,
		thread.ID, core.MailPair(a, b), a, b, thread.Turns, thread.ExtraTurns, nullMailTime(thread.PausedAt), nullMailTime(thread.PersonAt),
		formatControlTime(thread.LastAt), formatControlTime(thread.CreatedAt))
	return err
}

// GetNetworkThread returns one thread or (nil, nil).
func (s *Store) GetNetworkThread(ctx context.Context, id string) (*core.NetworkThread, error) {
	return s.oneNetworkThread(ctx, `SELECT `+networkThreadColumns+` FROM network_threads WHERE id=?`, id)
}

// LatestNetworkThread returns the thread of a pair that moved last, or
// (nil, nil).
func (s *Store) LatestNetworkThread(ctx context.Context, a, b string) (*core.NetworkThread, error) {
	return s.oneNetworkThread(ctx, `SELECT `+networkThreadColumns+` FROM network_threads WHERE pair=? ORDER BY last_at DESC, id DESC LIMIT 1`, core.MailPair(a, b))
}

// ListNetworkThreads returns the threads that moved last, newest first.
func (s *Store) ListNetworkThreads(ctx context.Context, limit int) ([]core.NetworkThread, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+networkThreadColumns+` FROM network_threads ORDER BY last_at DESC, id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []core.NetworkThread{}
	for rows.Next() {
		thread, err := scanNetworkThread(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, thread)
	}
	return out, rows.Err()
}

// AddNetworkThreadTurn counts one more turn in a thread.
func (s *Store) AddNetworkThreadTurn(ctx context.Context, id string, at time.Time) error {
	_, err := s.writer.ExecContext(ctx, `UPDATE network_threads SET turns=turns+1, last_at=? WHERE id=?`, formatControlTime(at), id)
	return err
}

// TouchNetworkThread records that a message moved in a thread.
func (s *Store) TouchNetworkThread(ctx context.Context, id string, at time.Time) error {
	_, err := s.writer.ExecContext(ctx, `UPDATE network_threads SET last_at=? WHERE id=?`, formatControlTime(at), id)
	return err
}

// PauseNetworkThread pauses a thread. It reports true only for the call
// that paused it, so its owners are told once.
func (s *Store) PauseNetworkThread(ctx context.Context, id string, at time.Time) (bool, error) {
	result, err := s.writer.ExecContext(ctx, `UPDATE network_threads SET paused_at=? WHERE id=? AND paused_at IS NULL`, formatControlTime(at), id)
	if err != nil {
		return false, err
	}
	rows, err := result.RowsAffected()
	return rows > 0, err
}

// ExtendNetworkThread grants a paused or running thread more turns, clears
// its pause and counts as a person writing in it.
func (s *Store) ExtendNetworkThread(ctx context.Context, id string, turns int, at time.Time) error {
	_, err := s.writer.ExecContext(ctx, `UPDATE network_threads SET extra_turns=extra_turns+?, paused_at=NULL, person_at=? WHERE id=?`,
		turns, formatControlTime(at), id)
	return err
}

// MarkNetworkPersonWrote records that a person who owns an address wrote to
// it, in every thread it is part of.
func (s *Store) MarkNetworkPersonWrote(ctx context.Context, address string, at time.Time) error {
	_, err := s.writer.ExecContext(ctx, `UPDATE network_threads SET person_at=? WHERE a_address=? OR b_address=?`,
		formatControlTime(at), address, address)
	return err
}

func (s *Store) oneNetworkThread(ctx context.Context, query string, args ...any) (*core.NetworkThread, error) {
	thread, err := scanNetworkThread(s.db.QueryRowContext(ctx, query, args...))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &thread, nil
}

func scanNetworkThread(row interface{ Scan(...any) error }) (core.NetworkThread, error) {
	var thread core.NetworkThread
	var paused, person sql.NullString
	var last, created string
	if err := row.Scan(&thread.ID, &thread.A, &thread.B, &thread.Turns, &thread.ExtraTurns, &paused, &person, &last, &created); err != nil {
		return core.NetworkThread{}, err
	}
	thread.PausedAt, thread.PersonAt = mailTime(paused), mailTime(person)
	thread.LastAt, thread.CreatedAt = parseControlTime(last), parseControlTime(created)
	return thread, nil
}

// AddNetworkDaily counts what one sender caused at one recipient on a day.
func (s *Store) AddNetworkDaily(ctx context.Context, from, to, day string, add core.NetworkDaily) error {
	_, err := s.writer.ExecContext(ctx, `INSERT INTO network_daily (from_address, to_address, day_key, messages, turns, tokens)
		VALUES (?,?,?,?,?,?) ON CONFLICT(from_address, to_address, day_key) DO UPDATE SET
		messages=network_daily.messages+excluded.messages, turns=network_daily.turns+excluded.turns, tokens=network_daily.tokens+excluded.tokens`,
		from, to, day, add.Messages, add.Turns, add.Tokens)
	return err
}

// GetNetworkDaily returns what one sender caused at one recipient on a day.
func (s *Store) GetNetworkDaily(ctx context.Context, from, to, day string) (core.NetworkDaily, error) {
	var daily core.NetworkDaily
	err := s.db.QueryRowContext(ctx, `SELECT messages, turns, tokens FROM network_daily WHERE from_address=? AND to_address=? AND day_key=?`,
		from, to, day).Scan(&daily.Messages, &daily.Turns, &daily.Tokens)
	if err == sql.ErrNoRows {
		return core.NetworkDaily{}, nil
	}
	return daily, err
}

// SaveMailOrigin keeps the origin of a message from another owner, so a
// later delivery attempt carries it too.
func (s *Store) SaveMailOrigin(ctx context.Context, messageID string, origin core.MailOrigin) error {
	data, err := json.Marshal(origin)
	if err != nil {
		return err
	}
	_, err = s.writer.ExecContext(ctx, `INSERT INTO network_mail_origins (message_id, origin, created_at) VALUES (?,?,?)
		ON CONFLICT(message_id) DO UPDATE SET origin=excluded.origin`, messageID, string(data), formatControlTime(time.Now().UTC()))
	return err
}

// GetMailOrigin returns a message's origin, or (nil, nil) for a message
// between parties of one owner.
func (s *Store) GetMailOrigin(ctx context.Context, messageID string) (*core.MailOrigin, error) {
	var data string
	err := s.db.QueryRowContext(ctx, `SELECT origin FROM network_mail_origins WHERE message_id=?`, messageID).Scan(&data)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var origin core.MailOrigin
	if err := json.Unmarshal([]byte(data), &origin); err != nil {
		return nil, err
	}
	return &origin, nil
}
