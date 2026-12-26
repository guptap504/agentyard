// SQLite: sqliteQuery reads a SQLite database another program keeps (a
// harness's login store, its session list) without changing it: opened
// read-only, queries only, and closed at once. It uses modernc.org/sqlite,
// the pure-Go driver the audit log already links, so it adds nothing to
// the binary.

package opencode

import (
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite" // registers the "sqlite" driver
)

// sqliteOptions change how the database is opened.
type sqliteOptions struct {
	// Immutable reads the file as it is on disk, with no locking and
	// without its write-ahead log: for a database another machine writes
	// (a sandbox's, through a shared folder, whose locks the host doesn't
	// see). What's only in the log isn't seen.
	Immutable bool
	// BusyTimeout is how long a read waits for another program's write
	// lock (default 2 s); past it the error is ErrBusy.
	BusyTimeout time.Duration
}

// errSQLiteBusy means the database stayed locked by another program (its
// writer) past the busy timeout: distinct from a missing table or row,
// so a caller can say the store is busy rather than empty.
var errSQLiteBusy = errors.New("the database is locked by another program")

// sqliteError wraps SQLite's busy and locked errors in ErrBusy.
func sqliteError(err error) error {
	if err == nil {
		return nil
	}
	s := err.Error()
	if strings.Contains(s, "SQLITE_BUSY") || strings.Contains(s, "SQLITE_LOCKED") || strings.Contains(s, "database is locked") || strings.Contains(s, "database table is locked") {
		return fmt.Errorf("%w (%v)", errSQLiteBusy, err)
	}
	return err
}

// sqliteQuery runs one read-only query on the database at path and returns its
// rows, each column as text (NULL as ""). A missing file is an error
// (fs.ErrNotExist): it's never created.
func sqliteQuery(path string, o sqliteOptions, query string, args ...any) ([][]string, error) {
	rows, err := sqliteQueryOnce(path, o, query, args...)
	return rows, sqliteError(err)
}

func sqliteQueryOnce(path string, o sqliteOptions, query string, args ...any) ([][]string, error) {
	if path == "" {
		return nil, errors.New("sqlitedb: no path")
	}
	q := url.Values{}
	q.Set("mode", "ro")
	if o.Immutable {
		q.Set("immutable", "1")
	}
	wait := o.BusyTimeout
	if wait <= 0 {
		wait = 2 * time.Second
	}
	q.Add("_pragma", fmt.Sprintf("busy_timeout(%d)", wait.Milliseconds()))
	q.Add("_pragma", "query_only(1)")
	db, err := sql.Open("sqlite", "file:"+sqliteEscape(path)+"?"+q.Encode())
	if err != nil {
		return nil, err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	rows, err := db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	var out [][]string
	for rows.Next() {
		vals := make([]sql.NullString, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return nil, err
		}
		row := make([]string, len(cols))
		for i, v := range vals {
			row[i] = v.String
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

// sqliteEscape makes a path safe in a file: URI (the characters SQLite reads
// as the URI's own). A Windows path becomes /C:/dir/file.db, the form
// SQLite's URIs give a drive letter.
func sqliteEscape(p string) string {
	if filepath.VolumeName(p) != "" {
		p = "/" + filepath.ToSlash(p)
	}
	return strings.NewReplacer("%", "%25", "?", "%3f", "#", "%23").Replace(p)
}
