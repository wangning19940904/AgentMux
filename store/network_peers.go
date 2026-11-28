package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"

	"github.com/wangning19940904/AgentMux/core"
)

// Peering of the Agent Network: the other hubs this one knows, the contacts
// between their cards and this hub's, the envelopes already taken (so a
// replay does nothing) and the envelopes still to be delivered.

const networkPeersSchema = `
CREATE TABLE IF NOT EXISTS network_peers (
	hub_id TEXT PRIMARY KEY,
	name TEXT,
	endpoints TEXT NOT NULL,
	sign_key TEXT NOT NULL,
	box_key TEXT NOT NULL,
	status TEXT NOT NULL,
	source TEXT,
	pinned_at TEXT,
	last_seen_at TEXT,
	last_error TEXT,
	new_sign_key TEXT,
	new_box_key TEXT,
	key_changed_at TEXT,
	created_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS network_contacts (
	id TEXT PRIMARY KEY,
	request_id TEXT NOT NULL,
	direction TEXT NOT NULL,
	status TEXT NOT NULL,
	local_card_id TEXT NOT NULL,
	local_handle TEXT NOT NULL,
	local_address TEXT NOT NULL,
	owner_account_id TEXT,
	remote_hub_id TEXT NOT NULL,
	remote_handle TEXT NOT NULL,
	remote_address TEXT NOT NULL,
	remote_card_id TEXT,
	note TEXT,
	requested_by TEXT,
	mail_contact_id TEXT,
	problem TEXT,
	requested_at TEXT NOT NULL,
	decided_at TEXT,
	created_at TEXT NOT NULL,
	UNIQUE (remote_hub_id, request_id)
);
CREATE INDEX IF NOT EXISTS idx_network_contacts_pair ON network_contacts(local_card_id, remote_hub_id, remote_handle);
CREATE TABLE IF NOT EXISTS network_ingress (
	from_hub TEXT NOT NULL,
	id TEXT NOT NULL,
	type TEXT NOT NULL,
	status TEXT NOT NULL,
	reason TEXT,
	received_at TEXT NOT NULL,
	PRIMARY KEY (from_hub, id)
);
CREATE TABLE IF NOT EXISTS network_outbox (
	id TEXT PRIMARY KEY,
	hub_id TEXT NOT NULL,
	type TEXT NOT NULL,
	body TEXT NOT NULL,
	created_at TEXT NOT NULL,
	attempts INTEGER NOT NULL DEFAULT 0,
	last_error TEXT,
	done_at TEXT
);
`

// networkPeeringMigration is migration 51 on PostgreSQL. SQLite runs the
// same statements in migrateNetworkPeeringSQLite.
const networkPeeringMigration = networkCardsSchema + networkPeersSchema

func (s *Store) migrateNetworkPeeringSQLite() error {
	_, err := s.writer.Exec(networkPeeringMigration)
	return err
}

const peerColumns = `hub_id,name,endpoints,sign_key,box_key,status,source,pinned_at,last_seen_at,last_error,new_sign_key,new_box_key,key_changed_at,created_at`

// UpsertNetworkPeer saves what this hub knows about another hub.
func (s *Store) UpsertNetworkPeer(ctx context.Context, peer core.Peer) error {
	endpoints, err := json.Marshal(nonNilStrings(peer.Endpoints))
	if err != nil {
		return err
	}
	_, err = s.writer.ExecContext(ctx, `INSERT INTO network_peers (`+peerColumns+`) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(hub_id) DO UPDATE SET name=excluded.name, endpoints=excluded.endpoints, sign_key=excluded.sign_key,
			box_key=excluded.box_key, status=excluded.status, source=excluded.source, pinned_at=excluded.pinned_at,
			last_seen_at=excluded.last_seen_at, last_error=excluded.last_error, new_sign_key=excluded.new_sign_key,
			new_box_key=excluded.new_box_key, key_changed_at=excluded.key_changed_at`,
		peer.HubID, nullableString(peer.Name), string(endpoints), peer.SignKey, peer.BoxKey, peer.Status, nullableString(peer.Source),
		nullMailTime(peer.PinnedAt), nullMailTime(peer.LastSeenAt), nullableString(peer.LastError),
		nullableString(peer.NewSignKey), nullableString(peer.NewBoxKey), nullMailTime(peer.KeyChangedAt), formatControlTime(peer.CreatedAt))
	return err
}

