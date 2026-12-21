// Package sqlitedb reads a SQLite database another program keeps (a
// harness's login store, its session list) without changing it: opened
// read-only, queries only, and closed at once. It uses modernc.org/sqlite,
// the pure-Go driver the audit log already links, so it adds nothing to
// the binary.
package sqlitedb

import (
	"database/sql"
	"errors"
	"net/url"
	"path/filepath"
	"strings"

	_ "modernc.org/sqlite" // registers the "sqlite" driver
)

// Options change how the database is opened.
type Options struct {
	// Immutable reads the file as it is on disk, with no locking and
	// without its write-ahead log: for a database another machine writes
	// (a sandbox's, through a shared folder, whose locks the host doesn't
	// see). What's only in the log isn't seen.
	Immutable bool
}

// Query runs one read-only query on the database at path and returns its
// rows, each column as text (NULL as ""). A missing file is an error
// (fs.ErrNotExist): it's never created.
func Query(path string, o Options, query string, args ...any) ([][]string, error) {
	if path == "" {
		return nil, errors.New("sqlitedb: no path")
	}
	q := url.Values{}
	q.Set("mode", "ro")
	if o.Immutable {
		q.Set("immutable", "1")
	}
	q.Add("_pragma", "busy_timeout(2000)")
	q.Add("_pragma", "query_only(1)")
	db, err := sql.Open("sqlite", "file:"+escape(path)+"?"+q.Encode())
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

// escape makes a path safe in a file: URI (the characters SQLite reads
// as the URI's own). A Windows path becomes /C:/dir/file.db, the form
// SQLite's URIs give a drive letter.
func escape(p string) string {
	if filepath.VolumeName(p) != "" {
		p = "/" + filepath.ToSlash(p)
	}
	return strings.NewReplacer("%", "%25", "?", "%3f", "#", "%23").Replace(p)
}
