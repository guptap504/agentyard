// Package store is what differs when Windows installed agentyard from the
// Microsoft Store, as an MSIX package. Any other install, and any other
// system, has no Package, and nothing here does anything.
//
// A package's folder is read-only, has the version in its name, and goes when
// the Store updates it, with every program that runs from it. What a packaged
// program itself writes to AppData goes to a private place, away from what
// the user's other programs see. So the app alone runs from the package. The
// agentyard command, with all it starts (the daemon, agents, their hooks and
// tools), runs from a copy in ~/.agentyard/app: one path for good, that an
// update leaves running, and outside the package, since a program that a
// packaged one starts is not packaged unless it's asked for.
package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/guptap504/agentyard/internal/browsercheck"
	"github.com/guptap504/agentyard/internal/sys"
)

// Package is a Store package: this program's own, or the one a copy is of.
type Package struct {
	FullName string `json:"fullName"` // name, version, architecture, publisher
	Family   string `json:"family"`   // the same for every version
}

// Dir is where the copy of the command is: one for the user, whichever
// agentyard home it works on.
func Dir(userHome string) string { return filepath.Join(userHome, ".agentyard", "app") }

// files are the copy's: the command, and what it looks for beside itself, the
// builds of it for VMs and Linux machines and the browser's program. The
// command is the last, so that one that's new finds the others new.
var files = []string{
	browsercheck.Library,
	filepath.Join("linux-amd64", "agentyard"),
	filepath.Join("linux-arm64", "agentyard"),
	command,
}

const (
	command = "agentyard.exe"
	stamp   = "package.json" // the Package the copy is of, written last
)

// Command is the path to run the agentyard command from, given where it is
// now: exe itself, or in a Store package its copy, made or brought up to date
// first.
func Command(exe, userHome string) (string, error) {
	p, ok := Current()
	if !ok {
		return exe, nil
	}
	return copied(p, filepath.Dir(exe), Dir(userHome))
}

// copied has dir hold the command of package p, whose files are in from.
func copied(p Package, from, dir string) (string, error) {
	exe := filepath.Join(dir, command)
	if upToDate(p, dir) {
		return exe, nil
	}
	fail := func(err error) (string, error) {
		return "", fmt.Errorf("copying agentyard out of its Microsoft Store package to %s: %w", dir, err)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fail(err)
	}
	lock, err := os.OpenFile(filepath.Join(dir, ".lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return fail(err)
	}
	defer lock.Close()
	if err := sys.LockWithin(lock, time.Minute, 50*time.Millisecond); err != nil {
		return fail(err)
	}
	if upToDate(p, dir) { // another did it meanwhile
		return exe, nil
	}
	// Copied first, all of it, so that a full disk changes nothing.
	for _, f := range files {
		if err := copyFile(filepath.Join(from, f), filepath.Join(dir, f)+".new"); err != nil {
			return fail(err)
		}
	}
	for _, f := range files {
		if err := swap(filepath.Join(dir, f)); err != nil {
			return fail(err)
		}
	}
	b, err := json.Marshal(p)
	if err != nil {
		return fail(err)
	}
	if err := sys.WriteAtomic(filepath.Join(dir, stamp), append(b, '\n'), 0o600); err != nil {
		return fail(err)
	}
	return exe, nil
}

func upToDate(p Package, dir string) bool {
	if have, ok := readStamp(dir); !ok || have != p {
		return false
	}
	for _, f := range files {
		if _, err := os.Stat(filepath.Join(dir, f)); err != nil {
			return false
		}
	}
	return true
}

func readStamp(dir string) (p Package, ok bool) {
	b, err := os.ReadFile(filepath.Join(dir, stamp))
	return p, err == nil && json.Unmarshal(b, &p) == nil && p.Family != ""
}

func copyFile(from, to string) error {
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	if err := os.MkdirAll(filepath.Dir(to), 0o700); err != nil {
		return err
	}
	out, err := os.OpenFile(to, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	return errors.Join(err, out.Close())
}

// swap puts <path>.new in path's place. Windows replaces no program that
// runs, but lets it be moved, so the old one goes aside, and is deleted at a
// later swap, once nothing runs it.
func swap(path string) error {
	dir, name := filepath.Split(path)
	aside := "." + name + ".old-"
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), aside) {
			_ = os.Remove(filepath.Join(dir, e.Name()))
		}
	}
	old := filepath.Join(dir, aside+strconv.FormatInt(time.Now().UnixNano(), 10))
	switch err := os.Rename(path, old); {
	case errors.Is(err, os.ErrNotExist):
		old = ""
	case err != nil:
		return err
	}
	if err := sys.ReplaceFile(path+".new", path); err != nil {
		if old != "" {
			err = errors.Join(err, os.Rename(old, path))
		}
		return err
	}
	if old != "" {
		_ = os.Remove(old) // unless it runs
	}
	return nil
}

// CopyOf is the package that exe is a copy of.
func CopyOf(exe string) (Package, bool) {
	if !strings.EqualFold(filepath.Base(exe), command) {
		return Package{}, false
	}
	return readStamp(filepath.Dir(exe))
}

// Removal is how WaitRemoved looks (the tests' is faster).
type Removal struct {
	Every     time.Duration
	Times     int
	Installed func(family string) (bool, error)
}

// Look asks once a minute, and believes it the third time: an update may take
// the old version away before the new one is there.
var Look = Removal{time.Minute, 3, installed}

// WaitRemoved waits until the package isn't installed for this user any more.
// Its uninstall is Windows' alone, which runs nothing of ours. False: ctx
// ended first.
func (r Removal) WaitRemoved(ctx context.Context, p Package) bool {
	t := time.NewTicker(r.Every)
	defer t.Stop()
	for gone := 0; gone < r.Times; {
		select {
		case <-ctx.Done():
			return false
		case <-t.C:
		}
		if in, err := r.Installed(p.Family); err != nil || in {
			gone = 0
		} else {
			gone++
		}
	}
	return true
}