// RecordNetworkPeerContact notes how the last attempt to reach a peer went:
// an empty problem is a success.
func (s *Store) RecordNetworkPeerContact(ctx context.Context, hubID, problem string, at time.Time) error {
	if problem == "" {
		_, err := s.writer.ExecContext(ctx, `UPDATE network_peers SET last_seen_at=?, last_error=NULL WHERE hub_id=?`, formatControlTime(at), hubID)
		return err
	}
	_, err := s.writer.ExecContext(ctx, `UPDATE network_peers SET last_error=? WHERE hub_id=?`, problem, hubID)
	return err
}

// GetNetworkPeer returns a peer or (nil, nil).
func (s *Store) GetNetworkPeer(ctx context.Context, hubID string) (*core.Peer, error) {
	peer, err := scanPeer(s.db.QueryRowContext(ctx, `SELECT `+peerColumns+` FROM network_peers WHERE hub_id=?`, hubID))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &peer, nil
}

// ListNetworkPeers returns every peer, oldest first.
func (s *Store) ListNetworkPeers(ctx context.Context) ([]core.Peer, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+peerColumns+` FROM network_peers ORDER BY created_at, hub_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []core.Peer{}
	for rows.Next() {
		peer, err := scanPeer(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, peer)
	}
	return out, rows.Err()
}

// DeleteNetworkPeer forgets a peer.
func (s *Store) DeleteNetworkPeer(ctx context.Context, hubID string) error {
	_, err := s.writer.ExecContext(ctx, `DELETE FROM network_peers WHERE hub_id=?`, hubID)
	return err
}

func scanPeer(row interface{ Scan(...any) error }) (core.Peer, error) {
	var peer core.Peer
	var name, source, pinned, seen, problem, newSign, newBox, changed sql.NullString
	var endpoints, created string
	if err := row.Scan(&peer.HubID, &name, &endpoints, &peer.SignKey, &peer.BoxKey, &peer.Status, &source, &pinned, &seen,
		&problem, &newSign, &newBox, &changed, &created); err != nil {
		return core.Peer{}, err
	}
	if err := json.Unmarshal([]byte(endpoints), &peer.Endpoints); err != nil || peer.Endpoints == nil {
		peer.Endpoints = []string{}
	}
	peer.Name, peer.Source, peer.LastError = name.String, source.String, problem.String
	peer.NewSignKey, peer.NewBoxKey = newSign.String, newBox.String
	peer.PinnedAt, peer.LastSeenAt, peer.KeyChangedAt = mailTime(pinned), mailTime(seen), mailTime(changed)
	peer.CreatedAt = parseControlTime(created)
	return peer, nil
}

const contactColumns = `id,request_id,direction,status,local_card_id,local_handle,local_address,owner_account_id,remote_hub_id,
	remote_handle,remote_address,remote_card_id,note,requested_by,mail_contact_id,problem,requested_at,decided_at,created_at`

// SaveNetworkContact inserts or replaces a contact by its id.
func (s *Store) SaveNetworkContact(ctx context.Context, contact core.NetworkContact) error {
	_, err := s.writer.ExecContext(ctx, `INSERT INTO network_contacts (`+contactColumns+`) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET problem=excluded.problem, request_id=excluded.request_id, remote_address=excluded.remote_address, direction=excluded.direction, status=excluded.status,
			remote_card_id=excluded.remote_card_id, note=excluded.note, requested_by=excluded.requested_by,
			mail_contact_id=excluded.mail_contact_id, requested_at=excluded.requested_at, decided_at=excluded.decided_at`,
		contact.ID, contact.RequestID, contact.Direction, contact.Status, contact.LocalCardID, contact.LocalHandle, contact.LocalAddress,
		nullableString(contact.OwnerAccountID), contact.RemoteHubID, contact.RemoteHandle, contact.RemoteAddress, nullableString(contact.RemoteCardID),
		nullableString(contact.Note), nullableString(contact.RequestedBy), nullableString(contact.MailContactID), nullableString(contact.Problem),
		formatControlTime(contact.RequestedAt), nullMailTime(contact.DecidedAt), formatControlTime(contact.CreatedAt))
	return err
}

// GetNetworkContact returns a contact or (nil, nil).
func (s *Store) GetNetworkContact(ctx context.Context, id string) (*core.NetworkContact, error) {
	return s.oneNetworkContact(ctx, `SELECT `+contactColumns+` FROM network_contacts WHERE id=?`, id)
}

// GetNetworkContactByRequest returns the contact a peer's request id names,
// or (nil, nil).
func (s *Store) GetNetworkContactByRequest(ctx context.Context, hubID, requestID string) (*core.NetworkContact, error) {
	return s.oneNetworkContact(ctx, `SELECT `+contactColumns+` FROM network_contacts WHERE remote_hub_id=? AND request_id=?`, hubID, requestID)
}

// FindNetworkContact returns the contact between a local card and a remote
// one, or (nil, nil).
func (s *Store) FindNetworkContact(ctx context.Context, localCardID, hubID, handle string) (*core.NetworkContact, error) {
	return s.oneNetworkContact(ctx, `SELECT `+contactColumns+` FROM network_contacts
		WHERE local_card_id=? AND remote_hub_id=? AND remote_handle=? ORDER BY created_at DESC LIMIT 1`, localCardID, hubID, handle)
}

// ListNetworkContacts returns every contact, newest request first.
func (s *Store) ListNetworkContacts(ctx context.Context) ([]core.NetworkContact, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+contactColumns+` FROM network_contacts ORDER BY requested_at DESC, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []core.NetworkContact{}
	for rows.Next() {
		contact, err := scanNetworkContact(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, contact)
	}
	return out, rows.Err()
}

