package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"

	"github.com/wangning19940904/AgentMux/core"
)

// The Agent Network (docs/architecture/agent-network.md). This file holds
// what every part of it shares: the hub's own identity, and the two columns
// that let mail be counted by conversation. Cards, peers, policy and the
// directory keep their tables in their own files and migrations.
//
// network_identity has one row. Its private keys are kept as they are: the
// hub has to sign and open with them. Before the network runs on a hub with
// a standby the table must join HubTables, so that a standby that takes over
// is the same hub to its peers (design §11.4).

// networkIdentitySchema runs on both stores: migration 50 on PostgreSQL and
// migrateSQLite on SQLite, which the tests use. A table added for the network
// has to be created in both places, in SQL both understand.
const networkIdentitySchema = `
CREATE TABLE IF NOT EXISTS network_identity (
	id INTEGER PRIMARY KEY CHECK (id = 1),
	hub_id TEXT NOT NULL,
	name TEXT,
	endpoints TEXT NOT NULL,
	sign_public TEXT NOT NULL,
	sign_private TEXT NOT NULL,
	box_public TEXT NOT NULL,
	box_private TEXT NOT NULL,
	created_at TEXT NOT NULL,
	updated_at TEXT NOT NULL
);
`

// networkMailIndex finds the messages of one thread.
const networkMailIndex = `
CREATE INDEX IF NOT EXISTS idx_mail_messages_thread ON mail_messages(thread, created_at) WHERE thread IS NOT NULL;
`

// networkPostgresMigration is migration 50. SQLite adds the two columns with
// ensureColumn instead, having no ADD COLUMN IF NOT EXISTS.
const networkPostgresMigration = networkIdentitySchema + `
ALTER TABLE mail_messages ADD COLUMN IF NOT EXISTS thread TEXT;
ALTER TABLE mail_messages ADD COLUMN IF NOT EXISTS kind TEXT;
` + networkMailIndex

// networkListenPostgresMigration is migration 54: the network listener's
// address when the Console turns it on rather than config.toml.
const networkListenPostgresMigration = `
ALTER TABLE network_identity ADD COLUMN IF NOT EXISTS listen TEXT;
`

// migrateNetworkSQLite is the SQLite side of migrations 50 and 54.
func (s *Store) migrateNetworkSQLite() error {
	if _, err := s.writer.Exec(networkIdentitySchema); err != nil {
		return err
	}
	if err := s.ensureColumn("network_identity", "listen", "TEXT"); err != nil {
		return err
	}
	for _, column := range []string{"thread", "kind"} {
		if err := s.ensureColumn("mail_messages", column, "TEXT"); err != nil {
			return err
		}
	}
	_, err := s.writer.Exec(networkMailIndex)
	return err
}

// GetNetworkIdentity returns this hub's identity or (nil, nil) when the
// network was never used here.
func (s *Store) GetNetworkIdentity(ctx context.Context) (*core.HubIdentityRecord, error) {
	var stored core.HubIdentityRecord
	var name, listen sql.NullString
	var endpoints, created, updated string
	err := s.db.QueryRowContext(ctx, `SELECT hub_id,name,endpoints,listen,sign_public,sign_private,box_public,box_private,created_at,updated_at
		FROM network_identity WHERE id=1`).Scan(&stored.HubID, &name, &endpoints, &listen, &stored.SignPublic, &stored.SignPrivate,
		&stored.BoxPublic, &stored.BoxPrivate, &created, &updated)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	stored.Name, stored.Listen = name.String, listen.String
	if err := json.Unmarshal([]byte(endpoints), &stored.Endpoints); err != nil || stored.Endpoints == nil {
		stored.Endpoints = []string{}
	}
	stored.CreatedAt, stored.UpdatedAt = parseControlTime(created), parseControlTime(updated)
	return &stored, nil
}

// CreateNetworkIdentity stores the hub's identity unless it already has one,
// and returns the one that is stored: when two callers race, both get the
// same identity.
func (s *Store) CreateNetworkIdentity(ctx context.Context, identity core.HubIdentityRecord) (*core.HubIdentityRecord, error) {
	endpoints, err := json.Marshal(nonNilStrings(identity.Endpoints))
	if err != nil {
		return nil, err
	}
	stamp := formatControlTime(time.Now().UTC())
	if _, err := s.writer.ExecContext(ctx, `INSERT INTO network_identity
		(id,hub_id,name,endpoints,sign_public,sign_private,box_public,box_private,created_at,updated_at)
		VALUES (1,?,?,?,?,?,?,?,?,?) ON CONFLICT(id) DO NOTHING`,
		identity.HubID, nullableString(identity.Name), string(endpoints), identity.SignPublic, identity.SignPrivate,
		identity.BoxPublic, identity.BoxPrivate, stamp, stamp); err != nil {
		return nil, err
	}
	return s.GetNetworkIdentity(ctx)
}

// SetNetworkProfile changes what the hub tells other hubs about itself: its
// name and the addresses it can be reached at. The keys never change.
func (s *Store) SetNetworkProfile(ctx context.Context, name string, endpoints []string) error {
	encoded, err := json.Marshal(nonNilStrings(endpoints))
	if err != nil {
		return err
	}
	_, err = s.writer.ExecContext(ctx, `UPDATE network_identity SET name=?, endpoints=?, updated_at=? WHERE id=1`,
		nullableString(name), string(encoded), formatControlTime(time.Now().UTC()))
	return err
}

// SetNetworkListen keeps the network listener's address the Console set;
// empty turns it off.
func (s *Store) SetNetworkListen(ctx context.Context, listen string) error {
	_, err := s.writer.ExecContext(ctx, `UPDATE network_identity SET listen=?, updated_at=? WHERE id=1`,
		nullableString(listen), formatControlTime(time.Now().UTC()))
	return err
}

func nonNilStrings(values []string) []string {
	if values == nil {
		return []string{}
	}
	return values
}
