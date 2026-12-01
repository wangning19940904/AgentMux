package store

import (
	"context"
	"database/sql"
	"time"

	"github.com/wangning19940904/AgentMux/core"
)

// The member hub's side of rooms another hub orders (agent-rooms.md §9.2):
// the invitations and memberships of this hub's agents there, and the turns
// they got and answered. Times are Unix milliseconds, as in network_rooms.go.

// networkRoomsRemoteSchema runs on both stores: migration 61 on PostgreSQL
// and migrateNetworkRoomsRemoteSQLite on SQLite.
const networkRoomsRemoteSchema = `
CREATE TABLE IF NOT EXISTS network_room_remote (
	id TEXT PRIMARY KEY,
	host_hub TEXT NOT NULL,
	host_name TEXT NOT NULL DEFAULT '',
	room_id TEXT NOT NULL,
	room_name TEXT NOT NULL,
	description TEXT NOT NULL DEFAULT '',
	card_id TEXT NOT NULL,
	handle TEXT NOT NULL,
	agent_address TEXT NOT NULL,
	agent_name TEXT NOT NULL DEFAULT '',
	inviter_name TEXT NOT NULL DEFAULT '',
	inviter_card TEXT NOT NULL,
	role TEXT NOT NULL DEFAULT '',
	grant_mode TEXT NOT NULL DEFAULT '',
	state TEXT NOT NULL,
	created_at BIGINT NOT NULL,
	updated_at BIGINT NOT NULL,
	UNIQUE (host_hub, room_id, handle)
);
CREATE TABLE IF NOT EXISTS network_room_remote_turns (
	turn_id TEXT PRIMARY KEY,
	remote_id TEXT NOT NULL,
	request_id TEXT NOT NULL,
	cause_name TEXT NOT NULL DEFAULT '',
	text TEXT NOT NULL,
	received_at BIGINT NOT NULL,
	delivered_at BIGINT NOT NULL DEFAULT 0,
	reply TEXT NOT NULL DEFAULT '',
	replied_at BIGINT NOT NULL DEFAULT 0,
	stopped_at BIGINT NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_network_room_remote_turns_remote ON network_room_remote_turns(remote_id, received_at);
CREATE INDEX IF NOT EXISTS idx_network_room_remote_turns_request ON network_room_remote_turns(request_id);
`

// networkRoomsRemotePostgresMigration is migration 61.
const networkRoomsRemotePostgresMigration = networkRoomsRemoteSchema

// migrateNetworkRoomsRemoteSQLite is the SQLite side of migration 61.
func (s *Store) migrateNetworkRoomsRemoteSQLite() error {
	_, err := s.writer.Exec(networkRoomsRemoteSchema)
	return err
}

const roomRemoteColumns = `id, host_hub, host_name, room_id, room_name, description, card_id, handle, agent_address, agent_name,
	inviter_name, inviter_card, role, grant_mode, state, created_at, updated_at`

func scanRoomRemote(row interface{ Scan(...any) error }) (core.RoomRemote, error) {
	var r core.RoomRemote
	var created, updated int64
	if err := row.Scan(&r.ID, &r.HostHub, &r.HostName, &r.RoomID, &r.RoomName, &r.Description, &r.CardID, &r.Handle, &r.AgentAddress,
		&r.AgentName, &r.InviterName, &r.InviterCard, &r.Role, &r.Grant, &r.State, &created, &updated); err != nil {
		return core.RoomRemote{}, err
	}
	r.CreatedAt, r.UpdatedAt = roomTime(created), roomTime(updated)
	return r, nil
}

// SaveRoomRemote stores an invitation or membership. A second invitation to
// the same room for the same card replaces the first one's details and
// state, keeping its id.
func (s *Store) SaveRoomRemote(ctx context.Context, r core.RoomRemote) error {
	_, err := s.writer.ExecContext(ctx, `INSERT INTO network_room_remote (`+roomRemoteColumns+`) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(host_hub, room_id, handle) DO UPDATE SET host_name=excluded.host_name, room_name=excluded.room_name,
		description=excluded.description, card_id=excluded.card_id, agent_address=excluded.agent_address, agent_name=excluded.agent_name,
		inviter_name=excluded.inviter_name, inviter_card=excluded.inviter_card, role=excluded.role, grant_mode=excluded.grant_mode,
		state=excluded.state, updated_at=excluded.updated_at`,
		r.ID, r.HostHub, r.HostName, r.RoomID, r.RoomName, r.Description, r.CardID, r.Handle, r.AgentAddress, r.AgentName,
		r.InviterName, r.InviterCard, r.Role, r.Grant, r.State, roomMillis(r.CreatedAt), roomMillis(r.UpdatedAt))
	return err
}

// GetRoomRemote returns one membership by id, or (nil, nil).
func (s *Store) GetRoomRemote(ctx context.Context, id string) (*core.RoomRemote, error) {
	return s.oneRoomRemote(ctx, `SELECT `+roomRemoteColumns+` FROM network_room_remote WHERE id=?`, id)
}

