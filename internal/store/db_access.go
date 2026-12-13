package store

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"
)

// Space states. Only non-active Spaces are stored; a missing row means active.
const (
	SpaceActive   = "active"
	SpacePaused   = "paused"   // hidden from AI apps (recall/remember), visible to the owner
	SpaceArchived = "archived" // hidden from AI apps and from default owner views
)

// AccessLogCap bounds the local (never anchored) access log ring.
const AccessLogCap = 50_000

// AccessLogRecord is one read or write of a note by a connected AI app.
type AccessLogRecord struct {
	ID       int64  `json:"id"`
	TimeUnix int64  `json:"ts"`
	Client   string `json:"client"`
	Op       string `json:"op"` // read | write
	Shard    string `json:"shard"`
	Seq      int64  `json:"seq,omitempty"`
	Tool     string `json:"tool,omitempty"`
}

func migrateAccessTx(tx *sql.Tx) error {
	const ddl = `
CREATE TABLE IF NOT EXISTS space_state (
	name         TEXT PRIMARY KEY,
	state        TEXT NOT NULL,
	updated_unix INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS paused_notes (
	shard        TEXT NOT NULL,
	seq          INTEGER NOT NULL,
	paused_unix  INTEGER NOT NULL,
	PRIMARY KEY (shard, seq)
);
CREATE TABLE IF NOT EXISTS access_log (
	id     INTEGER PRIMARY KEY AUTOINCREMENT,
	ts     INTEGER NOT NULL,
	client TEXT NOT NULL,
	op     TEXT NOT NULL,
	shard  TEXT NOT NULL,
	seq    INTEGER NOT NULL DEFAULT 0,
	tool   TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_access_log_note ON access_log(shard, seq, ts);
`
	if _, err := tx.ExecContext(context.Background(), ddl); err != nil {
		return fmt.Errorf("store: migrate access/space state: %w", err)
	}
	return nil
}

// SetSpaceState sets a Space to active, paused or archived.
func (d *DB) SetSpaceState(name, state string) error {
	name = strings.TrimSpace(name)
	state = strings.ToLower(strings.TrimSpace(state))
	if name == "" {
		return fmt.Errorf("store: space name required")
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	ctx := context.Background()
	switch state {
	case SpaceActive, "":
		_, err := d.sql.ExecContext(ctx, `DELETE FROM space_state WHERE name = ?`, name)
		return err
	case SpacePaused, SpaceArchived:
		_, err := d.sql.ExecContext(ctx, `INSERT OR REPLACE INTO space_state (name, state, updated_unix) VALUES (?, ?, ?)`,
			name, state, time.Now().Unix())
		return err
	default:
		return fmt.Errorf("store: unknown space state %q (use active|paused|archived)", state)
	}
}

// SpaceStates returns every non-active Space and its state.
func (d *DB) SpaceStates() (map[string]string, error) {
	rdb, release := d.rdb()
	defer release()
	rows, err := rdb.QueryContext(context.Background(), `SELECT name, state FROM space_state`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var n, s string
		if err := rows.Scan(&n, &s); err != nil {
			return nil, err
		}
		out[n] = s
	}
	return out, rows.Err()
}

// SetNotePaused hides (or un-hides) one note from AI apps without deleting it.
func (d *DB) SetNotePaused(shard string, seq int64, paused bool) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	ctx := context.Background()
	if !paused {
		_, err := d.sql.ExecContext(ctx, `DELETE FROM paused_notes WHERE shard = ? AND seq = ?`, shard, seq)
		return err
	}
	_, err := d.sql.ExecContext(ctx, `INSERT OR REPLACE INTO paused_notes (shard, seq, paused_unix) VALUES (?, ?, ?)`,
		shard, seq, time.Now().Unix())
	return err
}

// PausedNotes returns the set of paused "<shard>#<seq>" keys.
func (d *DB) PausedNotes() (map[string]bool, error) {
	rdb, release := d.rdb()
	defer release()
	rows, err := rdb.QueryContext(context.Background(), `SELECT shard, seq FROM paused_notes`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var sh string
		var seq int64
		if err := rows.Scan(&sh, &seq); err != nil {
			return nil, err
		}
		out[fmt.Sprintf("%s#%d", sh, seq)] = true
	}
	return out, rows.Err()
}

// AppendAccessLog records app reads/writes and trims the ring to AccessLogCap rows.
func (d *DB) AppendAccessLog(recs []AccessLogRecord) error {
	if len(recs) == 0 {
		return nil
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	ctx := context.Background()
	tx, err := d.sql.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	stmt, err := tx.PrepareContext(ctx, `INSERT INTO access_log (ts, client, op, shard, seq, tool) VALUES (?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	now := time.Now().Unix()
	for _, r := range recs {
		ts := r.TimeUnix
		if ts == 0 {
			ts = now
		}
		if _, err := stmt.ExecContext(ctx, ts, r.Client, r.Op, r.Shard, r.Seq, r.Tool); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM access_log WHERE id <= (SELECT MAX(id) FROM access_log) - ?`, AccessLogCap); err != nil {
		return err
	}
	return tx.Commit()
}

// ListAccessLog returns recent access records, newest first, optionally for one Space / note.
func (d *DB) ListAccessLog(shard string, seq int64, limit int) ([]AccessLogRecord, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	rdb, release := d.rdb()
	defer release()
	q := `SELECT id, ts, client, op, shard, seq, tool FROM access_log`
	var args []any
	switch {
	case shard != "" && seq > 0:
		q += ` WHERE shard = ? AND seq = ?`
		args = append(args, shard, seq)
	case shard != "":
		q += ` WHERE shard = ?`
		args = append(args, shard)
	}
	q += ` ORDER BY id DESC LIMIT ?`
	args = append(args, limit)
	rows, err := rdb.QueryContext(context.Background(), q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AccessLogRecord
	for rows.Next() {
		var r AccessLogRecord
		if err := rows.Scan(&r.ID, &r.TimeUnix, &r.Client, &r.Op, &r.Shard, &r.Seq, &r.Tool); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
