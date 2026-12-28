// Package sqlite is the POC Store: one SQLite file on a volume, one writer
// (studio runs one replica, spec D12). Pure Go, no cgo.
package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
	_ "modernc.org/sqlite"

	"github.com/dana-team/studio/internal/ports"
	"github.com/dana-team/studio/internal/registry"
)

func init() {
	registry.Register("store", "sqlite", func(_ registry.Deps, opts yaml.Node) (ports.Store, error) {
		var o Options
		if err := opts.Decode(&o); err != nil {
			return nil, err
		}
		return Open(o)
	})
}

// Options configure the store.
type Options struct {
	Path string `yaml:"path"`
	// JournalMode is wal (default, local disk) or delete (NFS, where WAL is unsafe).
	JournalMode string `yaml:"journalMode"`
}

// Store implements ports.Store.
type Store struct{ db *sql.DB }

var _ ports.Store = (*Store)(nil)

// Open opens (creating if needed) and migrates the database at o.Path.
func Open(o Options) (*Store, error) {
	if o.Path == "" {
		return nil, errors.New("store: path is required")
	}
	mode := strings.ToUpper(o.JournalMode)
	if mode == "" {
		mode = "WAL"
	}
	if mode != "WAL" && mode != "DELETE" {
		return nil, fmt.Errorf("store: journalMode must be wal or delete, got %q", o.JournalMode)
	}
	q := url.Values{}
	q.Add("_pragma", "busy_timeout(10000)")
	q.Add("_pragma", "journal_mode("+mode+")")
	db, err := sql.Open("sqlite", "file:"+o.Path+"?"+q.Encode())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	s := &Store{db: db}
	if err := s.migrate(context.Background()); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("store: migrate: %w", err)
	}
	return s, nil
}

func (s *Store) migrate(ctx context.Context) error {
	if _, err := s.db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS schema_version (version INTEGER NOT NULL)`); err != nil {
		return err
	}
	var v int
	if err := s.db.QueryRowContext(ctx, `SELECT COALESCE(MAX(version), 0) FROM schema_version`).Scan(&v); err != nil {
		return err
	}
	for i := v; i < len(migrations); i++ {
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, migrations[i]); err != nil {
			_ = tx.Rollback()
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO schema_version VALUES (?)`, i+1); err != nil {
			_ = tx.Rollback()
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) Ping(ctx context.Context) error { return s.db.PingContext(ctx) }
func (s *Store) Close() error                   { return s.db.Close() }

func ts(t time.Time) string { return t.UTC().Format(time.RFC3339Nano) }

func parseTS(v string) time.Time {
	t, _ := time.Parse(time.RFC3339Nano, v)
	return t
}

func isUnique(err error) bool {
	return err != nil && strings.Contains(err.Error(), "UNIQUE constraint failed")
}

func notFound(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return ports.ErrNotFound
	}
	return err
}

// ── apps ──

func (s *Store) CreateApp(ctx context.Context, a ports.App) error {
	fns, _ := json.Marshal(nonNil(a.Functions))
	del, err := deletionJSON(a.Deletion)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO apps (`+appCols+`) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		a.ID, a.Cluster, a.Namespace, a.Name, a.CloneURL, a.WebURL, a.Template, a.TemplateVersion, a.CreatedBy, ts(a.CreatedAt), string(fns), del, a.DataID)
	if isUnique(err) {
		return ports.ErrExists
	}
	return err
}

const appCols = `id, cluster, namespace, name, clone_url, web_url, template, template_version, created_by, created_at, functions, deletion, data_id`

func scanApp(row interface{ Scan(...any) error }) (ports.App, error) {
	var a ports.App
	var created, fns, del string
	err := row.Scan(&a.ID, &a.Cluster, &a.Namespace, &a.Name, &a.CloneURL, &a.WebURL, &a.Template, &a.TemplateVersion, &a.CreatedBy, &created, &fns, &del, &a.DataID)
	if err != nil {
		return a, notFound(err)
	}
	a.CreatedAt = parseTS(created)
	_ = json.Unmarshal([]byte(fns), &a.Functions)
	if del != "" {
		a.Deletion = new(ports.AppDeletion)
		if err := json.Unmarshal([]byte(del), a.Deletion); err != nil {
			return a, fmt.Errorf("app %s: deletion: %w", a.ID, err)
		}
	}
	return a, nil
}

