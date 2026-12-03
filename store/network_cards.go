package store

import (
	"context"
	"database/sql"
	"encoding/json"

	"github.com/wangning19940904/AgentMux/core"
)

// Cards of the Agent Network: this hub's own cards, and the cards of other
// hubs it was given. A local card is kept whole as JSON beside the columns
// it is looked up by. A remote card is the signed document exactly as it
// arrived, so it can be checked again.

const networkCardsSchema = `
CREATE TABLE IF NOT EXISTS network_cards (
	id TEXT PRIMARY KEY,
	handle TEXT NOT NULL UNIQUE,
	kind TEXT NOT NULL,
	subject TEXT UNIQUE,
	owner_account_id TEXT,
	visibility TEXT NOT NULL,
	card TEXT NOT NULL,
	version INTEGER NOT NULL,
	created_at TEXT NOT NULL,
	updated_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS network_remote_cards (
	id TEXT PRIMARY KEY,
	hub_id TEXT NOT NULL,
	handle TEXT NOT NULL,
	document TEXT NOT NULL,
	source TEXT,
	imported_by TEXT,
	created_at TEXT NOT NULL,
	updated_at TEXT NOT NULL,
	UNIQUE (hub_id, handle)
);
`

// InsertNetworkCard stores a new local card. The handle and the subject are
// unique, so a second card for either fails.
func (s *Store) InsertNetworkCard(ctx context.Context, card core.Card) error {
	encoded, err := json.Marshal(card)
	if err != nil {
		return err
	}
	_, err = s.writer.ExecContext(ctx, `INSERT INTO network_cards
		(id,handle,kind,subject,owner_account_id,visibility,card,version,created_at,updated_at) VALUES (?,?,?,?,?,?,?,?,?,?)`,
		card.ID, card.Handle, card.Kind, nullableString(card.Subject), nullableString(card.OwnerAccountID), card.Visibility,
		string(encoded), card.Version, formatControlTime(card.CreatedAt), formatControlTime(card.UpdatedAt))
	return err
}

// UpdateNetworkCard replaces a local card. Its id, handle and subject stay.
func (s *Store) UpdateNetworkCard(ctx context.Context, card core.Card) error {
	encoded, err := json.Marshal(card)
	if err != nil {
		return err
	}
	_, err = s.writer.ExecContext(ctx, `UPDATE network_cards SET kind=?, owner_account_id=?, visibility=?, card=?, version=?, updated_at=? WHERE id=?`,
		card.Kind, nullableString(card.OwnerAccountID), card.Visibility, string(encoded), card.Version,
		formatControlTime(card.UpdatedAt), card.ID)
	return err
}

// DeleteNetworkCard removes a local card.
func (s *Store) DeleteNetworkCard(ctx context.Context, id string) error {
	_, err := s.writer.ExecContext(ctx, `DELETE FROM network_cards WHERE id=?`, id)
	return err
}

// GetNetworkCard returns a local card or (nil, nil).
func (s *Store) GetNetworkCard(ctx context.Context, id string) (*core.Card, error) {
	return s.oneNetworkCard(ctx, `SELECT card FROM network_cards WHERE id=?`, id)
}

// GetNetworkCardByHandle returns the local card with a handle or (nil, nil).
func (s *Store) GetNetworkCardByHandle(ctx context.Context, handle string) (*core.Card, error) {
	return s.oneNetworkCard(ctx, `SELECT card FROM network_cards WHERE handle=?`, handle)
}

// GetNetworkCardBySubject returns the card published for a local address or
// (nil, nil).
func (s *Store) GetNetworkCardBySubject(ctx context.Context, subject string) (*core.Card, error) {
	return s.oneNetworkCard(ctx, `SELECT card FROM network_cards WHERE subject=?`, subject)
}

// ListNetworkCards returns every local card, oldest first.
func (s *Store) ListNetworkCards(ctx context.Context) ([]core.Card, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT card FROM network_cards ORDER BY created_at, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []core.Card{}
	for rows.Next() {
		var encoded string
		if err := rows.Scan(&encoded); err != nil {
			return nil, err
		}
		var card core.Card
		if err := json.Unmarshal([]byte(encoded), &card); err != nil {
			return nil, err
		}
		out = append(out, card)
	}
	return out, rows.Err()
}

