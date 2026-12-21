package sqlitedb

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"
)

func TestQueryReadsWithoutChanging(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a?b#c.db") // URI characters in the name
	db, err := sql.Open("sqlite", "file:"+escape(path))
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{"PRAGMA journal_mode=WAL", "CREATE TABLE t (k TEXT, v TEXT)", "INSERT INTO t VALUES ('a', '1'), ('b', NULL)"} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	// Still open: the WAL holds the rows, as a running harness's would.

	rows, err := Query(path, Options{}, "SELECT k, v FROM t ORDER BY k")
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 || rows[0][0] != "a" || rows[0][1] != "1" || rows[1][1] != "" {
		t.Errorf("rows %q", rows)
	}
	if _, err := Query(path, Options{}, "DELETE FROM t"); err == nil {
		t.Error("a write went through")
	}
	if _, err := Query(filepath.Join(t.TempDir(), "none.db"), Options{}, "SELECT 1"); err == nil {
		t.Error("a missing database opened")
	} else if _, serr := os.Stat(filepath.Join(filepath.Dir(path), "none.db")); serr == nil {
		t.Error("a missing database was created")
	}
	if _, err := Query(path, Options{Immutable: true}, "SELECT k FROM t"); err == nil {
		t.Error("immutable saw what's only in the WAL")
	}
	db.Close() // checkpointed into the file
	if rows, err := Query(path, Options{Immutable: true}, "SELECT k FROM t"); err != nil || len(rows) != 2 {
		t.Errorf("immutable: %q %v", rows, err)
	}
}