// deletionJSON is the deletion column, empty while the app is active.
func deletionJSON(d *ports.AppDeletion) (string, error) {
	if d == nil {
		return "", nil
	}
	b, err := json.Marshal(d)
	return string(b), err
}

func (s *Store) GetApp(ctx context.Context, id string) (ports.App, error) {
	return scanApp(s.db.QueryRowContext(ctx, `SELECT `+appCols+` FROM apps WHERE id = ?`, id))
}

func (s *Store) ListApps(ctx context.Context, cluster, namespace string) ([]ports.App, error) {
	return s.apps(ctx, `SELECT `+appCols+` FROM apps WHERE cluster = ? AND namespace = ? ORDER BY name`, cluster, namespace)
}

func (s *Store) AllApps(ctx context.Context) ([]ports.App, error) {
	return s.apps(ctx, `SELECT `+appCols+` FROM apps ORDER BY id`)
}

func (s *Store) apps(ctx context.Context, query string, args ...any) ([]ports.App, error) {
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []ports.App
	for rows.Next() {
		a, err := scanApp(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (s *Store) SetAppFunctions(ctx context.Context, id string, functions []string) error {
	fns, _ := json.Marshal(nonNil(functions))
	return s.exec1(ctx, `UPDATE apps SET functions = ? WHERE id = ?`, string(fns), id)
}

func (s *Store) SetAppDeletion(ctx context.Context, id string, d ports.AppDeletion) error {
	del, err := deletionJSON(&d)
	if err != nil {
		return err
	}
	return s.exec1(ctx, `UPDATE apps SET deletion = ? WHERE id = ?`, del, id)
}

// DeleteApp removes the app and everything studio kept about it, in one
// transaction.
func (s *Store) DeleteApp(ctx context.Context, id string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	res, err := tx.ExecContext(ctx, `DELETE FROM apps WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ports.ErrNotFound
	}
	sessions := `SELECT id FROM sessions WHERE app_id = ?`
	for _, q := range []string{
		`DELETE FROM rounds WHERE session_id IN (` + sessions + `)`,
		`DELETE FROM events WHERE session_id IN (` + sessions + `)`,
		`DELETE FROM overlay WHERE session_id IN (` + sessions + `)`,
		`DELETE FROM sessions WHERE app_id = ?`,
		`DELETE FROM publishes WHERE app_id = ?`,
		`DELETE FROM locks WHERE app_id = ?`,
	} {
		if _, err := tx.ExecContext(ctx, q, id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func nonNil(v []string) []string {
	if v == nil {
		return []string{}
	}
	return v
}

// exec1 runs a statement that must change exactly one row.
func (s *Store) exec1(ctx context.Context, query string, args ...any) error {
	res, err := s.db.ExecContext(ctx, query, args...)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ports.ErrNotFound
	}
	return nil
}

// ── sessions and locks ──

func (s *Store) CreateSession(ctx context.Context, x ports.Session) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO sessions VALUES (?,?,?,?,?,?,?,?,?)`,
		x.ID, x.AppID, x.Owner, x.Status, x.WorkspaceURL, x.WorkspaceToken, x.DraftHead, ts(x.CreatedAt), ts(x.LastSeen))
	if isUnique(err) {
		return ports.ErrExists
	}
	return err
}

const sessionCols = `id, app_id, owner, status, workspace_url, workspace_token, draft_head, created_at, last_seen`

func scanSession(row interface{ Scan(...any) error }) (ports.Session, error) {
	var x ports.Session
	var created, seen string
	if err := row.Scan(&x.ID, &x.AppID, &x.Owner, &x.Status, &x.WorkspaceURL, &x.WorkspaceToken, &x.DraftHead, &created, &seen); err != nil {
		return x, notFound(err)
	}
	x.CreatedAt, x.LastSeen = parseTS(created), parseTS(seen)
	return x, nil
}

func (s *Store) GetSession(ctx context.Context, id string) (ports.Session, error) {
	return scanSession(s.db.QueryRowContext(ctx, `SELECT `+sessionCols+` FROM sessions WHERE id = ?`, id))
}

// UpdateSession writes the session, but never makes an ended or failed
// session live again: a write from a stale copy gets ErrSessionEnded.
func (s *Store) UpdateSession(ctx context.Context, x ports.Session) error {
	terminal := x.Status == ports.SessionEnded || x.Status == ports.SessionFailed
	err := s.exec1(ctx, `UPDATE sessions SET status = ?, workspace_url = ?, workspace_token = ?, draft_head = ?, last_seen = ?
		WHERE id = ? AND (status NOT IN (?, ?) OR ?)`,
		x.Status, x.WorkspaceURL, x.WorkspaceToken, x.DraftHead, ts(x.LastSeen), x.ID, ports.SessionEnded, ports.SessionFailed, terminal)
	if errors.Is(err, ports.ErrNotFound) {
		if _, gerr := s.GetSession(ctx, x.ID); gerr == nil {
			return ports.ErrSessionEnded
		}
	}
	return err
}

func (s *Store) ActiveSessionFor(ctx context.Context, appID string) (ports.Session, error) {
	return scanSession(s.db.QueryRowContext(ctx, `SELECT `+sessionCols+` FROM sessions
		WHERE app_id = ? AND status IN (?, ?) ORDER BY created_at DESC LIMIT 1`, appID, ports.SessionStarting, ports.SessionActive))
}

// StaleSessions compares LastSeen in Go: RFC 3339 text with trimmed
// fractions does not sort as time does.
func (s *Store) StaleSessions(ctx context.Context, lastSeenBefore time.Time) ([]ports.Session, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+sessionCols+` FROM sessions WHERE status IN (?, ?) ORDER BY created_at`,
		ports.SessionStarting, ports.SessionActive)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []ports.Session
	for rows.Next() {
		x, err := scanSession(rows)
		if err != nil {
			return nil, err
		}
		if x.LastSeen.Before(lastSeenBefore) {
			out = append(out, x)
		}
	}
	return out, rows.Err()
}

func (s *Store) AcquireLock(ctx context.Context, appID, sessionID, owner string, ttl time.Duration, now time.Time) (ports.Lock, bool, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return ports.Lock{}, false, err
	}
	defer func() { _ = tx.Rollback() }()
	var cur ports.Lock
	var exp string
	err = tx.QueryRowContext(ctx, `SELECT app_id, session_id, owner, expires_at FROM locks WHERE app_id = ?`, appID).
		Scan(&cur.AppID, &cur.SessionID, &cur.Owner, &exp)
	switch {
	case err == nil:
		cur.ExpiresAt = parseTS(exp)
		if cur.SessionID != sessionID && cur.ExpiresAt.After(now) {
			return cur, false, nil
		}
	case !errors.Is(err, sql.ErrNoRows):
		return ports.Lock{}, false, err
	}
	l := ports.Lock{AppID: appID, SessionID: sessionID, Owner: owner, ExpiresAt: now.Add(ttl)}
	if _, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO locks VALUES (?,?,?,?)`, appID, sessionID, owner, ts(l.ExpiresAt)); err != nil {
		return ports.Lock{}, false, err
	}
	return l, true, tx.Commit()
}

// ClaimInstance makes holder the studio process that owns the Store and
// returns the one that held it ("" when it was released).
func (s *Store) ClaimInstance(ctx context.Context, holder string) (string, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback() }()
	var prev string
	if err := tx.QueryRowContext(ctx, `SELECT holder FROM instance WHERE id = 1`).Scan(&prev); err != nil {
		return "", err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE instance SET holder = ? WHERE id = 1`, holder); err != nil {
		return "", err
	}
	return prev, tx.Commit()
}

