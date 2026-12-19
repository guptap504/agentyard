package link

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/guptap504/agentyard/internal/wire"
)

// Store is the link's journal, in the daemon's SQLite database (audit.db):
// each peer's outbox, the keys this side has answered (receiver dedupe),
// the host ids seen per host name, and this home's own host id. Every
// write is a committed transaction before the caller goes on: an outbox
// item counts as queued, and an ack is sent, only after it.
type Store struct{ db *sql.DB }

const schema = `
CREATE TABLE IF NOT EXISTS link_outbox (
	id     INTEGER PRIMARY KEY AUTOINCREMENT,
	peer   TEXT NOT NULL,
	key    TEXT NOT NULL,
	method TEXT NOT NULL,
	params BLOB NOT NULL,
	enq    TEXT NOT NULL,
	UNIQUE(peer, key)
);
CREATE TABLE IF NOT EXISTS link_seen (
	peer    TEXT NOT NULL,
	key     TEXT NOT NULL,
	result  BLOB,
	code    INTEGER NOT NULL DEFAULT 0,
	message TEXT NOT NULL DEFAULT '',
	at      TEXT NOT NULL,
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

// item is one durable message waiting for its ack.
type item struct {
	seq    int64
	key    string
	method string
	params json.RawMessage
	enq    time.Time
	sends  int
	acked  bool
}

func (st *Store) put(peer string, it *item) (bool, error) {
	res, err := st.db.Exec(`INSERT OR IGNORE INTO link_outbox (peer, key, method, params, enq) VALUES (?, ?, ?, ?, ?)`,
		peer, it.key, it.method, []byte(it.params), it.enq.UTC().Format(time.RFC3339Nano))
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return false, nil
	}
	it.seq, _ = res.LastInsertId()
	return true, nil
}

func (st *Store) done(peer, key string) error {
	_, err := st.db.Exec(`DELETE FROM link_outbox WHERE peer = ? AND key = ?`, peer, key)
	return err
}

func (st *Store) pending(peer string) ([]*item, error) {
	rows, err := st.db.Query(`SELECT id, key, method, params, enq FROM link_outbox WHERE peer = ? ORDER BY id`, peer)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*item
	for rows.Next() {
		it := &item{}
		var enq string
		var params []byte
		if err := rows.Scan(&it.seq, &it.key, &it.method, &params, &enq); err != nil {
			return nil, err
		}
		it.params = params
		it.enq, _ = time.Parse(time.RFC3339Nano, enq)
		out = append(out, it)
	}
	return out, rows.Err()
}

// seen is the stored answer to a key from a peer (by host id).
func (st *Store) seen(peer, key string) (result json.RawMessage, e *wire.Error, ok bool, err error) {
	var res []byte
	var code int
	var msg string
	err = st.db.QueryRow(`SELECT result, code, message FROM link_seen WHERE peer = ? AND key = ?`, peer, key).Scan(&res, &code, &msg)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil, false, nil
	}
	if err != nil {
		return nil, nil, false, err
	}
	if code != 0 {
		return nil, &wire.Error{Code: code, Message: msg}, true, nil
	}
	return res, nil, true, nil
}

func (st *Store) remember(peer, key string, result json.RawMessage, e *wire.Error) error {
	code, msg := 0, ""
	if e != nil {
		code, msg = e.Code, e.Message
	}
	_, err := st.db.Exec(`INSERT OR REPLACE INTO link_seen (peer, key, result, code, message, at) VALUES (?, ?, ?, ?, ?, ?)`,
		peer, key, []byte(result), code, msg, time.Now().UTC().Format(time.RFC3339Nano))
	return err
}

// forget drops answers older than d (a resend never comes that late).
func (st *Store) forget(d time.Duration) {
	_, _ = st.db.Exec(`DELETE FROM link_seen WHERE at < ?`, time.Now().Add(-d).UTC().Format(time.RFC3339Nano))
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
