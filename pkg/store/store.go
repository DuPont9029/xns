package store

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	_ "github.com/mattn/go-sqlite3"

	"github.com/exilens/xns/pkg/xns"
)

type Snapshot struct {
	Height          uint64
	BlockHash       string
	ProtocolAddress string
	StateVersion    uint64
	Names           map[string]xns.Entry
	Events          []xns.Event
}

const CurrentStateVersion uint64 = 2

type DB struct {
	db *sql.DB
}

type NameFilter struct {
	Query    string
	OwnerKey string
}

type EventFilter struct {
	Name      string
	OwnerKey  string
	Action    string
	Reason    string
	HeightMin uint64
	HeightMax uint64
}

func Open(path string) (*DB, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite3", path+"?_journal_mode=WAL&_synchronous=FULL&_foreign_keys=ON")
	if err != nil {
		return nil, err
	}
	s := &DB{db: db}
	if err := s.init(); err != nil {
		_ = db.Close()
		return nil, err
	}
	return s, nil
}

func (s *DB) Close() error {
	return s.db.Close()
}

func (s *DB) init() error {
	_, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS meta (
	key TEXT PRIMARY KEY,
	value TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS names (
	name TEXT PRIMARY KEY,
	owner_key TEXT NOT NULL,
	expiration_height INTEGER NOT NULL,
	first_claim_height INTEGER NOT NULL,
	last_update_height INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS name_txids (
	name TEXT NOT NULL,
	txid TEXT NOT NULL,
	position INTEGER NOT NULL,
	PRIMARY KEY (name, txid),
	FOREIGN KEY (name) REFERENCES names(name) ON DELETE CASCADE
);
CREATE TABLE IF NOT EXISTS events (
	txid TEXT PRIMARY KEY,
	height INTEGER NOT NULL,
	amount_atomic INTEGER NOT NULL,
	years INTEGER NOT NULL,
	name TEXT,
	owner_key TEXT,
	action TEXT NOT NULL,
	reason TEXT,
	previous_expiration_height INTEGER,
	expiration_height INTEGER
);
`)
	return err
}

func (s *DB) Load() (Snapshot, error) {
	snap := Snapshot{Names: make(map[string]xns.Entry)}
	if err := s.loadMeta(&snap); err != nil {
		return Snapshot{}, err
	}

	rows, err := s.db.Query(`
SELECT name, owner_key, expiration_height, first_claim_height, last_update_height
FROM names
ORDER BY name`)
	if err != nil {
		return Snapshot{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var e xns.Entry
		if err := rows.Scan(&e.Name, &e.OwnerKey, &e.ExpirationHeight, &e.FirstClaimHeight, &e.LastUpdateHeight); err != nil {
			return Snapshot{}, err
		}
		txids, err := s.txids(e.Name)
		if err != nil {
			return Snapshot{}, err
		}
		e.SourceTxIDs = txids
		snap.Names[e.Name] = e
	}
	if err := rows.Err(); err != nil {
		return Snapshot{}, err
	}

	events, err := s.events()
	if err != nil {
		return Snapshot{}, err
	}
	snap.Events = events
	return snap, nil
}

func (s *DB) LoadMeta() (Snapshot, error) {
	snap := Snapshot{Names: make(map[string]xns.Entry)}
	if err := s.loadMeta(&snap); err != nil {
		return Snapshot{}, err
	}
	return snap, nil
}

func (s *DB) loadMeta(snap *Snapshot) error {
	var stateVersionText string
	err := s.db.QueryRow(`SELECT value FROM meta WHERE key = 'state_version'`).Scan(&stateVersionText)
	if err == nil {
		stateVersion, err := strconv.ParseUint(stateVersionText, 10, 64)
		if err != nil {
			return err
		}
		snap.StateVersion = stateVersion
	} else if err != sql.ErrNoRows {
		return err
	}

	var heightText string
	err = s.db.QueryRow(`SELECT value FROM meta WHERE key = 'height'`).Scan(&heightText)
	if err == nil {
		height, err := strconv.ParseUint(heightText, 10, 64)
		if err != nil {
			return err
		}
		snap.Height = height
	} else if err != sql.ErrNoRows {
		return err
	}
	if err := s.db.QueryRow(`SELECT value FROM meta WHERE key = 'protocol_address'`).Scan(&snap.ProtocolAddress); err != nil && err != sql.ErrNoRows {
		return err
	}
	if err := s.db.QueryRow(`SELECT value FROM meta WHERE key = 'block_hash'`).Scan(&snap.BlockHash); err != nil && err != sql.ErrNoRows {
		return err
	}
	return nil
}

func (s *DB) txids(name string) ([]string, error) {
	rows, err := s.db.Query(`SELECT txid FROM name_txids WHERE name = ? ORDER BY position`, name)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var txid string
		if err := rows.Scan(&txid); err != nil {
			return nil, err
		}
		out = append(out, txid)
	}
	return out, rows.Err()
}

func (s *DB) LookupName(name string) (xns.Entry, error) {
	var e xns.Entry
	err := s.db.QueryRow(`
SELECT name, owner_key, expiration_height, first_claim_height, last_update_height
FROM names
WHERE name = ?`, name).Scan(&e.Name, &e.OwnerKey, &e.ExpirationHeight, &e.FirstClaimHeight, &e.LastUpdateHeight)
	if err != nil {
		return xns.Entry{}, err
	}
	txids, err := s.txids(e.Name)
	if err != nil {
		return xns.Entry{}, err
	}
	e.SourceTxIDs = txids
	return e, nil
}

func (s *DB) ListNames(filter NameFilter) ([]xns.Entry, error) {
	var args []any
	query := `
SELECT name, owner_key, expiration_height, first_claim_height, last_update_height
FROM names`
	var where []string
	if filter.Query != "" {
		where = append(where, `name LIKE ? ESCAPE '\'`)
		args = append(args, "%"+escapeLike(filter.Query)+"%")
	}
	if filter.OwnerKey != "" {
		where = append(where, `owner_key = ?`)
		args = append(args, filter.OwnerKey)
	}
	if len(where) > 0 {
		query += " WHERE " + strings.Join(where, " AND ")
	}
	query += " ORDER BY name ASC"
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []xns.Entry
	for rows.Next() {
		var e xns.Entry
		if err := rows.Scan(&e.Name, &e.OwnerKey, &e.ExpirationHeight, &e.FirstClaimHeight, &e.LastUpdateHeight); err != nil {
			return nil, err
		}
		txids, err := s.txids(e.Name)
		if err != nil {
			return nil, err
		}
		e.SourceTxIDs = txids
		out = append(out, e)
	}
	return out, rows.Err()
}

func (s *DB) CountNames() (int, error) {
	var count int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM names`).Scan(&count); err != nil {
		return 0, err
	}
	return count, nil
}

func (s *DB) LookupEvent(txid string) (xns.Event, error) {
	row := s.db.QueryRow(`
SELECT txid, height, amount_atomic, years, name, owner_key, action, reason,
       previous_expiration_height, expiration_height
FROM events
WHERE txid = ?`, txid)
	return scanEvent(row)
}

func (s *DB) ListEvents(filter EventFilter) ([]xns.Event, error) {
	var args []any
	query := `
SELECT txid, height, amount_atomic, years, name, owner_key, action, reason,
       previous_expiration_height, expiration_height
FROM events`
	var where []string
	if filter.Name != "" {
		where = append(where, `name = ?`)
		args = append(args, filter.Name)
	}
	if filter.OwnerKey != "" {
		where = append(where, `owner_key = ?`)
		args = append(args, filter.OwnerKey)
	}
	if filter.Action != "" {
		where = append(where, `action = ?`)
		args = append(args, filter.Action)
	}
	if filter.Reason != "" {
		where = append(where, `reason = ?`)
		args = append(args, filter.Reason)
	}
	if filter.HeightMin != 0 {
		where = append(where, `height >= ?`)
		args = append(args, filter.HeightMin)
	}
	if filter.HeightMax != 0 {
		where = append(where, `height <= ?`)
		args = append(args, filter.HeightMax)
	}
	if len(where) > 0 {
		query += " WHERE " + strings.Join(where, " AND ")
	}
	query += " ORDER BY height DESC, txid DESC"
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []xns.Event
	for rows.Next() {
		event, err := scanEvent(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, event)
	}
	return out, rows.Err()
}

func (s *DB) events() ([]xns.Event, error) {
	rows, err := s.db.Query(`
SELECT txid, height, amount_atomic, years, name, owner_key, action, reason,
       previous_expiration_height, expiration_height
FROM events
ORDER BY height, txid`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []xns.Event
	for rows.Next() {
		var e xns.Event
		var name, owner, reason sql.NullString
		var prev, exp sql.NullInt64
		if err := rows.Scan(&e.TxID, &e.Height, &e.Amount, &e.Years, &name, &owner, &e.Action, &reason, &prev, &exp); err != nil {
			return nil, err
		}
		e.Name = name.String
		e.OwnerKey = owner.String
		e.Reason = reason.String
		if prev.Valid {
			e.PreviousExpirationHeight = uint64(prev.Int64)
		}
		if exp.Valid {
			e.ExpirationHeight = uint64(exp.Int64)
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

type eventScanner interface {
	Scan(dest ...any) error
}

func scanEvent(row eventScanner) (xns.Event, error) {
	var e xns.Event
	var name, owner, reason sql.NullString
	var prev, exp sql.NullInt64
	if err := row.Scan(&e.TxID, &e.Height, &e.Amount, &e.Years, &name, &owner, &e.Action, &reason, &prev, &exp); err != nil {
		return xns.Event{}, err
	}
	e.Name = name.String
	e.OwnerKey = owner.String
	e.Reason = reason.String
	if prev.Valid {
		e.PreviousExpirationHeight = uint64(prev.Int64)
	}
	if exp.Valid {
		e.ExpirationHeight = uint64(exp.Int64)
	}
	return e, nil
}

func (s *DB) Save(snap Snapshot) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	ok := false
	defer func() {
		if !ok {
			_ = tx.Rollback()
		}
	}()
	for _, stmt := range []string{
		`DELETE FROM name_txids`,
		`DELETE FROM names`,
		`DELETE FROM events`,
		`DELETE FROM meta`,
	} {
		if _, err := tx.Exec(stmt); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`INSERT INTO meta(key, value) VALUES('height', ?)`, strconv.FormatUint(snap.Height, 10)); err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT INTO meta(key, value) VALUES('state_version', ?)`, strconv.FormatUint(CurrentStateVersion, 10)); err != nil {
		return err
	}
	if snap.BlockHash != "" {
		if _, err := tx.Exec(`INSERT INTO meta(key, value) VALUES('block_hash', ?)`, snap.BlockHash); err != nil {
			return err
		}
	}
	if snap.ProtocolAddress != "" {
		if _, err := tx.Exec(`INSERT INTO meta(key, value) VALUES('protocol_address', ?)`, snap.ProtocolAddress); err != nil {
			return err
		}
	}
	for _, e := range snap.Names {
		if _, err := tx.Exec(`
INSERT INTO names(name, owner_key, expiration_height, first_claim_height, last_update_height)
VALUES(?, ?, ?, ?, ?)`, e.Name, e.OwnerKey, e.ExpirationHeight, e.FirstClaimHeight, e.LastUpdateHeight); err != nil {
			return err
		}
		for i, txid := range e.SourceTxIDs {
			if _, err := tx.Exec(`INSERT INTO name_txids(name, txid, position) VALUES(?, ?, ?)`, e.Name, txid, i); err != nil {
				return err
			}
		}
	}
	for _, e := range snap.Events {
		if _, err := tx.Exec(`
INSERT INTO events(txid, height, amount_atomic, years, name, owner_key, action, reason,
                   previous_expiration_height, expiration_height)
VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			e.TxID, e.Height, e.Amount, e.Years, nullString(e.Name), nullString(e.OwnerKey),
			e.Action, nullString(e.Reason), nullUint(e.PreviousExpirationHeight), nullUint(e.ExpirationHeight)); err != nil {
			return fmt.Errorf("event %s: %w", e.TxID, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	ok = true
	return nil
}

func (s *DB) Promote(height uint64, blockHash, protocolAddress string, events []xns.Event) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	ok := false
	defer func() {
		if !ok {
			_ = tx.Rollback()
		}
	}()
	for _, event := range events {
		if err := insertEvent(tx, event); err != nil {
			return err
		}
		switch event.Action {
		case "claimed":
			if err := replaceName(tx, xns.Entry{
				Name:             event.Name,
				OwnerKey:         event.OwnerKey,
				ExpirationHeight: event.ExpirationHeight,
				FirstClaimHeight: event.Height,
				LastUpdateHeight: event.Height,
				SourceTxIDs:      []string{event.TxID},
			}); err != nil {
				return err
			}
		case "renewed":
			result, err := tx.Exec(`
UPDATE names
SET expiration_height = ?, last_update_height = ?
WHERE name = ?`, event.ExpirationHeight, event.Height, event.Name)
			if err != nil {
				return err
			}
			if rows, err := result.RowsAffected(); err != nil {
				return err
			} else if rows != 1 {
				return fmt.Errorf("event %s renews missing name %q", event.TxID, event.Name)
			}
			if err := appendNameTxID(tx, event.Name, event.TxID); err != nil {
				return err
			}
		case "ignored":
		default:
			return fmt.Errorf("event %s has unsupported action %q", event.TxID, event.Action)
		}
	}
	if err := upsertMeta(tx, "height", strconv.FormatUint(height, 10)); err != nil {
		return err
	}
	if err := upsertMeta(tx, "state_version", strconv.FormatUint(CurrentStateVersion, 10)); err != nil {
		return err
	}
	if blockHash != "" {
		if err := upsertMeta(tx, "block_hash", blockHash); err != nil {
			return err
		}
	}
	if protocolAddress != "" {
		if err := upsertMeta(tx, "protocol_address", protocolAddress); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	ok = true
	return nil
}

func insertEvent(tx *sql.Tx, e xns.Event) error {
	if _, err := tx.Exec(`
INSERT INTO events(txid, height, amount_atomic, years, name, owner_key, action, reason,
                   previous_expiration_height, expiration_height)
VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		e.TxID, e.Height, e.Amount, e.Years, nullString(e.Name), nullString(e.OwnerKey),
		e.Action, nullString(e.Reason), nullUint(e.PreviousExpirationHeight), nullUint(e.ExpirationHeight)); err != nil {
		return fmt.Errorf("event %s: %w", e.TxID, err)
	}
	return nil
}

func replaceName(tx *sql.Tx, e xns.Entry) error {
	if _, err := tx.Exec(`DELETE FROM name_txids WHERE name = ?`, e.Name); err != nil {
		return err
	}
	if _, err := tx.Exec(`
INSERT INTO names(name, owner_key, expiration_height, first_claim_height, last_update_height)
VALUES(?, ?, ?, ?, ?)
ON CONFLICT(name) DO UPDATE SET
	owner_key = excluded.owner_key,
	expiration_height = excluded.expiration_height,
	first_claim_height = excluded.first_claim_height,
	last_update_height = excluded.last_update_height`,
		e.Name, e.OwnerKey, e.ExpirationHeight, e.FirstClaimHeight, e.LastUpdateHeight); err != nil {
		return err
	}
	for i, txid := range e.SourceTxIDs {
		if _, err := tx.Exec(`INSERT INTO name_txids(name, txid, position) VALUES(?, ?, ?)`, e.Name, txid, i); err != nil {
			return err
		}
	}
	return nil
}

func appendNameTxID(tx *sql.Tx, name, txid string) error {
	var position int
	if err := tx.QueryRow(`SELECT COALESCE(MAX(position) + 1, 0) FROM name_txids WHERE name = ?`, name).Scan(&position); err != nil {
		return err
	}
	_, err := tx.Exec(`INSERT INTO name_txids(name, txid, position) VALUES(?, ?, ?)`, name, txid, position)
	return err
}

func upsertMeta(tx *sql.Tx, key, value string) error {
	_, err := tx.Exec(`
INSERT INTO meta(key, value) VALUES(?, ?)
ON CONFLICT(key) DO UPDATE SET value = excluded.value`, key, value)
	return err
}

func nullString(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func nullUint(n uint64) any {
	if n == 0 {
		return nil
	}
	return n
}

func escapeLike(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `%`, `\%`)
	s = strings.ReplaceAll(s, `_`, `\_`)
	return s
}