// DeleteNetworkContact removes a contact's record.
func (s *Store) DeleteNetworkContact(ctx context.Context, id string) error {
	_, err := s.writer.ExecContext(ctx, `DELETE FROM network_contacts WHERE id=?`, id)
	return err
}

// CountNetworkRequestsFromHub counts the requests another hub made of this
// one since a moment.
func (s *Store) CountNetworkRequestsFromHub(ctx context.Context, hubID string, since time.Time) (int, error) {
	var count int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM network_contacts WHERE direction=? AND remote_hub_id=? AND requested_at>=?`,
		core.NetworkContactIn, hubID, formatControlTime(since)).Scan(&count)
	return count, err
}

// CountNetworkRequestsForCard counts the requests one local card received
// since a moment.
func (s *Store) CountNetworkRequestsForCard(ctx context.Context, cardID string, since time.Time) (int, error) {
	var count int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM network_contacts WHERE direction=? AND local_card_id=? AND requested_at>=?`,
		core.NetworkContactIn, cardID, formatControlTime(since)).Scan(&count)
	return count, err
}

func (s *Store) oneNetworkContact(ctx context.Context, query string, args ...any) (*core.NetworkContact, error) {
	contact, err := scanNetworkContact(s.db.QueryRowContext(ctx, query, args...))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &contact, nil
}

func scanNetworkContact(row interface{ Scan(...any) error }) (core.NetworkContact, error) {
	var contact core.NetworkContact
	var owner, remoteCard, note, requestedBy, mailContact, problem, decided sql.NullString
	var requested, created string
	if err := row.Scan(&contact.ID, &contact.RequestID, &contact.Direction, &contact.Status, &contact.LocalCardID, &contact.LocalHandle,
		&contact.LocalAddress, &owner, &contact.RemoteHubID, &contact.RemoteHandle, &contact.RemoteAddress, &remoteCard, &note, &requestedBy, &mailContact,
		&problem, &requested, &decided, &created); err != nil {
		return core.NetworkContact{}, err
	}
	contact.OwnerAccountID, contact.RemoteCardID, contact.Note = owner.String, remoteCard.String, note.String
	contact.RequestedBy, contact.MailContactID, contact.Problem = requestedBy.String, mailContact.String, problem.String
	contact.RequestedAt, contact.DecidedAt, contact.CreatedAt = parseControlTime(requested), mailTime(decided), parseControlTime(created)
	return contact, nil
}

