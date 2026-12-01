package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"time"

	"github.com/wangning19940904/AgentMux/core"
)

// Rooms of the Agent Network (docs/architecture/agent-rooms.md): rooms,
// their members, the posts in the order the hub gave them, the requests
// people made, the agent turns those caused, and the decision log.
//
// Times here are Unix milliseconds, because the budget and the dispatcher
// compare them; 0 is "not set".

// networkRoomsSchema runs on both stores: migration 60 on PostgreSQL and
// migrateNetworkRoomsSQLite on SQLite.
const networkRoomsSchema = `
CREATE TABLE IF NOT EXISTS network_rooms (
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL,
	description TEXT NOT NULL DEFAULT '',
	reply_mode TEXT NOT NULL,
	default_member TEXT NOT NULL DEFAULT '',
	request_turns INTEGER NOT NULL,
	hourly_turns INTEGER NOT NULL,
	share_history INTEGER NOT NULL DEFAULT 0,
	created_by TEXT NOT NULL,
	owner_key TEXT NOT NULL DEFAULT '',
	last_seq BIGINT NOT NULL DEFAULT 0,
	paused_at BIGINT NOT NULL DEFAULT 0,
	pause_reason TEXT NOT NULL DEFAULT '',
	budget_from BIGINT NOT NULL DEFAULT 0,
	created_at BIGINT NOT NULL,
	updated_at BIGINT NOT NULL
);
CREATE TABLE IF NOT EXISTS network_room_members (
	id TEXT PRIMARY KEY,
	room_id TEXT NOT NULL,
	kind TEXT NOT NULL,
	address TEXT NOT NULL,
	card_id TEXT NOT NULL DEFAULT '',
	handle TEXT NOT NULL,
	name TEXT NOT NULL,
	description TEXT NOT NULL DEFAULT '',
	owner_key TEXT NOT NULL DEFAULT '',
	owner_name TEXT NOT NULL DEFAULT '',
	role TEXT NOT NULL DEFAULT '',
	grant_mode TEXT NOT NULL DEFAULT '',
	state TEXT NOT NULL,
	joined_seq BIGINT NOT NULL DEFAULT 0,
	seen_seq BIGINT NOT NULL DEFAULT 0,
	added_by TEXT NOT NULL DEFAULT '',
	joined_at BIGINT NOT NULL,
	left_at BIGINT NOT NULL DEFAULT 0,
	UNIQUE (room_id, address)
);
CREATE INDEX IF NOT EXISTS idx_network_room_members_address ON network_room_members(address);
CREATE TABLE IF NOT EXISTS network_room_posts (
	room_id TEXT NOT NULL,
	seq BIGINT NOT NULL,
	id TEXT NOT NULL UNIQUE,
	kind TEXT NOT NULL,
	author TEXT NOT NULL DEFAULT '',
	author_address TEXT NOT NULL DEFAULT '',
	author_name TEXT NOT NULL DEFAULT '',
	text TEXT NOT NULL,
	request_id TEXT NOT NULL DEFAULT '',
	turn_id TEXT NOT NULL DEFAULT '',
	mentions TEXT NOT NULL DEFAULT '',
	woke TEXT NOT NULL DEFAULT '',
	ignored TEXT NOT NULL DEFAULT '',
	created_at BIGINT NOT NULL,
	PRIMARY KEY (room_id, seq)
);
CREATE INDEX IF NOT EXISTS idx_network_room_posts_turn ON network_room_posts(turn_id);
CREATE TABLE IF NOT EXISTS network_room_requests (
	id TEXT PRIMARY KEY,
	room_id TEXT NOT NULL,
	seq BIGINT NOT NULL,
	by_address TEXT NOT NULL,
	by_name TEXT NOT NULL DEFAULT '',
	turns INTEGER NOT NULL DEFAULT 0,
	stopped_at BIGINT NOT NULL DEFAULT 0,
	stopped_by TEXT NOT NULL DEFAULT '',
	ended_reason TEXT NOT NULL DEFAULT '',
	created_at BIGINT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_network_room_requests_room ON network_room_requests(room_id, created_at);
CREATE TABLE IF NOT EXISTS network_room_turns (
	id TEXT PRIMARY KEY,
	room_id TEXT NOT NULL,
	request_id TEXT NOT NULL,
	member_id TEXT NOT NULL,
	reason TEXT NOT NULL,
	cause_seq BIGINT NOT NULL,
	cause_address TEXT NOT NULL DEFAULT '',
	state TEXT NOT NULL,
	through_seq BIGINT NOT NULL DEFAULT 0,
	attempts INTEGER NOT NULL DEFAULT 0,
	error TEXT NOT NULL DEFAULT '',
	created_at BIGINT NOT NULL,
	delivered_at BIGINT NOT NULL DEFAULT 0,
	finished_at BIGINT NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_network_room_turns_state ON network_room_turns(state, created_at);
CREATE INDEX IF NOT EXISTS idx_network_room_turns_room ON network_room_turns(room_id, created_at);
CREATE INDEX IF NOT EXISTS idx_network_room_turns_member ON network_room_turns(member_id, state);
CREATE TABLE IF NOT EXISTS network_room_decisions (
	id TEXT PRIMARY KEY,
	room_id TEXT NOT NULL,
	seq BIGINT NOT NULL DEFAULT 0,
	text TEXT NOT NULL,
	by_address TEXT NOT NULL,
	by_name TEXT NOT NULL DEFAULT '',
	proposed INTEGER NOT NULL DEFAULT 0,
	created_at BIGINT NOT NULL,
	digested_at BIGINT NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_network_room_decisions_room ON network_room_decisions(room_id, created_at);
`

