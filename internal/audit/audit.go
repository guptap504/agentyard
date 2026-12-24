// Package audit is the broker's audit trail (PLAN.md §4.2): one SQLite
// database per host, ~/.agentyard/audit.db, read by `agentyard log`. It uses
// modernc.org/sqlite, a pure-Go driver, so the binary stays static.
//
// The same database keeps the broker's persistent state (tasks, traces, id
// counters, block ids) as key/value rows, so a restart loses no task. The
// broker writes both through a Queue, never under its own lock.
//
// Entries never hold secrets: the broker only ever sees references.
package audit

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
	"time"

	"modernc.org/sqlite" // registers the "sqlite" driver
	sqlite3 "modernc.org/sqlite/lib"
)

// Entry is one audited event.
type Entry struct {
	ID     int64          `json:"id"`
	At     time.Time      `json:"at"`
	Kind   string         `json:"kind"` // e.g. task_created, delivered, replied
	Agent  string         `json:"agent,omitempty"`
	Task   string         `json:"task,omitempty"`
	Trace  string         `json:"trace,omitempty"`
	Detail map[string]any `json:"detail,omitempty"`
}

// Log is an open audit database. It is safe for concurrent use.
type Log struct{ db *sql.DB }

const schema = `
CREATE TABLE IF NOT EXISTS events (
	id     INTEGER PRIMARY KEY,
	at     TEXT NOT NULL,
	kind   TEXT NOT NULL,
	agent  TEXT NOT NULL DEFAULT '',
	task   TEXT NOT NULL DEFAULT '',
	trace  TEXT NOT NULL DEFAULT '',
	detail TEXT NOT NULL DEFAULT '{}'
);
CREATE INDEX IF NOT EXISTS events_trace ON events(trace);
CREATE INDEX IF NOT EXISTS events_task ON events(task);
CREATE TABLE IF NOT EXISTS kv (
	key   TEXT PRIMARY KEY,
	value BLOB NOT NULL
);
`

// Open opens (creating if needed) the database at path.
func Open(path string) (*Log, error) {
	q := url.Values{}
	q.Add("_pragma", "busy_timeout(5000)")
	q.Add("_pragma", "journal_mode(WAL)")
	db, err := sql.Open("sqlite", "file:"+path+"?"+q.Encode())
	if err != nil {
		return nil, fmt.Errorf("audit: %w", err)
	}
	db.SetMaxOpenConns(1) // one writer; SQLite serializes anyway
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, fmt.Errorf("audit: %s: %w", path, err)
	}
	return &Log{db: db}, nil
}

// OpenOrSetAside is Open for the daemon, which must start: a database that's
// damaged is set aside, under the name it returns, and a new one begun.
func OpenOrSetAside(path string) (l *Log, aside string, err error) {
	if l, err = Open(path); err == nil {
		var n sql.NullInt64
		// All of the state is read, as the broker is about to.
		if err = l.db.QueryRow("SELECT (SELECT sum(length(value)) FROM kv) + (SELECT max(id) FROM events)").Scan(&n); err == nil {
			return l, "", nil
		}
		l.Close()
	}
	if c := code(err); c != sqlite3.SQLITE_CORRUPT && c != sqlite3.SQLITE_NOTADB {
		return nil, "", err
	}
	aside = path + Damaged + time.Now().Format("20060102-150405")
	if rerr := os.Rename(path, aside); rerr != nil {
		return nil, "", fmt.Errorf("%w; setting it aside: %w", err, rerr)
	}
	for _, x := range []string{"-wal", "-shm"} { // what's in them is of the old one
		_ = os.Rename(path+x, aside+x)
	}
	l, err = Open(path)
	return l, aside, err
}

// Damaged is between a damaged database's name and when it was set aside.
const Damaged = ".damaged-"

// code is err's SQLite code (0: it isn't SQLite's).
func code(err error) int {
	if e, ok := errors.AsType[*sqlite.Error](err); ok {
		return e.Code() & 0xff
	}
	return 0
}

