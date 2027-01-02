package link

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/guptap504/agentyard/internal/wire"
)

// Store is what the link remembers, in the daemon's SQLite database
// (audit.db): the messages this side has answered, each with its answer, for
// good; the host ids seen per host name; and this home's own host id.
type Store struct{ db *sql.DB }

const schema = `
CREATE TABLE IF NOT EXISTS link_seen (
	peer    TEXT NOT NULL,
	key     TEXT NOT NULL,
	result  BLOB,
	code    INTEGER NOT NULL DEFAULT 0,
	message TEXT NOT NULL DEFAULT '',
	at      TEXT NOT NULL,
	PRIMARY KEY (peer, key)
);
CREATE TABLE IF NOT EXISTS link_trying (
	peer TEXT NOT NULL,
	key  TEXT NOT NULL,
	n    INTEGER NOT NULL,
	PRIMARY KEY (peer, key)
);
CREATE TABLE IF NOT EXISTS link_hosts (
	name    TEXT PRIMARY KEY,
	host_id TEXT NOT NULL,
	seen    TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS link_self (
	k TEXT PRIMARY KEY,
	v TEXT NOT NULL
);
`

// OpenStore creates the link's tables in db if needed.
func OpenStore(db *sql.DB) (*Store, error) {
	if _, err := db.Exec(schema); err != nil {
		return nil, fmt.Errorf("link: store: %w", err)
	}
	return &Store{db: db}, nil
}

// HostID is this home's stable id, made on first use.
func (st *Store) HostID() (string, error) {
	var id string
	err := st.db.QueryRow(`SELECT v FROM link_self WHERE k = 'host_id'`).Scan(&id)
	if err == nil {
		return id, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	id = "h-" + randHex(8)
	if _, err := st.db.Exec(`INSERT OR IGNORE INTO link_self (k, v) VALUES ('host_id', ?)`, id); err != nil {
		return "", err
	}
	err = st.db.QueryRow(`SELECT v FROM link_self WHERE k = 'host_id'`).Scan(&id)
	return id, err
}

// seen is the answer given to the message key of host id (nil: it's new).
func (st *Store) seen(id, key string) (*answer, error) {
	var res []byte
	var code int
	var msg string
	err := st.db.QueryRow(`SELECT result, code, message FROM link_seen WHERE peer = ? AND key = ?`, id, key).Scan(&res, &code, &msg)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return nil, nil
	case err != nil:
		return nil, err
	case code != 0:
		return &answer{Error: &wire.Error{Code: code, Message: msg}}, nil
	}
	return &answer{Result: res}, nil
}

// trying is that the message is begun, and says how often it has been. That
// is more than once only if the daemon died each time before remember or
// notNow.
func (st *Store) trying(id, key string) (n int, err error) {
	err = st.db.QueryRow(`INSERT INTO link_trying (peer, key, n) VALUES (?, ?, 1) ON CONFLICT (peer, key) DO UPDATE SET n = n + 1 RETURNING n`, id, key).Scan(&n)
	return n, err
}

// notNow is that it wasn't done, and comes again.
func (st *Store) notNow(id, key string) {
	_, _ = st.db.Exec(`DELETE FROM link_trying WHERE peer = ? AND key = ?`, id, key)
}

// remember keeps the answer to a message.
func (st *Store) remember(id, key string, a answer) error {
	code, msg := 0, ""
	if a.Error != nil {
		code, msg = a.Error.Code, a.Error.Message
	}
	tx, err := st.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }() // after Commit it does nothing
	if _, err := tx.Exec(`INSERT OR REPLACE INTO link_seen (peer, key, result, code, message, at) VALUES (?, ?, ?, ?, ?, ?)`,
		id, key, []byte(a.Result), code, msg, time.Now().UTC().Format(time.RFC3339Nano)); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM link_trying WHERE peer = ? AND key = ?`, id, key); err != nil {
		return err
	}
	return tx.Commit()
}

func (st *Store) hostIDs() (map[string]string, error) {
	rows, err := st.db.Query(`SELECT name, host_id FROM link_hosts`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var n, id string
		if err := rows.Scan(&n, &id); err != nil {
			return nil, err
		}
		out[n] = id
	}
	return out, rows.Err()
}

func (st *Store) pinHost(name, id string) error {
	_, err := st.db.Exec(`INSERT OR REPLACE INTO link_hosts (name, host_id, seen) VALUES (?, ?, ?)`, name, id, time.Now().UTC().Format(time.RFC3339Nano))
	return err
}

func randHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