// networkRoomsPostgresMigration is migration 60.
const networkRoomsPostgresMigration = networkRoomsSchema

// migrateNetworkRoomsSQLite is the SQLite side of migration 60.
func (s *Store) migrateNetworkRoomsSQLite() error {
	_, err := s.writer.Exec(networkRoomsSchema)
	return err
}

func roomMillis(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.UTC().UnixMilli()
}

func roomMillisPtr(t *time.Time) int64 {
	if t == nil {
		return 0
	}
	return roomMillis(*t)
}

func roomTime(ms int64) time.Time {
	if ms == 0 {
		return time.Time{}
	}
	return time.UnixMilli(ms).UTC()
}

func roomTimePtr(ms int64) *time.Time {
	if ms == 0 {
		return nil
	}
	t := time.UnixMilli(ms).UTC()
	return &t
}

func roomBool(v bool) int {
	if v {
		return 1
	}
	return 0
}

func roomJSON(v any) string {
	data, err := json.Marshal(v)
	if err != nil || string(data) == "null" || string(data) == "[]" {
		return ""
	}
	return string(data)
}

// ---- rooms ----

const roomColumns = `id, name, description, reply_mode, default_member, request_turns, hourly_turns, share_history,
	created_by, owner_key, last_seq, paused_at, pause_reason, budget_from, created_at, updated_at`

func scanRoom(row interface{ Scan(...any) error }) (core.Room, error) {
	var room core.Room
	var share int
	var paused, budget, created, updated int64
	if err := row.Scan(&room.ID, &room.Name, &room.Description, &room.ReplyMode, &room.DefaultMember, &room.RequestTurns, &room.HourlyTurns, &share,
		&room.CreatedBy, &room.OwnerKey, &room.LastSeq, &paused, &room.PauseReason, &budget, &created, &updated); err != nil {
		return core.Room{}, err
	}
	room.ShareHistory = share != 0
	room.PausedAt, room.BudgetFrom = roomTimePtr(paused), roomTimePtr(budget)
	room.CreatedAt, room.UpdatedAt = roomTime(created), roomTime(updated)
	return room, nil
}

