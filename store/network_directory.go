package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

// Directories of the Agent Network (docs/architecture/agent-network.md §7).
// A server can play two parts, and this file keeps the tables of both:
//
//   - a directory: the hubs that joined it, the cards they published exactly
//     as signed, invites, reports, and the request ids it has seen, so a
//     replayed request does nothing. It keeps nothing about an agent beyond
//     its signed card.
//   - a hub: the directories it joined, with their keys pinned, and which of
//     its cards it published to each.
//
// Migration 52 on PostgreSQL, migrateNetworkDirectorySQLite on SQLite.

const networkDirectorySchema = `
CREATE TABLE IF NOT EXISTS directory_invites (
	id TEXT PRIMARY KEY,
	code_hash TEXT NOT NULL UNIQUE,
	note TEXT,
	created_at TEXT NOT NULL,
	expires_unix BIGINT,
	used_at TEXT,
	used_by TEXT
);
CREATE TABLE IF NOT EXISTS directory_hubs (
	hub_id TEXT PRIMARY KEY,
	name TEXT,
	endpoints TEXT NOT NULL,
	sign_key TEXT NOT NULL,
	box_key TEXT NOT NULL,
	invite_id TEXT,
	joined_at TEXT NOT NULL,
	updated_at TEXT NOT NULL,
	banned_at TEXT,
	ban_reason TEXT
);
CREATE TABLE IF NOT EXISTS directory_cards (
	hub_id TEXT NOT NULL,
	handle TEXT NOT NULL,
	version BIGINT NOT NULL,
	document TEXT NOT NULL,
	search_text TEXT NOT NULL,
	skill_text TEXT NOT NULL,
	published_at TEXT NOT NULL,
	updated_at TEXT NOT NULL,
	PRIMARY KEY (hub_id, handle)
);
CREATE TABLE IF NOT EXISTS directory_reports (
	id TEXT PRIMARY KEY,
	reporter_hub TEXT NOT NULL,
	hub_id TEXT NOT NULL,
	handle TEXT,
	reason TEXT NOT NULL,
	created_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_directory_reports_created ON directory_reports(created_at);
CREATE TABLE IF NOT EXISTS directory_requests (
	hub_id TEXT NOT NULL,
	request_id TEXT NOT NULL,
	seen_unix BIGINT NOT NULL,
	PRIMARY KEY (hub_id, request_id)
);
CREATE INDEX IF NOT EXISTS idx_directory_requests_seen ON directory_requests(seen_unix);
CREATE TABLE IF NOT EXISTS network_directories (
	id TEXT PRIMARY KEY,
	url TEXT NOT NULL,
	hub_id TEXT NOT NULL UNIQUE,
	name TEXT,
	endpoints TEXT NOT NULL,
	sign_key TEXT NOT NULL,
	box_key TEXT NOT NULL,
	joined_at TEXT NOT NULL,
	last_sync_at TEXT,
	last_error TEXT
);
CREATE TABLE IF NOT EXISTS network_directory_publications (
	directory_id TEXT NOT NULL,
	handle TEXT NOT NULL,
	card_id TEXT NOT NULL,
	version BIGINT NOT NULL,
	digest TEXT NOT NULL,
	published_at TEXT NOT NULL,
	PRIMARY KEY (directory_id, handle)
);
`

// networkDirectoryPostgresMigration is migration 52.
const networkDirectoryPostgresMigration = networkDirectorySchema

// migrateNetworkDirectorySQLite is the SQLite side of migration 52.
func (s *Store) migrateNetworkDirectorySQLite() error {
	_, err := s.writer.Exec(networkDirectorySchema)
	return err
}

// ErrInviteNotUsable means an invite code is unknown, used or expired.
var ErrInviteNotUsable = errors.New("the invite is unknown, used or expired")

// DirectoryInvite is an invite a directory's operator issued. Only the
// code's hash is kept; the code is shown once, when it is made.
type DirectoryInvite struct {
	ID        string     `json:"id"`
	Note      string     `json:"note,omitempty"`
	CreatedAt time.Time  `json:"created_at"`
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
	UsedAt    *time.Time `json:"used_at,omitempty"`
	UsedBy    string     `json:"used_by,omitempty"`
}