// passing reports whether a write that failed so may do later: another
// program has the database, or the disk is full.
func passing(err error) bool {
	switch code(err) {
	case sqlite3.SQLITE_BUSY, sqlite3.SQLITE_LOCKED, sqlite3.SQLITE_READONLY, sqlite3.SQLITE_IOERR, sqlite3.SQLITE_FULL, sqlite3.SQLITE_CANTOPEN:
		return true
	}
	return false
}

// Close closes the database.
func (l *Log) Close() error { return l.db.Close() }

// DB is the database itself, for the tables other packages keep in it
// (the link's outbox and journal, internal/link).
func (l *Log) DB() *sql.DB { return l.db }

// Record appends an entry. A zero At is now.
func (l *Log) Record(e Entry) error {
	if e.At.IsZero() {
		e.At = time.Now()
	}
	detail := []byte("{}")
	if len(e.Detail) > 0 {
		var err error
		if detail, err = json.Marshal(e.Detail); err != nil {
			return fmt.Errorf("audit: %s detail: %w", e.Kind, err)
		}
	}
	_, err := l.db.Exec(`INSERT INTO events (at, kind, agent, task, trace, detail) VALUES (?, ?, ?, ?, ?, ?)`,
		e.At.UTC().Format(time.RFC3339Nano), e.Kind, e.Agent, e.Task, e.Trace, string(detail))
	if err != nil {
		return fmt.Errorf("audit: %w", err)
	}
	return nil
}

// Filter selects entries. Zero fields match everything.
type Filter struct {
	Trace, Task, Agent, Kind string
	After                    int64 // only entries with a larger ID (for log -f)
	Limit                    int
}

// Query returns matching entries, oldest first.
func (l *Log) Query(ctx context.Context, f Filter) ([]Entry, error) {
	var where []string
	var args []any
	for _, c := range []struct{ col, v string }{{"trace", f.Trace}, {"task", f.Task}, {"agent", f.Agent}, {"kind", f.Kind}} {
		if c.v != "" {
			where = append(where, c.col+" = ?")
			args = append(args, c.v)
		}
	}
	if f.After > 0 {
		where = append(where, "id > ?")
		args = append(args, f.After)
	}
	q := "SELECT id, at, kind, agent, task, trace, detail FROM events"
	if len(where) > 0 {
		q += " WHERE " + strings.Join(where, " AND ")
	}
	q += " ORDER BY id"
	if f.Limit > 0 {
		q += fmt.Sprintf(" LIMIT %d", f.Limit)
	}
	rows, err := l.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("audit: %w", err)
	}
	defer rows.Close()
	var out []Entry
	for rows.Next() {
		var e Entry
		var at, detail string
		if err := rows.Scan(&e.ID, &at, &e.Kind, &e.Agent, &e.Task, &e.Trace, &detail); err != nil {
			return nil, fmt.Errorf("audit: %w", err)
		}
		e.At, _ = time.Parse(time.RFC3339Nano, at)
		if detail != "{}" {
			_ = json.Unmarshal([]byte(detail), &e.Detail)
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// Put stores value under key, replacing any earlier value; nil deletes it.
func (l *Log) Put(key string, value []byte) error {
	if value == nil {
		if _, err := l.db.Exec(`DELETE FROM kv WHERE key = ?`, key); err != nil {
			return fmt.Errorf("audit: delete %s: %w", key, err)
		}
		return nil
	}
	_, err := l.db.Exec(`INSERT INTO kv (key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value`, key, value)
	if err != nil {
		return fmt.Errorf("audit: put %s: %w", key, err)
	}
	return nil
}

// Load returns every value whose key starts with prefix.
func (l *Log) Load(prefix string) (map[string][]byte, error) {
	rows, err := l.db.Query(`SELECT key, value FROM kv WHERE substr(key, 1, ?) = ?`, len(prefix), prefix)
	if err != nil {
		return nil, fmt.Errorf("audit: load %s: %w", prefix, err)
	}
	defer rows.Close()
	out := map[string][]byte{}
	for rows.Next() {
		var k string
		var v []byte
		if err := rows.Scan(&k, &v); err != nil {
			return nil, fmt.Errorf("audit: %w", err)
		}
		out[k] = v
	}
	return out, rows.Err()
}