// CreateRoom stores a new room with its first member, the person who made it.
func (s *Store) CreateRoom(ctx context.Context, room core.Room, creator core.RoomMember) error {
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `INSERT INTO network_rooms (`+roomColumns+`) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		room.ID, room.Name, room.Description, room.ReplyMode, room.DefaultMember, room.RequestTurns, room.HourlyTurns, roomBool(room.ShareHistory),
		room.CreatedBy, room.OwnerKey, room.LastSeq, roomMillisPtr(room.PausedAt), room.PauseReason, roomMillisPtr(room.BudgetFrom),
		roomMillis(room.CreatedAt), roomMillis(room.UpdatedAt)); err != nil {
		return err
	}
	if err := insertRoomMember(ctx, tx, creator); err != nil {
		return err
	}
	return tx.Commit()
}

// GetRoom returns one room or (nil, nil).
func (s *Store) GetRoom(ctx context.Context, id string) (*core.Room, error) {
	room, err := scanRoom(s.db.QueryRowContext(ctx, `SELECT `+roomColumns+` FROM network_rooms WHERE id=?`, id))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &room, nil
}

// ListRooms returns every room, the one that moved last first.
func (s *Store) ListRooms(ctx context.Context) ([]core.Room, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+roomColumns+` FROM network_rooms ORDER BY updated_at DESC, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []core.Room{}
	for rows.Next() {
		room, err := scanRoom(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, room)
	}
	return out, rows.Err()
}

// UpdateRoom stores a room's settings.
func (s *Store) UpdateRoom(ctx context.Context, room core.Room) error {
	_, err := s.writer.ExecContext(ctx, `UPDATE network_rooms SET name=?, description=?, reply_mode=?, default_member=?, request_turns=?,
		hourly_turns=?, share_history=?, updated_at=? WHERE id=?`,
		room.Name, room.Description, room.ReplyMode, room.DefaultMember, room.RequestTurns, room.HourlyTurns, roomBool(room.ShareHistory),
		roomMillis(room.UpdatedAt), room.ID)
	return err
}

// PauseRoom pauses a room. It reports true only for the call that paused
// it, so its owners are told once.
func (s *Store) PauseRoom(ctx context.Context, id, reason string, at time.Time) (bool, error) {
	result, err := s.writer.ExecContext(ctx, `UPDATE network_rooms SET paused_at=?, pause_reason=? WHERE id=? AND paused_at=0`,
		roomMillis(at), reason, id)
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	return n > 0, err
}

// ExtendRoom lifts a room's pause and starts a fresh hour of its budget.
func (s *Store) ExtendRoom(ctx context.Context, id string, at time.Time) error {
	_, err := s.writer.ExecContext(ctx, `UPDATE network_rooms SET paused_at=0, pause_reason='', budget_from=?, updated_at=? WHERE id=?`,
		roomMillis(at), roomMillis(at), id)
	return err
}

// ---- members ----

const roomMemberColumns = `id, room_id, kind, address, card_id, handle, name, description, owner_key, owner_name, role, grant_mode,
	state, joined_seq, seen_seq, added_by, joined_at, left_at`

type roomExecer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

func insertRoomMember(ctx context.Context, db roomExecer, m core.RoomMember) error {
	_, err := db.ExecContext(ctx, `INSERT INTO network_room_members (`+roomMemberColumns+`) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(room_id, address) DO UPDATE SET id=excluded.id, kind=excluded.kind, card_id=excluded.card_id, handle=excluded.handle,
		name=excluded.name, description=excluded.description, owner_key=excluded.owner_key, owner_name=excluded.owner_name, role=excluded.role,
		grant_mode=excluded.grant_mode, state=excluded.state, joined_seq=excluded.joined_seq, seen_seq=excluded.seen_seq,
		added_by=excluded.added_by, joined_at=excluded.joined_at, left_at=excluded.left_at`,
		m.ID, m.RoomID, m.Kind, m.Address, m.CardID, m.Handle, m.Name, m.Description, m.OwnerKey, m.OwnerName, m.Role, m.Grant,
		m.State, m.JoinedSeq, m.SeenSeq, m.AddedBy, roomMillis(m.JoinedAt), roomMillisPtr(m.LeftAt))
	return err
}