// DirectoryHub is a hub that joined this directory, with the keys it joined
// with. Those keys are pinned: the hub must present them from then on.
type DirectoryHub struct {
	HubID     string     `json:"hub_id"`
	Name      string     `json:"name,omitempty"`
	Endpoints []string   `json:"endpoints"`
	SignKey   string     `json:"sign_key"`
	BoxKey    string     `json:"box_key"`
	InviteID  string     `json:"invite_id,omitempty"`
	JoinedAt  time.Time  `json:"joined_at"`
	UpdatedAt time.Time  `json:"updated_at"`
	BannedAt  *time.Time `json:"banned_at,omitempty"`
	BanReason string     `json:"ban_reason,omitempty"`
	Cards     int        `json:"cards"`
}

// DirectoryCard is a card a hub published here: the document exactly as its
// hub signed it, and the lower-cased text search runs over.
type DirectoryCard struct {
	HubID       string          `json:"hub_id"`
	Handle      string          `json:"handle"`
	Version     int             `json:"version"`
	Document    json.RawMessage `json:"document"`
	SearchText  string          `json:"-"`
	SkillText   string          `json:"-"`
	PublishedAt time.Time       `json:"published_at"`
	UpdatedAt   time.Time       `json:"updated_at"`
}

// DirectoryReport is one hub's report about a card or a hub.
type DirectoryReport struct {
	ID          string    `json:"id"`
	ReporterHub string    `json:"reporter_hub"`
	HubID       string    `json:"hub_id"`
	Handle      string    `json:"handle,omitempty"`
	Reason      string    `json:"reason"`
	CreatedAt   time.Time `json:"created_at"`
}

// DirectorySearch narrows a search. Words must all appear in a card's name,
// description, skill names or tags; Skill must appear in a skill's id, name
// or tags. Every text is lower-case. After is the last card of the previous
// page.
type DirectorySearch struct {
	Words       []string
	Skill       string
	HubID       string
	Handle      string
	AfterHub    string
	AfterHandle string
	Limit       int
}

// JoinedDirectory is a directory this hub joined, with its keys pinned.
type JoinedDirectory struct {
	ID         string     `json:"id"`
	URL        string     `json:"url"`
	HubID      string     `json:"hub_id"`
	Name       string     `json:"name,omitempty"`
	Endpoints  []string   `json:"endpoints"`
	SignKey    string     `json:"sign_key"`
	BoxKey     string     `json:"box_key"`
	JoinedAt   time.Time  `json:"joined_at"`
	LastSyncAt *time.Time `json:"last_sync_at,omitempty"`
	LastError  string     `json:"last_error,omitempty"`
}

// DirectoryPublication records that this hub published one card to one
// directory, and what it published, so Sync sends only what changed.
type DirectoryPublication struct {
	DirectoryID string    `json:"directory_id"`
	Handle      string    `json:"handle"`
	CardID      string    `json:"card_id"`
	Version     int       `json:"version"`
	Digest      string    `json:"digest"`
	PublishedAt time.Time `json:"published_at"`
}

// --- The directory's side ---

// CreateDirectoryInvite keeps a new invite by the hash of its code.
func (s *Store) CreateDirectoryInvite(ctx context.Context, invite DirectoryInvite, codeHash string) error {
	var expires any
	if invite.ExpiresAt != nil {
		expires = invite.ExpiresAt.Unix()
	}
	_, err := s.writer.ExecContext(ctx, `INSERT INTO directory_invites (id,code_hash,note,created_at,expires_unix)
		VALUES (?,?,?,?,?)`, invite.ID, codeHash, nullableString(invite.Note), formatControlTime(invite.CreatedAt), expires)
	return err
}

// ListDirectoryInvites returns every invite, newest first.
func (s *Store) ListDirectoryInvites(ctx context.Context) ([]DirectoryInvite, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id,note,created_at,expires_unix,used_at,used_by
		FROM directory_invites ORDER BY created_at DESC, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	invites := []DirectoryInvite{}
	for rows.Next() {
		var invite DirectoryInvite
		var note, usedAt, usedBy sql.NullString
		var created string
		var expires sql.NullInt64
		if err := rows.Scan(&invite.ID, &note, &created, &expires, &usedAt, &usedBy); err != nil {
			return nil, err
		}
		invite.Note, invite.UsedBy = note.String, usedBy.String
		invite.CreatedAt, invite.UsedAt = parseControlTime(created), nullableTime(usedAt)
		if expires.Valid {
			at := time.Unix(expires.Int64, 0).UTC()
			invite.ExpiresAt = &at
		}
		invites = append(invites, invite)
	}
	return invites, rows.Err()
}

