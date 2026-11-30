package store

import (
	"context"
	"encoding/json"

	"github.com/wangning19940904/AgentMux/core"
)

// Phone calls placed from the Meetings workspace (phonecall/). They belong to
// the machine that placed them, so the table is not a hub table.

const phoneCallSchema = `
CREATE TABLE IF NOT EXISTS phone_calls (
	id TEXT PRIMARY KEY,
	status TEXT NOT NULL,
	data TEXT NOT NULL,
	created_at TEXT NOT NULL,
	updated_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_phone_calls_created ON phone_calls(created_at DESC);
CREATE INDEX IF NOT EXISTS idx_phone_calls_status ON phone_calls(status);
`

// SavePhoneCall inserts or replaces a call by ID.
func (s *Store) SavePhoneCall(ctx context.Context, call core.PhoneCall) error {
	data, err := json.Marshal(call)
	if err != nil {
		return err
	}
	_, err = s.writer.ExecContext(ctx, `INSERT INTO phone_calls (id,status,data,created_at,updated_at) VALUES (?,?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET status=excluded.status,data=excluded.data,updated_at=excluded.updated_at`,
		call.ID, call.Status, string(data), formatControlTime(call.CreatedAt), formatControlTime(call.UpdatedAt))
	return err
}

// GetPhoneCall returns one call, or nil when there is none.
func (s *Store) GetPhoneCall(ctx context.Context, id string) (*core.PhoneCall, error) {
	return getSuperAgentRow[core.PhoneCall](ctx, s, `SELECT data FROM phone_calls WHERE id=?`, id)
}

// ListPhoneCalls returns the newest calls first, at most limit of them.
func (s *Store) ListPhoneCalls(ctx context.Context, limit int) ([]core.PhoneCall, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	rows, err := s.db.QueryContext(ctx, `SELECT data FROM phone_calls ORDER BY created_at DESC, id LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	return scanSuperAgentRows[core.PhoneCall](rows)
}

// ListOpenPhoneCalls returns the calls that have not reached a final status,
// so a restarted daemon can keep following them.
func (s *Store) ListOpenPhoneCalls(ctx context.Context) ([]core.PhoneCall, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT data FROM phone_calls WHERE status NOT IN (?,?) ORDER BY created_at`,
		core.PhoneCallEnded, core.PhoneCallFailed)
	if err != nil {
		return nil, err
	}
	return scanSuperAgentRows[core.PhoneCall](rows)
}