func scanRoomMember(row interface{ Scan(...any) error }) (core.RoomMember, error) {
	var m core.RoomMember
	var joined, left int64
	if err := row.Scan(&m.ID, &m.RoomID, &m.Kind, &m.Address, &m.CardID, &m.Handle, &m.Name, &m.Description, &m.OwnerKey, &m.OwnerName,
		&m.Role, &m.Grant, &m.State, &m.JoinedSeq, &m.SeenSeq, &m.AddedBy, &joined, &left); err != nil {
		return core.RoomMember{}, err
	}
	m.JoinedAt, m.LeftAt = roomTime(joined), roomTimePtr(left)
	return m, nil
}

// AddRoomMember stores a member. A party that left and is added again keeps
// its row, with the new values.
func (s *Store) AddRoomMember(ctx context.Context, member core.RoomMember) error {
	return insertRoomMember(ctx, s.writer, member)
}

// UpdateRoomMember stores a member's role, grant, handle and state.
func (s *Store) UpdateRoomMember(ctx context.Context, m core.RoomMember) error {
	_, err := s.writer.ExecContext(ctx, `UPDATE network_room_members SET handle=?, name=?, description=?, role=?, grant_mode=?, state=?, left_at=?
		WHERE id=?`, m.Handle, m.Name, m.Description, m.Role, m.Grant, m.State, roomMillisPtr(m.LeftAt), m.ID)
	return err
}