// DeleteDirectoryInvite withdraws an invite. It reports false when there was
// none.
func (s *Store) DeleteDirectoryInvite(ctx context.Context, id string) (bool, error) {
	result, err := s.writer.ExecContext(ctx, `DELETE FROM directory_invites WHERE id=?`, id)
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	return n > 0, err
}

// JoinDirectoryHub spends an invite and admits a hub, both or neither. It
// returns ErrInviteNotUsable when the code's invite is unknown, used or
// expired.
func (s *Store) JoinDirectoryHub(ctx context.Context, hub DirectoryHub, codeHash string, now time.Time) error {
	endpoints, err := json.Marshal(nonNilStrings(hub.Endpoints))
	if err != nil {
		return err
	}
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var inviteID string
	var expires sql.NullInt64
	err = tx.QueryRowContext(ctx, `SELECT id,expires_unix FROM directory_invites WHERE code_hash=? AND used_at IS NULL`,
		codeHash).Scan(&inviteID, &expires)
	if err == sql.ErrNoRows || (err == nil && expires.Valid && expires.Int64 <= now.Unix()) {
		return ErrInviteNotUsable
	}
	if err != nil {
		return err
	}
	stamp := formatControlTime(now)
	result, err := tx.ExecContext(ctx, `UPDATE directory_invites SET used_at=?, used_by=? WHERE id=? AND used_at IS NULL`,
		stamp, hub.HubID, inviteID)
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil || n == 0 {
		if err == nil {
			err = ErrInviteNotUsable
		}
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO directory_hubs
		(hub_id,name,endpoints,sign_key,box_key,invite_id,joined_at,updated_at) VALUES (?,?,?,?,?,?,?,?)`,
		hub.HubID, nullableString(hub.Name), string(endpoints), hub.SignKey, hub.BoxKey, inviteID, stamp, stamp); err != nil {
		return err
	}
	return tx.Commit()
}

// UpdateDirectoryHubProfile changes what a joined hub says about itself: its
// name and addresses. Its keys never change.
func (s *Store) UpdateDirectoryHubProfile(ctx context.Context, hubID, name string, endpoints []string, now time.Time) error {
	encoded, err := json.Marshal(nonNilStrings(endpoints))
	if err != nil {
		return err
	}
	_, err = s.writer.ExecContext(ctx, `UPDATE directory_hubs SET name=?, endpoints=?, updated_at=? WHERE hub_id=?`,
		nullableString(name), string(encoded), formatControlTime(now), hubID)
	return err
}

const directoryHubColumns = `h.hub_id,h.name,h.endpoints,h.sign_key,h.box_key,h.invite_id,h.joined_at,h.updated_at,h.banned_at,h.ban_reason,
	(SELECT COUNT(*) FROM directory_cards c WHERE c.hub_id=h.hub_id)`

// GetDirectoryHub returns a joined hub, or (nil, nil).
func (s *Store) GetDirectoryHub(ctx context.Context, hubID string) (*DirectoryHub, error) {
	hubs, err := s.queryDirectoryHubs(ctx, `SELECT `+directoryHubColumns+` FROM directory_hubs h WHERE h.hub_id=?`, hubID)
	if err != nil || len(hubs) == 0 {
		return nil, err
	}
	return &hubs[0], nil
}

// ListDirectoryHubs returns every joined hub, banned ones included.
func (s *Store) ListDirectoryHubs(ctx context.Context) ([]DirectoryHub, error) {
	return s.queryDirectoryHubs(ctx, `SELECT `+directoryHubColumns+` FROM directory_hubs h ORDER BY h.joined_at, h.hub_id`)
}

func (s *Store) queryDirectoryHubs(ctx context.Context, query string, args ...any) ([]DirectoryHub, error) {
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	hubs := []DirectoryHub{}
	for rows.Next() {
		var hub DirectoryHub
		var name, invite, banned, reason sql.NullString
		var endpoints, joined, updated string
		if err := rows.Scan(&hub.HubID, &name, &endpoints, &hub.SignKey, &hub.BoxKey, &invite, &joined, &updated,
			&banned, &reason, &hub.Cards); err != nil {
			return nil, err
		}
		hub.Name, hub.InviteID, hub.BanReason = name.String, invite.String, reason.String
		hub.Endpoints = decodeStrings(endpoints)
		hub.JoinedAt, hub.UpdatedAt, hub.BannedAt = parseControlTime(joined), parseControlTime(updated), nullableTime(banned)
		hubs = append(hubs, hub)
	}
	return hubs, rows.Err()
}

// SetDirectoryHubBan bans a hub (banned) or lifts its ban. It reports false
// when no such hub joined.
func (s *Store) SetDirectoryHubBan(ctx context.Context, hubID string, banned bool, reason string, now time.Time) (bool, error) {
	var at, why any
	if banned {
		at, why = formatControlTime(now), nullableString(reason)
	}
	result, err := s.writer.ExecContext(ctx, `UPDATE directory_hubs SET banned_at=?, ban_reason=? WHERE hub_id=?`, at, why, hubID)
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	return n > 0, err
}

// SeeDirectoryRequest records a signed request's id and reports false when
// that hub sent the id before. Ids older than forgetBefore are dropped: the
// clock check refuses those requests anyway.
func (s *Store) SeeDirectoryRequest(ctx context.Context, hubID, requestID string, now, forgetBefore time.Time) (bool, error) {
	if _, err := s.writer.ExecContext(ctx, `DELETE FROM directory_requests WHERE seen_unix < ?`, forgetBefore.Unix()); err != nil {
		return false, err
	}
	result, err := s.writer.ExecContext(ctx, `INSERT INTO directory_requests (hub_id,request_id,seen_unix) VALUES (?,?,?)
		ON CONFLICT(hub_id,request_id) DO NOTHING`, hubID, requestID, now.Unix())
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	return n > 0, err
}

// GetDirectoryCard returns a published card, or (nil, nil).
func (s *Store) GetDirectoryCard(ctx context.Context, hubID, handle string) (*DirectoryCard, error) {
	var card DirectoryCard
	var document, published, updated string
	err := s.db.QueryRowContext(ctx, `SELECT hub_id,handle,version,document,published_at,updated_at
		FROM directory_cards WHERE hub_id=? AND handle=?`, hubID, handle).
		Scan(&card.HubID, &card.Handle, &card.Version, &document, &published, &updated)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	card.Document = json.RawMessage(document)
	card.PublishedAt, card.UpdatedAt = parseControlTime(published), parseControlTime(updated)
	return &card, nil
}

// PutDirectoryCard publishes a card or replaces the one with its handle. The
// caller has checked that the version is not older than the stored one.
func (s *Store) PutDirectoryCard(ctx context.Context, card DirectoryCard) error {
	stamp := formatControlTime(card.UpdatedAt)
	_, err := s.writer.ExecContext(ctx, `INSERT INTO directory_cards
		(hub_id,handle,version,document,search_text,skill_text,published_at,updated_at) VALUES (?,?,?,?,?,?,?,?)
		ON CONFLICT(hub_id,handle) DO UPDATE SET version=excluded.version, document=excluded.document,
		search_text=excluded.search_text, skill_text=excluded.skill_text, updated_at=excluded.updated_at`,
		card.HubID, card.Handle, card.Version, string(card.Document), card.SearchText, card.SkillText, stamp, stamp)
	return err
}

// DeleteDirectoryCard removes a published card. It reports false when there
// was none.
func (s *Store) DeleteDirectoryCard(ctx context.Context, hubID, handle string) (bool, error) {
	result, err := s.writer.ExecContext(ctx, `DELETE FROM directory_cards WHERE hub_id=? AND handle=?`, hubID, handle)
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	return n > 0, err
}

// SearchDirectoryCards returns the cards of hubs that are not banned that
// match a search, ordered by hub id and handle.
func (s *Store) SearchDirectoryCards(ctx context.Context, search DirectorySearch) ([]DirectoryCard, error) {
	var where []string
	var args []any
	for _, word := range search.Words {
		where = append(where, `c.search_text LIKE ? ESCAPE '\'`)
		args = append(args, "%"+escapeLike(word)+"%")
	}
	if search.Skill != "" {
		where = append(where, `c.skill_text LIKE ? ESCAPE '\'`)
		args = append(args, "%"+escapeLike(search.Skill)+"%")
	}
	if search.HubID != "" {
		where = append(where, `c.hub_id=?`)
		args = append(args, search.HubID)
	}
	if search.Handle != "" {
		where = append(where, `c.handle=?`)
		args = append(args, search.Handle)
	}
	if search.AfterHub != "" {
		where = append(where, `(c.hub_id>? OR (c.hub_id=? AND c.handle>?))`)
		args = append(args, search.AfterHub, search.AfterHub, search.AfterHandle)
	}
	query := `SELECT c.hub_id,c.handle,c.version,c.document,c.published_at,c.updated_at
		FROM directory_cards c JOIN directory_hubs h ON h.hub_id=c.hub_id WHERE h.banned_at IS NULL`
	for _, clause := range where {
		query += ` AND ` + clause
	}
	limit := search.Limit
	if limit <= 0 {
		limit = 20
	}
	query += ` ORDER BY c.hub_id, c.handle LIMIT ?`
	args = append(args, limit)
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	cards := []DirectoryCard{}
	for rows.Next() {
		var card DirectoryCard
		var document, published, updated string
		if err := rows.Scan(&card.HubID, &card.Handle, &card.Version, &document, &published, &updated); err != nil {
			return nil, err
		}
		card.Document = json.RawMessage(document)
		card.PublishedAt, card.UpdatedAt = parseControlTime(published), parseControlTime(updated)
		cards = append(cards, card)
	}
	return cards, rows.Err()
}