// ReleaseInstance frees the Store when holder still owns it.
func (s *Store) ReleaseInstance(ctx context.Context, holder string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE instance SET holder = '' WHERE id = 1 AND holder = ?`, holder)
	return err
}

// InstanceHolder is the studio process that owns the Store.
func (s *Store) InstanceHolder(ctx context.Context) (string, error) {
	var h string
	err := s.db.QueryRowContext(ctx, `SELECT holder FROM instance WHERE id = 1`).Scan(&h)
	return h, err
}

func (s *Store) ReleaseLock(ctx context.Context, appID, sessionID string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM locks WHERE app_id = ? AND session_id = ?`, appID, sessionID)
	return err
}

// ── rounds ──

func (s *Store) StartRound(ctx context.Context, sessionID, request string) (ports.Round, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return ports.Round{}, err
	}
	defer func() { _ = tx.Rollback() }()
	var running int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM rounds WHERE session_id = ? AND status = ?`, sessionID, ports.RoundRunning).Scan(&running); err != nil {
		return ports.Round{}, err
	}
	if running > 0 {
		return ports.Round{}, ports.ErrRoundRunning
	}
	r := ports.Round{SessionID: sessionID, Request: request, Status: ports.RoundRunning, StartedAt: time.Now().UTC()}
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(n), 0) + 1 FROM rounds WHERE session_id = ?`, sessionID).Scan(&r.N); err != nil {
		return ports.Round{}, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO rounds VALUES (?,?,?,?,'','','',?,NULL)`, sessionID, r.N, request, r.Status, ts(r.StartedAt)); err != nil {
		return ports.Round{}, err
	}
	return r, tx.Commit()
}

func (s *Store) FinishRound(ctx context.Context, r ports.Round) error {
	ended := time.Now().UTC()
	if r.EndedAt != nil {
		ended = *r.EndedAt
	}
	return s.exec1(ctx, `UPDATE rounds SET status = ?, summary = ?, commit_sha = ?, reason = ?, ended_at = ? WHERE session_id = ? AND n = ?`,
		r.Status, r.Summary, r.CommitSHA, r.Reason, ts(ended), r.SessionID, r.N)
}

func (s *Store) ListRounds(ctx context.Context, sessionID string) ([]ports.Round, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT session_id, n, request, status, summary, commit_sha, reason, started_at, ended_at
		FROM rounds WHERE session_id = ? ORDER BY n`, sessionID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []ports.Round
	for rows.Next() {
		var r ports.Round
		var started string
		var ended sql.NullString
		if err := rows.Scan(&r.SessionID, &r.N, &r.Request, &r.Status, &r.Summary, &r.CommitSHA, &r.Reason, &started, &ended); err != nil {
			return nil, err
		}
		r.StartedAt = parseTS(started)
		if ended.Valid {
			t := parseTS(ended.String)
			r.EndedAt = &t
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// ── events ──

func (s *Store) AppendEvent(ctx context.Context, sessionID, eventType string, data any) (ports.Event, error) {
	raw, err := json.Marshal(data)
	if err != nil {
		return ports.Event{}, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return ports.Event{}, err
	}
	defer func() { _ = tx.Rollback() }()
	e := ports.Event{SessionID: sessionID, Type: eventType, Data: raw, At: time.Now().UTC()}
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(seq), 0) + 1 FROM events WHERE session_id = ?`, sessionID).Scan(&e.Seq); err != nil {
		return ports.Event{}, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO events VALUES (?,?,?,?,?)`, sessionID, e.Seq, eventType, string(raw), ts(e.At)); err != nil {
		return ports.Event{}, err
	}
	return e, tx.Commit()
}

func (s *Store) EventsAfter(ctx context.Context, sessionID string, seq int64) ([]ports.Event, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT seq, type, data, at FROM events WHERE session_id = ? AND seq > ? ORDER BY seq`, sessionID, seq)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []ports.Event
	for rows.Next() {
		e := ports.Event{SessionID: sessionID}
		var data, at string
		if err := rows.Scan(&e.Seq, &e.Type, &data, &at); err != nil {
			return nil, err
		}
		e.Data, e.At = json.RawMessage(data), parseTS(at)
		out = append(out, e)
	}
	return out, rows.Err()
}

// ── overlay ──

func (s *Store) PutOverlay(ctx context.Context, sessionID, path string, data []byte) error {
	if data == nil {
		data = []byte{}
	}
	_, err := s.db.ExecContext(ctx, `INSERT OR REPLACE INTO overlay VALUES (?,?,?,0)`, sessionID, path, data)
	return err
}

func (s *Store) DeleteOverlay(ctx context.Context, sessionID, path string) error {
	_, err := s.db.ExecContext(ctx, `INSERT OR REPLACE INTO overlay VALUES (?,?,NULL,1)`, sessionID, path)
	return err
}

func (s *Store) Overlay(ctx context.Context, sessionID string) (ports.Changes, error) {
	ch := ports.Changes{Write: ports.FileTree{}}
	rows, err := s.db.QueryContext(ctx, `SELECT path, content, deleted FROM overlay WHERE session_id = ? ORDER BY path`, sessionID)
	if err != nil {
		return ch, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var path string
		var content []byte
		var deleted bool
		if err := rows.Scan(&path, &content, &deleted); err != nil {
			return ch, err
		}
		if deleted {
			ch.Delete = append(ch.Delete, path)
		} else {
			ch.Write[path] = content
		}
	}
	return ch, rows.Err()
}

func (s *Store) ClearOverlay(ctx context.Context, sessionID string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM overlay WHERE session_id = ?`, sessionID)
	return err
}

