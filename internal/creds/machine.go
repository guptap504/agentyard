package creds

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/harness"
)

// Two logins of one harness. In a space (config.Space) on someone's machine
// agents use the logins of the computer that dials it. The machine's own
// login, which is its owner's, is used only for an agent whose settings name
// it (auth mode "reuse" there), and is kept apart from the other: under a
// name of its own among the sources, and in files of its own, so that no
// agent gets the one for the other, nor either when the other is missing.

const (
	ofMachine     = "@machine"
	machinePrefix = "machine-"
)

// OfMachine names a harness's login on this machine itself, where Sources
// tells it from the forwarded one.
func OfMachine(name string) string { return name + ofMachine }

// nameOf is the harness a source is for, and whether it's OfMachine's.
func nameOf(name string) (string, bool) { return strings.CutSuffix(name, ofMachine) }

// AdapterOf is the harness of a source's name.
func AdapterOf(name string) (harness.Adapter, bool) {
	h, _ := nameOf(name)
	return harness.Get(h)
}

// StoreNamed is StoreOf for a source's name.
func StoreNamed(home, name string) Store {
	h, machine := nameOf(name)
	a, ok := harness.Get(h)
	if !ok {
		return Store{Harness: h}
	}
	st := StoreOf(home, a)
	if machine && st.Token != "" {
		st.Token = MachineFile(st.Token)
		st.Meta = st.Token + ".meta.json"
	}
	return st
}

// MachineFile is the file of the machine's own login, by the other's.
func MachineFile(token string) string {
	return filepath.Join(filepath.Dir(token), machinePrefix+filepath.Base(token))
}

// MachineID is MachineFile for a swap proxy's binding, named after the file.
func MachineID(id string) string { return machinePrefix + id }

// SourcesIn are the logins agents in home get, from the machine's own and
// the forwarded ones: the first of the two, or in a space each by itself.
func SourcesIn(home string, own map[string]Source, forwarded func(harness.Adapter) Source) map[string]Source {
	out := map[string]Source{}
	space := config.SpaceID(home) != ""
	for _, a := range harness.All() {
		switch name := a.Info().Name; {
		case own[name] == nil:
		case space:
			out[name], out[OfMachine(name)] = forwarded(a), own[name]
		default:
			out[name] = Fallback{own[name], forwarded(a)}
		}
	}
	return out
}

// accountOf is the account a login file is of, in the store st.
func accountOf(st Store, file string) (string, bool) {
	if st.Token == "" {
		return "", false
	}
	if file == st.Token {
		return "", true
	}
	acct, ok := strings.CutPrefix(file, st.Token+".")
	return acct, ok && ValidAccount(acct)
}

// StoreAt is the store of the login file a plan binds.
func StoreAt(file, account string) Store {
	return Store{Account: account, Token: file, Meta: file + ".meta.json"}
}

// DropMachine deletes the copies here of the machine's own login of a
// harness.
func DropMachine(home, name string) error {
	st := StoreNamed(home, OfMachine(name))
	if st.Token == "" {
		return nil
	}
	var errs []error
	for _, s := range append([]Store{st}, accountStores(st)...) {
		for _, p := range []string{s.Token, s.Meta, s.Token + headerSuffix} {
			if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
				errs = append(errs, err)
			}
		}
	}
	return errors.Join(errs...)
}