func escapeLike(value string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(value)
}

// AddDirectoryReport keeps a report.
func (s *Store) AddDirectoryReport(ctx context.Context, report DirectoryReport) error {
	_, err := s.writer.ExecContext(ctx, `INSERT INTO directory_reports (id,reporter_hub,hub_id,handle,reason,created_at)
		VALUES (?,?,?,?,?,?)`, report.ID, report.ReporterHub, report.HubID, nullableString(report.Handle), report.Reason,
		formatControlTime(report.CreatedAt))
	return err
}

// ListDirectoryReports returns the newest reports first.
func (s *Store) ListDirectoryReports(ctx context.Context, limit int) ([]DirectoryReport, error) {
	if limit <= 0 {
		limit = 200
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id,reporter_hub,hub_id,handle,reason,created_at FROM directory_reports
		ORDER BY created_at DESC, id LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	reports := []DirectoryReport{}
	for rows.Next() {
		var report DirectoryReport
		var handle sql.NullString
		var created string
		if err := rows.Scan(&report.ID, &report.ReporterHub, &report.HubID, &handle, &report.Reason, &created); err != nil {
			return nil, err
		}
		report.Handle, report.CreatedAt = handle.String, parseControlTime(created)
		reports = append(reports, report)
	}
	return reports, rows.Err()
}

// --- The hub's side ---

// SaveJoinedDirectory keeps a directory this hub joined.
func (s *Store) SaveJoinedDirectory(ctx context.Context, directory JoinedDirectory) error {
	endpoints, err := json.Marshal(nonNilStrings(directory.Endpoints))
	if err != nil {
		return err
	}
	_, err = s.writer.ExecContext(ctx, `INSERT INTO network_directories (id,url,hub_id,name,endpoints,sign_key,box_key,joined_at)
		VALUES (?,?,?,?,?,?,?,?)`, directory.ID, directory.URL, directory.HubID, nullableString(directory.Name),
		string(endpoints), directory.SignKey, directory.BoxKey, formatControlTime(directory.JoinedAt))
	return err
}

const joinedDirectoryColumns = `id,url,hub_id,name,endpoints,sign_key,box_key,joined_at,last_sync_at,last_error`

// GetJoinedDirectory returns a joined directory by id, or (nil, nil).
func (s *Store) GetJoinedDirectory(ctx context.Context, id string) (*JoinedDirectory, error) {
	directories, err := s.queryJoinedDirectories(ctx, `SELECT `+joinedDirectoryColumns+` FROM network_directories WHERE id=?`, id)
	if err != nil || len(directories) == 0 {
		return nil, err
	}
	return &directories[0], nil
}

// GetJoinedDirectoryByHub returns a joined directory by its hub id, or
// (nil, nil).
func (s *Store) GetJoinedDirectoryByHub(ctx context.Context, hubID string) (*JoinedDirectory, error) {
	directories, err := s.queryJoinedDirectories(ctx, `SELECT `+joinedDirectoryColumns+` FROM network_directories WHERE hub_id=?`, hubID)
	if err != nil || len(directories) == 0 {
		return nil, err
	}
	return &directories[0], nil
}

// ListJoinedDirectories returns the directories this hub joined, oldest
// first.
func (s *Store) ListJoinedDirectories(ctx context.Context) ([]JoinedDirectory, error) {
	return s.queryJoinedDirectories(ctx, `SELECT `+joinedDirectoryColumns+` FROM network_directories ORDER BY joined_at, id`)
}

func (s *Store) queryJoinedDirectories(ctx context.Context, query string, args ...any) ([]JoinedDirectory, error) {
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	directories := []JoinedDirectory{}
	for rows.Next() {
		var directory JoinedDirectory
		var name, synced, lastError sql.NullString
		var endpoints, joined string
		if err := rows.Scan(&directory.ID, &directory.URL, &directory.HubID, &name, &endpoints, &directory.SignKey,
			&directory.BoxKey, &joined, &synced, &lastError); err != nil {
			return nil, err
		}
		directory.Name, directory.LastError = name.String, lastError.String
		directory.Endpoints = decodeStrings(endpoints)
		directory.JoinedAt, directory.LastSyncAt = parseControlTime(joined), nullableTime(synced)
		directories = append(directories, directory)
	}
	return directories, rows.Err()
}

// SetJoinedDirectorySync records how the last sync with a directory went.
func (s *Store) SetJoinedDirectorySync(ctx context.Context, id string, at time.Time, lastError string) error {
	_, err := s.writer.ExecContext(ctx, `UPDATE network_directories SET last_sync_at=?, last_error=? WHERE id=?`,
		formatControlTime(at), nullableString(lastError), id)
	return err
}

// DeleteJoinedDirectory forgets a directory and what was published to it.
func (s *Store) DeleteJoinedDirectory(ctx context.Context, id string) (bool, error) {
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM network_directory_publications WHERE directory_id=?`, id); err != nil {
		return false, err
	}
	result, err := tx.ExecContext(ctx, `DELETE FROM network_directories WHERE id=?`, id)
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return false, err
	}
	return n > 0, tx.Commit()
}

// ListDirectoryPublications returns what this hub published to a directory.
func (s *Store) ListDirectoryPublications(ctx context.Context, directoryID string) ([]DirectoryPublication, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT directory_id,handle,card_id,version,digest,published_at
		FROM network_directory_publications WHERE directory_id=? ORDER BY handle`, directoryID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	publications := []DirectoryPublication{}
	for rows.Next() {
		var publication DirectoryPublication
		var published string
		if err := rows.Scan(&publication.DirectoryID, &publication.Handle, &publication.CardID, &publication.Version,
			&publication.Digest, &published); err != nil {
			return nil, err
		}
		publication.PublishedAt = parseControlTime(published)
		publications = append(publications, publication)
	}
	return publications, rows.Err()
}

// SaveDirectoryPublication records that a card was published to a directory.
func (s *Store) SaveDirectoryPublication(ctx context.Context, publication DirectoryPublication) error {
	_, err := s.writer.ExecContext(ctx, `INSERT INTO network_directory_publications
		(directory_id,handle,card_id,version,digest,published_at) VALUES (?,?,?,?,?,?)
		ON CONFLICT(directory_id,handle) DO UPDATE SET card_id=excluded.card_id, version=excluded.version,
		digest=excluded.digest, published_at=excluded.published_at`,
		publication.DirectoryID, publication.Handle, publication.CardID, publication.Version, publication.Digest,
		formatControlTime(publication.PublishedAt))
	return err
}

// DeleteDirectoryPublication records that a card was withdrawn.
func (s *Store) DeleteDirectoryPublication(ctx context.Context, directoryID, handle string) error {
	_, err := s.writer.ExecContext(ctx, `DELETE FROM network_directory_publications WHERE directory_id=? AND handle=?`,
		directoryID, handle)
	return err
}

func decodeStrings(raw string) []string {
	var values []string
	if err := json.Unmarshal([]byte(raw), &values); err != nil || values == nil {
		return []string{}
	}
	return values
}
