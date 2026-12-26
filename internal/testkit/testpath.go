// Package testkit is what tests share. Only tests import it.
//
// Paths (this file): tests written with Unix paths ("/home/me/code") hold
// on Windows too, where an absolute path has a drive: there, they become
// C:\home\me\code. On every other OS nothing changes.
//
// Real VMs (it.go): RequireIT gates the tests that drive a real smolvm, and
// ITHome is the agentyard home they share.
package testkit

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"

	"github.com/guptap504/agentyard/internal/sys"
)

// Windows is whether these tests run on Windows.
const Windows = runtime.GOOS == "windows"

// Abs is p, a Unix absolute path, as this OS writes it: on Windows, on
// the system drive, as config.ExpandPath reads a path with no drive.
func Abs(p string) string {
	if !Windows || !strings.HasPrefix(p, "/") {
		return p
	}
	d := os.Getenv("SystemDrive")
	if len(d) != 2 || d[1] != ':' {
		d = "C:"
	}
	return d + filepath.FromSlash(p)
}

// UnixModes is whether files keep Unix permission bits. Windows keeps
// none (Go reports 0666, or 0444 when read-only): a file's privacy there
// comes from its folder's ACL, and a user's profile is theirs alone.
const UnixModes = !Windows

var (
	drive  = regexp.MustCompile(`(^|[\s'"=:])[A-Za-z]:\\`) // a drive starts a word, or a mount's host side
	quoted = regexp.MustCompile(`'[^']*'`)
	plain  = regexp.MustCompile(`^[A-Za-z0-9_@%+=:,./$~-]+$`) // and $HOME, which goldens write, and RUNNER~1
)

// Unix is a command line or path as it reads on Unix: on Windows, its
// paths lose their drive and their backslashes, and a word quoted only
// for its backslashes loses its quotes ('C:\sm\x' is /sm/x). Tests that
// compare whole command lines run them, and their expectations, through
// it.
func Unix(s string) string {
	if !Windows {
		return s
	}
	s = strings.ReplaceAll(drive.ReplaceAllString(s, `${1}\`), `\`, "/")
	return quoted.ReplaceAllStringFunc(s, func(q string) string {
		if in := q[1 : len(q)-1]; plain.MatchString(in) {
			return in
		}
		return q
	})
}

var backslashes = regexp.MustCompile(`\\+`)

// UnixUnder is s with the paths that start with root (a word such as
// $HOME, standing for a folder) written as on Unix: on Windows, their
// backslashes (doubled in JSON, or more for a file quoted in it) become slashes, and a word quoted only
// for them loses its quotes. The rest of s, escapes and all, stays.
func UnixUnder(s, root string) string {
	if !Windows {
		return s
	}
	under := regexp.MustCompile(`(?:'[^'\s$]*)?` + regexp.QuoteMeta(root) + `(?:\\+[^\s'"\\,;)\]}]+)+'?`) // 'K=$HOME\x' too
	return under.ReplaceAllStringFunc(s, func(w string) string {
		w = backslashes.ReplaceAllString(w, "/")
		if len(w) > 1 && w[0] == '\'' && w[len(w)-1] == '\'' && plain.MatchString(w[1:len(w)-1]) {
			return w[1 : len(w)-1]
		}
		return w
	})
}

// NeedSymlinks skips a test that makes symbolic links where the account
// may not: Windows with Developer Mode off.
func NeedSymlinks(t testing.TB) {
	t.Helper()
	if !Windows {
		return
	}
	if err := os.Symlink("x", filepath.Join(t.TempDir(), "l")); err != nil {
		t.Skip("symbolic links need Developer Mode on Windows:", err)
	}
}

// Sh is a Unix shell: on Windows git's own, which its installer keeps off
// the PATH. A test is skipped where there's none.
func Sh(t testing.TB) string {
	t.Helper()
	sh, err := exec.LookPath("sh")
	if err != nil {
		core, _ := sys.Command("git", "--exec-path").Output()
		if sh, err = exec.LookPath(filepath.Join(strings.TrimSpace(string(core)), "..", "..", "..", "usr", "bin", "sh.exe")); err != nil {
			t.Skip("no sh")
		}
	}
	return sh
}

// ShortDir is a temp folder, removed after the test, with a path short
// enough for a Unix socket in it: macOS caps a socket's path at 104
// bytes, and t.TempDir() is long.
func ShortDir(t testing.TB) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "ay")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return dir
}
