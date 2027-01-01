package luaharness

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"slices"
	"strconv"

	"github.com/guptap504/agentyard/internal/harness"
)

// Files are all of the plugin's, by name.
func (a *Adapter) Files() (map[string][]byte, error) {
	es, err := fs.ReadDir(a.files, ".")
	if err != nil {
		return nil, err
	}
	out := map[string][]byte{}
	for _, e := range es {
		if e.IsDir() {
			continue
		}
		if out[e.Name()], err = fs.ReadFile(a.files, e.Name()); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// Version is the one the script says, and API what it needs of agentyard (-1:
// it says none). Nothing is run for them.
func (a *Adapter) Version() int { return a.said(versionRE) }
func (a *Adapter) API() int     { return a.said(apiRE) }

// Script is which one it is: its version, and the start of the hash of all its
// files ("": it can't be read).
func (a *Adapter) Script() string {
	a.which.Do(func() {
		if files, err := a.Files(); err == nil && files[a.name+".lua"] != nil {
			a.script = Key(strconv.Itoa(max(a.Version(), 0)), Fingerprint(files))
		}
	})
	return a.script
}

// Named is a, whose Script is called script.
func (a *Adapter) Named(script string) *Adapter {
	a.which.Do(func() { a.script = script })
	return a
}

// Key names one script of a harness: its version, and the start of its
// Fingerprint.
func Key(version, fingerprint string) string { return version + "-" + fingerprint[:12] }

// Fingerprint is the hash of a plugin's files, with their names.
func Fingerprint(files map[string][]byte) string {
	sums := map[string]string{}
	for name, b := range files {
		sum := sha256.Sum256(b)
		sums[name] = hex.EncodeToString(sum[:])
	}
	return FingerprintOf(sums)
}

// FingerprintOf is Fingerprint of files by their SHA-256, in hex.
func FingerprintOf(sums map[string]string) string {
	h := sha256.New()
	for _, name := range slices.Sorted(maps.Keys(sums)) {
		fmt.Fprintf(h, "%s\x00%s\n", name, sums[name])
	}
	return hex.EncodeToString(h.Sum(nil))
}

// Check says what keeps the plugin from being used beside others, by name: it
// doesn't load, it doesn't do all that a harness does, or something in it is
// another's.
func (a *Adapter) Check(others map[string]harness.Adapter) error {
	if err := a.Load(); err != nil {
		return err
	}
	if a.declared.Version < 1 {
		return errors.New("its script says no version: connector { version = 1, … }")
	}
	in := a.Info()
	if in.Name != a.name || in.Binary == "" || in.Label == "" || in.Short == "" {
		return errors.New("info needs its name, label, short and binary")
	}
	if _, err := a.Install(harness.InstallInput{}); err != nil {
		return fmt.Errorf("install: %w", err)
	}
	if err := a.declared.apart(a.name, others); err != nil {
		return err
	}
	for _, name := range slices.Sorted(maps.Keys(others)) {
		if name == a.name {
			continue
		}
		o := others[name].Info()
		for _, f := range []struct{ what, mine, its string }{
			{"program", in.Binary, o.Binary}, {"label", in.Label, o.Label}, {"short name", in.Short, o.Short},
			{"app's name in its status", a.static.Status.OSCApp, others[name].Status().OSCApp},
		} {
			if f.mine != "" && f.mine == f.its {
				return fmt.Errorf("its %s is %q, which is %s's", f.what, f.mine, cmp.Or(o.Label, name))
			}
		}
	}
	return nil
}
