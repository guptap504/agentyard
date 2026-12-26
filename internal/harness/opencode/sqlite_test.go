package opencode

import (
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func TestQueryReadsWithoutChanging(t *testing.T) {
	name := "a?b#c%d.db" // URI characters in the name
	if runtime.GOOS == "windows" {
		name = "a#b%c d.db" // ? can't be in a Windows file name
	}
	path := filepath.Join(t.TempDir(), name)
	db, err := sql.Open("sqlite", "file:"+sqliteEscape(path))
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{"PRAGMA journal_mode=WAL", "CREATE TABLE t (k TEXT, v TEXT)", "INSERT INTO t VALUES ('a', '1'), ('b', NULL)"} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	// Still open: the WAL holds the rows, as a running harness's would.

	rows, err := sqliteQuery(path, sqliteOptions{}, "SELECT k, v FROM t ORDER BY k")
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 || rows[0][0] != "a" || rows[0][1] != "1" || rows[1][1] != "" {
		t.Errorf("rows %q", rows)
	}
	if _, err := sqliteQuery(path, sqliteOptions{}, "DELETE FROM t"); err == nil {
		t.Error("a write went through")
	}
	if _, err := sqliteQuery(filepath.Join(t.TempDir(), "none.db"), sqliteOptions{}, "SELECT 1"); err == nil {
		t.Error("a missing database opened")
	} else if _, serr := os.Stat(filepath.Join(filepath.Dir(path), "none.db")); serr == nil {
		t.Error("a missing database was created")
	}
	if _, err := sqliteQuery(path, sqliteOptions{Immutable: true}, "SELECT k FROM t"); err == nil {
		t.Error("immutable saw what's only in the WAL")
	}
	db.Close() // checkpointed into the file
	if rows, err := sqliteQuery(path, sqliteOptions{Immutable: true}, "SELECT k FROM t"); err != nil || len(rows) != 2 {
		t.Errorf("immutable: %q %v", rows, err)
	}
}

// A Windows path keeps its drive in the URI's path: file:/C:/dir/x.db.
func TestEscapeDrive(t *testing.T) {
	if runtime.GOOS != "windows" {
		if got := sqliteEscape("/a/b?c.db"); got != "/a/b%3fc.db" {
			t.Errorf("escape = %q", got)
		}
		return
	}
	if got := sqliteEscape(`C:\Users\me\x#1.db`); got != "/C:/Users/me/x%231.db" {
		t.Errorf("escape = %q", got)
	}
}

// A database another program holds a write lock on is ErrBusy after the
// busy timeout: not a missing table or row. In WAL mode a reader isn't
// blocked by a writer at all.
func TestBusy(t *testing.T) {
	p := filepath.Join(t.TempDir(), "x.db")
	db, err := sql.Open("sqlite", "file:"+p)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	conn, err := db.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	for _, q := range []string{"PRAGMA journal_mode=DELETE", "CREATE TABLE t (v text)", "INSERT INTO t VALUES ('a')", "BEGIN EXCLUSIVE", "UPDATE t SET v = 'b'"} {
		if _, err := conn.ExecContext(t.Context(), q); err != nil {
			t.Fatal(q, err)
		}
	}
	start := time.Now()
	_, err = sqliteQuery(p, sqliteOptions{BusyTimeout: 100 * time.Millisecond}, "SELECT v FROM t")
	if !errors.Is(err, errSQLiteBusy) || time.Since(start) > 5*time.Second {
		t.Errorf("locked: %v", err)
	}
	conn.ExecContext(t.Context(), "ROLLBACK")
	for _, q := range []string{"PRAGMA journal_mode=WAL", "BEGIN IMMEDIATE", "UPDATE t SET v = 'c'"} {
		if _, err := conn.ExecContext(t.Context(), q); err != nil {
			t.Fatal(q, err)
		}
	}
	rows, err := sqliteQuery(p, sqliteOptions{BusyTimeout: 100 * time.Millisecond}, "SELECT v FROM t")
	if err != nil || len(rows) != 1 || rows[0][0] != "a" {
		t.Errorf("WAL, a writer busy: %v %v", rows, err)
	}
	conn.ExecContext(t.Context(), "ROLLBACK")
}
