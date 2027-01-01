package luaharness

import (
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	_ "modernc.org/sqlite" // the driver the audit log has too
)

// lookup is a look into a SQLite database that another program keeps: some
// columns of one table, which is all a script can ask (an expression of its
// own could spell a login out).
type lookup struct {
	From    string
	Columns []string
	Filled  []string          // columns that aren't NULL
	Not     map[string]string // columns with another text than this (NULL is "")
	Order   []lookupOrder
	Limit   int
	// Immutable reads the file as it is on disk, with no locking and without
	// its log: for a database that another machine writes, whose locks don't
	// show here. Copy is that with its log, in a copy.
	Immutable, Copy bool
}

type lookupOrder struct {
	By   string
	Down bool
	// Zero: NULL counts as 0.
	Zero bool
}

var (
	columnRE = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,63}$`)
	errBusy  = errors.New("the database is locked by another program")
	errTable = errors.New("no such table")
)

const busyWait = 2 * time.Second

func (l lookup) query() (string, []any, error) {
	for _, n := range append(append([]string{l.From}, l.Columns...), l.Filled...) {
		if !columnRE.MatchString(n) {
			return "", nil, fmt.Errorf("sqlite: %q is no name of a table or column", n)
		}
	}
	what := strings.Join(l.Columns, ", ")
	if what == "" {
		what = "1"
	}
	var q strings.Builder
	q.WriteString("SELECT " + what + " FROM " + l.From)
	var where []string
	var args []any
	for _, n := range l.Filled {
		where = append(where, n+" IS NOT NULL")
	}
	for n, v := range l.Not {
		if !columnRE.MatchString(n) || len(v) > 40 {
			return "", nil, fmt.Errorf("sqlite: %q is no name of a column", n)
		}
		where, args = append(where, "COALESCE("+n+", '') != ?"), append(args, v)
	}
	if len(where) > 0 {
		q.WriteString(" WHERE " + strings.Join(where, " AND "))
	}
	for i, o := range l.Order {
		if !columnRE.MatchString(o.By) {
			return "", nil, fmt.Errorf("sqlite: %q is no name of a column", o.By)
		}
		by := o.By
		if o.Zero {
			by = "COALESCE(" + by + ", 0)"
		}
		if o.Down {
			by += " DESC"
		}
		q.WriteString(map[bool]string{true: " ORDER BY ", false: ", "}[i == 0] + by)
	}
	if l.Limit > 0 {
		q.WriteString(fmt.Sprintf(" LIMIT %d", l.Limit))
	}
	return q.String(), args, nil
}

// rows runs l on the database at path, which it never makes or changes. Each
// column is text, NULL "".
func (l lookup) rows(path string) ([][]string, error) {
	q, args, err := l.query()
	if err != nil {
		return nil, err
	}
	if l.Copy {
		dir, err := os.MkdirTemp("", "agentyard-db-")
		if err != nil {
			return nil, err
		}
		defer os.RemoveAll(dir)
		at := filepath.Join(dir, "copy.db")
		for _, end := range []string{"", "-wal"} {
			b, err := os.ReadFile(path + end)
			if err == nil {
				err = os.WriteFile(at+end, b, 0o600)
			}
			if err != nil {
				return nil, err
			}
		}
		path = at
	}
	out, err := sqliteRows(path, l.Immutable, q, args)
	if err != nil {
		switch s := err.Error(); {
		case strings.Contains(s, "SQLITE_BUSY"), strings.Contains(s, "SQLITE_LOCKED"), strings.Contains(s, "database is locked"), strings.Contains(s, "database table is locked"):
			err = fmt.Errorf("%w (%w)", errBusy, err)
		case strings.Contains(s, "no such table"):
			err = tableError{err}
		}
	}
	return out, err
}

// tableError keeps the driver's words.
type tableError struct{ error }

func (tableError) Is(err error) bool { return err == errTable }

func sqliteRows(path string, immutable bool, query string, args []any) ([][]string, error) {
	if path == "" {
		return nil, fmt.Errorf("sqlite: no path: %w", fs.ErrNotExist)
	}
	q := url.Values{"mode": {"ro"}}
	if immutable {
		q.Set("immutable", "1")
	}
	q.Add("_pragma", fmt.Sprintf("busy_timeout(%d)", busyWait.Milliseconds()))
	q.Add("_pragma", "query_only(1)")
	db, err := sql.Open("sqlite", "file:"+uriPath(path)+"?"+q.Encode())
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
		vals, ptrs := make([]sql.NullString, len(cols)), make([]any, len(cols))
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

// uriPath is p in a file: URI. A drive needs a slash before it.
func uriPath(p string) string {
	if filepath.VolumeName(p) != "" {
		p = "/" + filepath.ToSlash(p)
	}
	return strings.NewReplacer("%", "%25", "?", "%3f", "#", "%23").Replace(p)
}