func (s *Store) oneNetworkCard(ctx context.Context, query, arg string) (*core.Card, error) {
	var encoded string
	err := s.db.QueryRowContext(ctx, query, arg).Scan(&encoded)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var card core.Card
	if err := json.Unmarshal([]byte(encoded), &card); err != nil {
		return nil, err
	}
	return &card, nil
}

const remoteCardColumns = `id,hub_id,handle,document,source,imported_by,created_at,updated_at`

// UpsertNetworkRemoteCard keeps another hub's card. There is one row per hub
// and handle: saving the card again replaces its document. A card already
// kept keeps its source, except that an import from a directory names that
// directory, since a person chose it there. It returns the row as stored.
func (s *Store) UpsertNetworkRemoteCard(ctx context.Context, card core.RemoteCard) (*core.RemoteCard, error) {
	document, err := json.Marshal(card.Document)
	if err != nil {
		return nil, err
	}
	_, err = s.writer.ExecContext(ctx, `INSERT INTO network_remote_cards (`+remoteCardColumns+`) VALUES (?,?,?,?,?,?,?,?)
		ON CONFLICT(hub_id, handle) DO UPDATE SET document=excluded.document, updated_at=excluded.updated_at,
			imported_by=COALESCE(network_remote_cards.imported_by, excluded.imported_by),
			source=CASE WHEN excluded.source LIKE '`+core.RemoteCardFromDirectory+`:%' THEN excluded.source ELSE network_remote_cards.source END`,
		card.ID, card.HubID, card.Handle, string(document), nullableString(card.Source), nullableString(card.ImportedBy),
		formatControlTime(card.CreatedAt), formatControlTime(card.UpdatedAt))
	if err != nil {
		return nil, err
	}
	return s.GetNetworkRemoteCardByAddress(ctx, card.HubID, card.Handle)
}

// GetNetworkRemoteCard returns a remote card or (nil, nil).
func (s *Store) GetNetworkRemoteCard(ctx context.Context, id string) (*core.RemoteCard, error) {
	return s.oneRemoteCard(s.db.QueryRowContext(ctx, `SELECT `+remoteCardColumns+` FROM network_remote_cards WHERE id=?`, id))
}

// GetNetworkRemoteCardByAddress returns another hub's card by its hub and
// handle, or (nil, nil).
func (s *Store) GetNetworkRemoteCardByAddress(ctx context.Context, hubID, handle string) (*core.RemoteCard, error) {
	return s.oneRemoteCard(s.db.QueryRowContext(ctx, `SELECT `+remoteCardColumns+` FROM network_remote_cards WHERE hub_id=? AND handle=?`, hubID, handle))
}

// ListNetworkRemoteCards returns every remote card, oldest first.
func (s *Store) ListNetworkRemoteCards(ctx context.Context) ([]core.RemoteCard, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+remoteCardColumns+` FROM network_remote_cards ORDER BY created_at, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []core.RemoteCard{}
	for rows.Next() {
		card, err := scanRemoteCard(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, card)
	}
	return out, rows.Err()
}

// DeleteNetworkRemoteCard forgets a remote card.
func (s *Store) DeleteNetworkRemoteCard(ctx context.Context, id string) error {
	_, err := s.writer.ExecContext(ctx, `DELETE FROM network_remote_cards WHERE id=?`, id)
	return err
}

func (s *Store) oneRemoteCard(row *sql.Row) (*core.RemoteCard, error) {
	card, err := scanRemoteCard(row)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &card, nil
}

func scanRemoteCard(row interface{ Scan(...any) error }) (core.RemoteCard, error) {
	var card core.RemoteCard
	var document, created, updated string
	var source, importedBy sql.NullString
	if err := row.Scan(&card.ID, &card.HubID, &card.Handle, &document, &source, &importedBy, &created, &updated); err != nil {
		return core.RemoteCard{}, err
	}
	if err := json.Unmarshal([]byte(document), &card.Document); err != nil {
		return core.RemoteCard{}, err
	}
	card.Source, card.ImportedBy = source.String, importedBy.String
	card.CreatedAt, card.UpdatedAt = parseControlTime(created), parseControlTime(updated)
	return card, nil
}
