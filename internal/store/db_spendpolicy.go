package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

const brc181Schema = `
CREATE TABLE IF NOT EXISTS brc181_allowances (
	account_id   INTEGER NOT NULL,
	origin_token TEXT NOT NULL,
	state_json   BLOB NOT NULL,
	updated_at   INTEGER NOT NULL,
	PRIMARY KEY (account_id, origin_token)
);

CREATE TABLE IF NOT EXISTS brc181_accepted_envelopes (
	envelope_sha256 TEXT PRIMARY KEY,
	account_id      INTEGER NOT NULL,
	origin_token    TEXT NOT NULL,
	issued_at       INTEGER NOT NULL,
	nonce           TEXT NOT NULL,
	accepted_at     INTEGER NOT NULL
);
`

func migrateBRC181Tx(tx *sql.Tx) error {
	_, err := tx.ExecContext(context.Background(), brc181Schema)
	return err
}

// LoadBRC181AllowanceState loads persisted BRC-181 allowance ledger state for (accountID, originToken).
func (d *DB) LoadBRC181AllowanceState(accountID int64, originToken string) ([]byte, bool, error) {
	rdb, release := d.rdb()
	defer release()
	var raw []byte
	err := rdb.QueryRowContext(
		context.Background(),
		`SELECT state_json FROM brc181_allowances WHERE account_id = ? AND origin_token = ?`,
		accountID, originToken,
	).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return raw, true, nil
}

// SaveBRC181AllowanceState durably persists BRC-181 allowance counters, freeze state, reservations,
// and supersession high-water marks in SQLite WAL so restarts cannot reset caps or unfreeze breakers.
func (d *DB) SaveBRC181AllowanceState(accountID int64, originToken string, stateJSON []byte) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	_, err := d.sql.ExecContext(
		context.Background(),
		`INSERT OR REPLACE INTO brc181_allowances (account_id, origin_token, state_json, updated_at) VALUES (?, ?, ?, ?)`,
		accountID, originToken, stateJSON, time.Now().Unix(),
	)
	return err
}

// ListBRC181AllowanceStates returns all persisted BRC-181 allowance state blobs for health inspection.
func (d *DB) ListBRC181AllowanceStates() ([][]byte, error) {
	rdb, release := d.rdb()
	defer release()
	rows, err := rdb.QueryContext(context.Background(), `SELECT state_json FROM brc181_allowances ORDER BY updated_at DESC`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out [][]byte
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		out = append(out, append([]byte(nil), raw...))
	}
	return out, rows.Err()
}

// ClaimBRC181Envelope atomically claims an accepted BRC-181 policy envelope digest so one envelope
// can never authorize two separate allowance ledgers across restarts (BRC-181 §9).
// Returns (true, nil) if this exact digest was already claimed previously.
func (d *DB) ClaimBRC181Envelope(digestHex string, accountID int64, originToken string, issuedAt int64, nonce string) (bool, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	res, err := d.sql.ExecContext(
		context.Background(),
		`INSERT OR IGNORE INTO brc181_accepted_envelopes (envelope_sha256, account_id, origin_token, issued_at, nonce, accepted_at) VALUES (?, ?, ?, ?, ?, ?)`,
		digestHex, accountID, originToken, issuedAt, nonce, time.Now().Unix(),
	)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return n == 0, nil
}

// HasBRC181Envelope reports whether envelope digestHex has already been accepted into a ledger.
func (d *DB) HasBRC181Envelope(digestHex string) (bool, error) {
	rdb, release := d.rdb()
	defer release()
	var exists int
	err := rdb.QueryRowContext(
		context.Background(),
		`SELECT 1 FROM brc181_accepted_envelopes WHERE envelope_sha256 = ?`,
		digestHex,
	).Scan(&exists)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}