// ListRoomMembers returns a room's members, departed ones included, in the
// order they joined.
func (s *Store) ListRoomMembers(ctx context.Context, roomID string) ([]core.RoomMember, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+roomMemberColumns+` FROM network_room_members WHERE room_id=? ORDER BY joined_at, id`, roomID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []core.RoomMember{}
	for rows.Next() {
		m, err := scanRoomMember(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// SetRoomMemberSeen moves an agent's read position forward, never back.
func (s *Store) SetRoomMemberSeen(ctx context.Context, memberID string, seq int64) error {
	_, err := s.writer.ExecContext(ctx, `UPDATE network_room_members SET seen_seq=? WHERE id=? AND seen_seq<?`, seq, memberID, seq)
	return err
}

// ---- posts, requests and turns ----

const roomPostColumns = `room_id, seq, id, kind, author, author_address, author_name, text, request_id, turn_id, mentions, woke, ignored, created_at`

func scanRoomPost(row interface{ Scan(...any) error }) (core.RoomPost, error) {
	var p core.RoomPost
	var mentions, woke, ignored string
	var created int64
	if err := row.Scan(&p.RoomID, &p.Seq, &p.ID, &p.Kind, &p.Author, &p.AuthorAddress, &p.AuthorName, &p.Text, &p.RequestID, &p.TurnID,
		&mentions, &woke, &ignored, &created); err != nil {
		return core.RoomPost{}, err
	}
	if mentions != "" {
		_ = json.Unmarshal([]byte(mentions), &p.Mentions)
	}
	if woke != "" {
		_ = json.Unmarshal([]byte(woke), &p.Woke)
	}
	if ignored != "" {
		_ = json.Unmarshal([]byte(ignored), &p.Ignored)
	}
	p.CreatedAt = roomTime(created)
	return p, nil
}

// AppendRoomPost gives a post the room's next sequence number and stores it
// with what it causes, in one transaction: a new request when request is
// set, and the turns it wakes. A member that already has a pending turn
// gets no second one, because that turn will carry this post too. The
// request named by the turns counts each turn stored. It returns the post
// as stored and the turns that were stored.
func (s *Store) AppendRoomPost(ctx context.Context, post core.RoomPost, request *core.RoomRequest, turns []core.RoomTurn) (core.RoomPost, []core.RoomTurn, error) {
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return post, nil, err
	}
	defer func() { _ = tx.Rollback() }()
	at := roomMillis(post.CreatedAt)
	if err := tx.QueryRowContext(ctx, `UPDATE network_rooms SET last_seq=last_seq+1, updated_at=? WHERE id=? RETURNING last_seq`,
		at, post.RoomID).Scan(&post.Seq); err != nil {
		return post, nil, err
	}
	if request != nil {
		request.Seq = post.Seq
		if _, err := tx.ExecContext(ctx, `INSERT INTO network_room_requests (id, room_id, seq, by_address, by_name, turns, created_at)
			VALUES (?,?,?,?,?,0,?)`, request.ID, request.RoomID, request.Seq, request.ByAddress, request.ByName, roomMillis(request.CreatedAt)); err != nil {
			return post, nil, err
		}
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO network_room_posts (`+roomPostColumns+`) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		post.RoomID, post.Seq, post.ID, post.Kind, post.Author, post.AuthorAddress, post.AuthorName, post.Text, post.RequestID, post.TurnID,
		roomJSON(post.Mentions), roomJSON(post.Woke), roomJSON(post.Ignored), at); err != nil {
		return post, nil, err
	}
	stored := []core.RoomTurn{}
	for _, turn := range turns {
		turn.CauseSeq = post.Seq
		var pending int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM network_room_turns WHERE member_id=? AND state=?`,
			turn.MemberID, core.RoomTurnPending).Scan(&pending); err != nil {
			return post, nil, err
		}
		if pending > 0 {
			continue
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO network_room_turns (id, room_id, request_id, member_id, reason, cause_seq, cause_address, state, created_at)
			VALUES (?,?,?,?,?,?,?,?,?)`,
			turn.ID, turn.RoomID, turn.RequestID, turn.MemberID, turn.Reason, turn.CauseSeq, turn.CauseAddress, core.RoomTurnPending,
			roomMillis(turn.CreatedAt)); err != nil {
			return post, nil, err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE network_room_requests SET turns=turns+1 WHERE id=?`, turn.RequestID); err != nil {
			return post, nil, err
		}
		turn.State = core.RoomTurnPending
		stored = append(stored, turn)
	}
	if err := tx.Commit(); err != nil {
		return post, nil, err
	}
	return post, stored, nil
}

// ListRoomPosts returns a room's posts after one sequence number, oldest
// first. through 0 means no upper bound; limit 0 means no limit.
func (s *Store) ListRoomPosts(ctx context.Context, roomID string, after, through int64, limit int) ([]core.RoomPost, error) {
	query := `SELECT ` + roomPostColumns + ` FROM network_room_posts WHERE room_id=? AND seq>?`
	args := []any{roomID, after}
	if through > 0 {
		query += ` AND seq<=?`
		args = append(args, through)
	}
	query += ` ORDER BY seq`
	if limit > 0 {
		query += ` LIMIT ?`
		args = append(args, limit)
	}
	return s.roomPosts(ctx, query, args...)
}

// LatestRoomPosts returns a room's last posts, oldest first.
func (s *Store) LatestRoomPosts(ctx context.Context, roomID string, after int64, limit int) ([]core.RoomPost, error) {
	posts, err := s.roomPosts(ctx, `SELECT `+roomPostColumns+` FROM network_room_posts WHERE room_id=? AND seq>? ORDER BY seq DESC LIMIT ?`,
		roomID, after, limit)
	if err != nil {
		return nil, err
	}
	for i, j := 0, len(posts)-1; i < j; i, j = i+1, j-1 {
		posts[i], posts[j] = posts[j], posts[i]
	}
	return posts, nil
}

// RoomTurnPosted reports whether a turn already posted this text, so a
// retried reply posts once.
func (s *Store) RoomTurnPosted(ctx context.Context, turnID, text string) (bool, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM network_room_posts WHERE turn_id=? AND text=?`, turnID, text).Scan(&n)
	return n > 0, err
}

func (s *Store) roomPosts(ctx context.Context, query string, args ...any) ([]core.RoomPost, error) {
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []core.RoomPost{}
	for rows.Next() {
		p, err := scanRoomPost(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

const roomRequestColumns = `id, room_id, seq, by_address, by_name, turns, stopped_at, stopped_by, ended_reason, created_at`

func scanRoomRequest(row interface{ Scan(...any) error }) (core.RoomRequest, error) {
	var r core.RoomRequest
	var stopped, created int64
	if err := row.Scan(&r.ID, &r.RoomID, &r.Seq, &r.ByAddress, &r.ByName, &r.Turns, &stopped, &r.StoppedBy, &r.EndedReason, &created); err != nil {
		return core.RoomRequest{}, err
	}
	r.StoppedAt, r.CreatedAt = roomTimePtr(stopped), roomTime(created)
	return r, nil
}

// GetRoomRequest returns one request or (nil, nil).
func (s *Store) GetRoomRequest(ctx context.Context, id string) (*core.RoomRequest, error) {
	r, err := scanRoomRequest(s.db.QueryRowContext(ctx, `SELECT `+roomRequestColumns+` FROM network_room_requests WHERE id=?`, id))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &r, nil
}

// ListRoomRequests returns a room's requests since a time, newest first.
func (s *Store) ListRoomRequests(ctx context.Context, roomID string, since time.Time) ([]core.RoomRequest, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+roomRequestColumns+` FROM network_room_requests WHERE room_id=? AND created_at>=?
		ORDER BY created_at DESC, id`, roomID, roomMillis(since))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []core.RoomRequest{}
	for rows.Next() {
		r, err := scanRoomRequest(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// EndRoomRequest records why a request ended. It reports true only for the
// call that ended it.
func (s *Store) EndRoomRequest(ctx context.Context, id, reason, by string, at time.Time) (bool, error) {
	stopped := int64(0)
	if reason == core.RoomRequestStopped {
		stopped = roomMillis(at)
	}
	result, err := s.writer.ExecContext(ctx, `UPDATE network_room_requests SET ended_reason=?, stopped_at=?, stopped_by=?
		WHERE id=? AND ended_reason=''`, reason, stopped, by, id)
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	return n > 0, err
}

const roomTurnColumns = `id, room_id, request_id, member_id, reason, cause_seq, cause_address, state, through_seq, attempts, error,
	created_at, delivered_at, finished_at`

func scanRoomTurn(row interface{ Scan(...any) error }) (core.RoomTurn, error) {
	var t core.RoomTurn
	var created, delivered, finished int64
	if err := row.Scan(&t.ID, &t.RoomID, &t.RequestID, &t.MemberID, &t.Reason, &t.CauseSeq, &t.CauseAddress, &t.State, &t.ThroughSeq,
		&t.Attempts, &t.Error, &created, &delivered, &finished); err != nil {
		return core.RoomTurn{}, err
	}
	t.CreatedAt, t.DeliveredAt, t.FinishedAt = roomTime(created), roomTimePtr(delivered), roomTimePtr(finished)
	return t, nil
}

// GetRoomTurn returns one turn or (nil, nil).
func (s *Store) GetRoomTurn(ctx context.Context, id string) (*core.RoomTurn, error) {
	t, err := scanRoomTurn(s.db.QueryRowContext(ctx, `SELECT `+roomTurnColumns+` FROM network_room_turns WHERE id=?`, id))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &t, nil
}

// ListPendingRoomTurns returns the turns waiting for delivery, oldest first.
func (s *Store) ListPendingRoomTurns(ctx context.Context, limit int) ([]core.RoomTurn, error) {
	return s.roomTurns(ctx, `SELECT `+roomTurnColumns+` FROM network_room_turns WHERE state=? ORDER BY created_at, id LIMIT ?`,
		core.RoomTurnPending, limit)
}

// ListRoomTurns returns a room's latest turns, newest first.
func (s *Store) ListRoomTurns(ctx context.Context, roomID string, limit int) ([]core.RoomTurn, error) {
	return s.roomTurns(ctx, `SELECT `+roomTurnColumns+` FROM network_room_turns WHERE room_id=? ORDER BY created_at DESC, id LIMIT ?`,
		roomID, limit)
}

func (s *Store) roomTurns(ctx context.Context, query string, args ...any) ([]core.RoomTurn, error) {
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []core.RoomTurn{}
	for rows.Next() {
		t, err := scanRoomTurn(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// UpdateRoomTurn stores a turn's state and delivery. from is the state the
// turn must still be in; it reports whether the turn was updated.
func (s *Store) UpdateRoomTurn(ctx context.Context, turn core.RoomTurn, from ...string) (bool, error) {
	query := `UPDATE network_room_turns SET state=?, through_seq=?, attempts=?, error=?, delivered_at=?, finished_at=? WHERE id=?`
	args := []any{turn.State, turn.ThroughSeq, turn.Attempts, turn.Error, roomMillisPtr(turn.DeliveredAt), roomMillisPtr(turn.FinishedAt), turn.ID}
	if len(from) > 0 {
		query += ` AND state IN (?` + strings.Repeat(",?", len(from)-1) + `)`
		for _, state := range from {
			args = append(args, state)
		}
	}
	result, err := s.writer.ExecContext(ctx, query, args...)
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	return n > 0, err
}

// CancelRoomTurns cancels pending turns of a room: of one request when
// requestID is set, of one member when memberID is set, of every live
// request otherwise. It returns how many it canceled.
func (s *Store) CancelRoomTurns(ctx context.Context, roomID, requestID, memberID string, at time.Time) (int, error) {
	query := `UPDATE network_room_turns SET state=?, finished_at=? WHERE room_id=? AND state=?`
	args := []any{core.RoomTurnCanceled, roomMillis(at), roomID, core.RoomTurnPending}
	if requestID != "" {
		query += ` AND request_id=?`
		args = append(args, requestID)
	}
	if memberID != "" {
		query += ` AND member_id=?`
		args = append(args, memberID)
	}
	result, err := s.writer.ExecContext(ctx, query, args...)
	if err != nil {
		return 0, err
	}
	n, err := result.RowsAffected()
	return int(n), err
}

// CountRoomTurnsDelivered counts a room's turns delivered since a time.
func (s *Store) CountRoomTurnsDelivered(ctx context.Context, roomID string, since time.Time) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM network_room_turns WHERE room_id=? AND delivered_at>=? AND delivered_at>0`,
		roomID, roomMillis(since)).Scan(&n)
	return n, err
}

// ---- decisions ----

const roomDecisionColumns = `id, room_id, seq, text, by_address, by_name, proposed, created_at, digested_at`

// AddRoomDecision stores an entry of a room's decision log.
func (s *Store) AddRoomDecision(ctx context.Context, d core.RoomDecision) error {
	_, err := s.writer.ExecContext(ctx, `INSERT INTO network_room_decisions (`+roomDecisionColumns+`) VALUES (?,?,?,?,?,?,?,?,?)`,
		d.ID, d.RoomID, d.Seq, d.Text, d.ByAddress, d.ByName, roomBool(d.Proposed), roomMillis(d.CreatedAt), roomMillisPtr(d.DigestedAt))
	return err
}

// ListRoomDecisions returns a room's decision log, oldest first; with
// undigested, only entries not yet in a digest, of every room.
func (s *Store) ListRoomDecisions(ctx context.Context, roomID string, undigested bool) ([]core.RoomDecision, error) {
	query := `SELECT ` + roomDecisionColumns + ` FROM network_room_decisions WHERE 1=1`
	args := []any{}
	if roomID != "" {
		query += ` AND room_id=?`
		args = append(args, roomID)
	}
	if undigested {
		query += ` AND digested_at=0`
	}
	rows, err := s.db.QueryContext(ctx, query+` ORDER BY created_at, id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []core.RoomDecision{}
	for rows.Next() {
		var d core.RoomDecision
		var proposed int
		var created, digested int64
		if err := rows.Scan(&d.ID, &d.RoomID, &d.Seq, &d.Text, &d.ByAddress, &d.ByName, &proposed, &created, &digested); err != nil {
			return nil, err
		}
		d.Proposed, d.CreatedAt, d.DigestedAt = proposed != 0, roomTime(created), roomTimePtr(digested)
		out = append(out, d)
	}
	return out, rows.Err()
}

// MarkRoomDecisionsDigested records that decisions went out in a digest.
func (s *Store) MarkRoomDecisionsDigested(ctx context.Context, ids []string, at time.Time) error {
	for _, id := range ids {
		if _, err := s.writer.ExecContext(ctx, `UPDATE network_room_decisions SET digested_at=? WHERE id=?`, roomMillis(at), id); err != nil {
			return err
		}
	}
	return nil
}