// ClaimNetworkEnvelope records that this hub is taking an envelope. When the
// envelope was taken before, it returns the answer given then (its status
// is NetworkIngressProcessing while that work is still going on).
func (s *Store) ClaimNetworkEnvelope(ctx context.Context, fromHub, id, kind string, at time.Time) (*core.EnvelopeReply, error) {
	result, err := s.writer.ExecContext(ctx, `INSERT INTO network_ingress (from_hub,id,type,status,reason,received_at) VALUES (?,?,?,?,NULL,?)
		ON CONFLICT(from_hub, id) DO NOTHING`, fromHub, id, kind, core.NetworkIngressProcessing, formatControlTime(at))
	if err != nil {
		return nil, err
	}
	if rows, err := result.RowsAffected(); err != nil {
		return nil, err
	} else if rows > 0 {
		return nil, nil
	}
	var reply core.EnvelopeReply
	var reason sql.NullString
	if err := s.db.QueryRowContext(ctx, `SELECT status,reason FROM network_ingress WHERE from_hub=? AND id=?`, fromHub, id).
		Scan(&reply.Status, &reason); err != nil {
		return nil, err
	}
	reply.Reason = reason.String
	return &reply, nil
}

// FinishNetworkEnvelope records the answer given to an envelope.
func (s *Store) FinishNetworkEnvelope(ctx context.Context, fromHub, id string, reply core.EnvelopeReply) error {
	_, err := s.writer.ExecContext(ctx, `UPDATE network_ingress SET status=?, reason=? WHERE from_hub=? AND id=?`,
		reply.Status, nullableString(reply.Reason), fromHub, id)
	return err
}

// ReleaseNetworkEnvelope forgets an envelope whose work failed for now, so
// its next delivery is taken afresh.
func (s *Store) ReleaseNetworkEnvelope(ctx context.Context, fromHub, id string) error {
	_, err := s.writer.ExecContext(ctx, `DELETE FROM network_ingress WHERE from_hub=? AND id=?`, fromHub, id)
	return err
}

// PruneNetworkIngress forgets envelopes taken before a moment. They are
// refused by their age anyway.
func (s *Store) PruneNetworkIngress(ctx context.Context, before time.Time) error {
	_, err := s.writer.ExecContext(ctx, `DELETE FROM network_ingress WHERE received_at<?`, formatControlTime(before))
	return err
}

// InsertNetworkOutbox keeps an envelope for a peer until it is delivered.
func (s *Store) InsertNetworkOutbox(ctx context.Context, item core.NetworkOutboxItem) error {
	_, err := s.writer.ExecContext(ctx, `INSERT INTO network_outbox (id,hub_id,type,body,created_at,attempts) VALUES (?,?,?,?,?,0)`,
		item.ID, item.HubID, item.Type, string(item.Body), formatControlTime(item.CreatedAt))
	return err
}

// ListNetworkOutbox returns the envelopes still to deliver, oldest first.
func (s *Store) ListNetworkOutbox(ctx context.Context, limit int) ([]core.NetworkOutboxItem, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id,hub_id,type,body,created_at,attempts,last_error FROM network_outbox
		WHERE done_at IS NULL ORDER BY created_at, id LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []core.NetworkOutboxItem{}
	for rows.Next() {
		var item core.NetworkOutboxItem
		var body, created string
		var problem sql.NullString
		if err := rows.Scan(&item.ID, &item.HubID, &item.Type, &body, &created, &item.Attempts, &problem); err != nil {
			return nil, err
		}
		item.Body, item.CreatedAt, item.LastError = json.RawMessage(body), parseControlTime(created), problem.String
		out = append(out, item)
	}
	return out, rows.Err()
}

// FinishNetworkOutbox marks an envelope delivered, or given up on when
// problem is set.
func (s *Store) FinishNetworkOutbox(ctx context.Context, id, problem string, at time.Time) error {
	_, err := s.writer.ExecContext(ctx, `UPDATE network_outbox SET done_at=?, last_error=? WHERE id=?`,
		formatControlTime(at), nullableString(problem), id)
	return err
}

// RecordNetworkOutboxAttempt records a delivery that did not get through.
func (s *Store) RecordNetworkOutboxAttempt(ctx context.Context, id, problem string) error {
	_, err := s.writer.ExecContext(ctx, `UPDATE network_outbox SET attempts=attempts+1, last_error=? WHERE id=?`, problem, id)
	return err
}