// FindRoomRemote returns the membership of a card in a room of a host hub,
// or (nil, nil).
func (s *Store) FindRoomRemote(ctx context.Context, hostHub, roomID, handle string) (*core.RoomRemote, error) {
	return s.oneRoomRemote(ctx, `SELECT `+roomRemoteColumns+` FROM network_room_remote WHERE host_hub=? AND room_id=? AND handle=?`,
		hostHub, roomID, handle)
}

func (s *Store) oneRoomRemote(ctx context.Context, query string, args ...any) (*core.RoomRemote, error) {
	r, err := scanRoomRemote(s.db.QueryRowContext(ctx, query, args...))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &r, nil
}

// ListRoomRemotes returns every invitation and membership, newest first.
func (s *Store) ListRoomRemotes(ctx context.Context) ([]core.RoomRemote, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+roomRemoteColumns+` FROM network_room_remote ORDER BY updated_at DESC, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []core.RoomRemote{}
	for rows.Next() {
		r, err := scanRoomRemote(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// SetRoomRemoteState changes a membership's state and grant.
func (s *Store) SetRoomRemoteState(ctx context.Context, id, state, grant string, at time.Time) error {
	_, err := s.writer.ExecContext(ctx, `UPDATE network_room_remote SET state=?, grant_mode=?, updated_at=? WHERE id=?`,
		state, grant, roomMillis(at), id)
	return err
}

const roomRemoteTurnColumns = `turn_id, remote_id, request_id, cause_name, text, received_at, delivered_at, reply, replied_at, stopped_at`

func scanRoomRemoteTurn(row interface{ Scan(...any) error }) (core.RoomRemoteTurn, error) {
	var t core.RoomRemoteTurn
	var received, delivered, replied, stopped int64
	if err := row.Scan(&t.TurnID, &t.RemoteID, &t.RequestID, &t.CauseName, &t.Text, &received, &delivered, &t.Reply, &replied, &stopped); err != nil {
		return core.RoomRemoteTurn{}, err
	}
	t.ReceivedAt, t.DeliveredAt, t.RepliedAt, t.StoppedAt = roomTime(received), roomTimePtr(delivered), roomTimePtr(replied), roomTimePtr(stopped)
	return t, nil
}

// SaveRoomRemoteTurn stores a turn the first time it arrives; a copy that
// arrives again changes nothing.
func (s *Store) SaveRoomRemoteTurn(ctx context.Context, t core.RoomRemoteTurn) error {
	_, err := s.writer.ExecContext(ctx, `INSERT INTO network_room_remote_turns (`+roomRemoteTurnColumns+`) VALUES (?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(turn_id) DO NOTHING`,
		t.TurnID, t.RemoteID, t.RequestID, t.CauseName, t.Text, roomMillis(t.ReceivedAt), roomMillisPtr(t.DeliveredAt), t.Reply,
		roomMillisPtr(t.RepliedAt), roomMillisPtr(t.StoppedAt))
	return err
}

// GetRoomRemoteTurn returns one turn, or (nil, nil).
func (s *Store) GetRoomRemoteTurn(ctx context.Context, turnID string) (*core.RoomRemoteTurn, error) {
	t, err := scanRoomRemoteTurn(s.db.QueryRowContext(ctx, `SELECT `+roomRemoteTurnColumns+` FROM network_room_remote_turns WHERE turn_id=?`, turnID))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &t, nil
}

// ListRoomRemoteTurns returns a membership's latest turns, newest first.
func (s *Store) ListRoomRemoteTurns(ctx context.Context, remoteID string, limit int) ([]core.RoomRemoteTurn, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+roomRemoteTurnColumns+` FROM network_room_remote_turns WHERE remote_id=?
		ORDER BY received_at DESC, turn_id DESC LIMIT ?`, remoteID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []core.RoomRemoteTurn{}
	for rows.Next() {
		t, err := scanRoomRemoteTurn(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// MarkRoomRemoteTurnDelivered records that the agent was handed a turn.
func (s *Store) MarkRoomRemoteTurnDelivered(ctx context.Context, turnID string, at time.Time) error {
	_, err := s.writer.ExecContext(ctx, `UPDATE network_room_remote_turns SET delivered_at=? WHERE turn_id=? AND delivered_at=0`, roomMillis(at), turnID)
	return err
}

// MarkRoomRemoteTurnReplied records what the agent answered.
func (s *Store) MarkRoomRemoteTurnReplied(ctx context.Context, turnID, reply string, at time.Time) error {
	_, err := s.writer.ExecContext(ctx, `UPDATE network_room_remote_turns SET reply=?, replied_at=? WHERE turn_id=?`, reply, roomMillis(at), turnID)
	return err
}

// StopRoomRemoteTurns marks the turns of a stopped request.
func (s *Store) StopRoomRemoteTurns(ctx context.Context, remoteID, requestID string, at time.Time) error {
	_, err := s.writer.ExecContext(ctx, `UPDATE network_room_remote_turns SET stopped_at=? WHERE remote_id=? AND request_id=? AND stopped_at=0`,
		roomMillis(at), remoteID, requestID)
	return err
}