// ── publishes ──

func (s *Store) CreatePublish(ctx context.Context, p ports.Publish) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO publishes VALUES (?,?,?,?,?,?,?,?,?)`,
		p.ID, p.AppID, p.Kind, p.CommitSHA, p.Phase, p.Message, p.StartedBy, ts(p.StartedAt), ts(p.UpdatedAt))
	if isUnique(err) {
		return ports.ErrExists
	}
	return err
}

func (s *Store) UpdatePublish(ctx context.Context, p ports.Publish) error {
	return s.exec1(ctx, `UPDATE publishes SET phase = ?, message = ?, updated_at = ? WHERE id = ?`, p.Phase, p.Message, ts(p.UpdatedAt), p.ID)
}

const publishCols = `id, app_id, kind, commit_sha, phase, message, started_by, started_at, updated_at`

func scanPublish(row interface{ Scan(...any) error }) (ports.Publish, error) {
	var p ports.Publish
	var started, updated string
	if err := row.Scan(&p.ID, &p.AppID, &p.Kind, &p.CommitSHA, &p.Phase, &p.Message, &p.StartedBy, &started, &updated); err != nil {
		return p, notFound(err)
	}
	p.StartedAt, p.UpdatedAt = parseTS(started), parseTS(updated)
	return p, nil
}

func (s *Store) GetPublish(ctx context.Context, id string) (ports.Publish, error) {
	return scanPublish(s.db.QueryRowContext(ctx, `SELECT `+publishCols+` FROM publishes WHERE id = ?`, id))
}

func (s *Store) ListPublishes(ctx context.Context, appID string) ([]ports.Publish, error) {
	return s.publishes(ctx, `SELECT `+publishCols+` FROM publishes WHERE app_id = ? ORDER BY started_at DESC, rowid DESC`, appID)
}

func (s *Store) UnfinishedPublishes(ctx context.Context) ([]ports.Publish, error) {
	return s.publishes(ctx, `SELECT `+publishCols+` FROM publishes WHERE phase IN (?, ?) ORDER BY app_id, rowid`,
		ports.PublishBuilding, ports.PublishDeploying)
}

func (s *Store) publishes(ctx context.Context, query string, args ...any) ([]ports.Publish, error) {
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []ports.Publish
	for rows.Next() {
		p, err := scanPublish(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}
