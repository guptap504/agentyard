package creds

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/sys"
)

// An agent with an API key has a copy of it in the secrets folder
// (secrets/<agent><Auth.KeyFile>), for the proxy that swaps it in. A start
// makes it from where the key is kept, so it needn't outlive its use.

// keyCopies is the list, in the secrets folder, of the copies agentyard
// made there. A file with such a name that isn't in it is the user's own.
const keyCopies = "api-key-copies.json"

const headerSuffix = ".header" // spec.Credential.HeaderFile

// KeyCopy is agentyard's copy of an agent's API key.
type KeyCopy struct {
	Agent string
	File  string
}

// keySuffixes are the harnesses' key files' suffixes, the longest first. Only
// made when it's asked for: every hook starts this program, and has no use for
// it.
var keySuffixes = sync.OnceValue(func() []string {
	var out []string
	for _, a := range harness.All() {
		if f := a.Auth().KeyFile; f != "" {
			out = append(out, f)
		}
	}
	slices.SortFunc(out, func(a, b string) int { return len(b) - len(a) })
	return out
})

// keyAgent is the agent whose key file has this name ("": not a key file).
func keyAgent(name string) string {
	for _, suf := range keySuffixes() {
		if a, ok := strings.CutSuffix(name, suf); ok {
			return a
		}
	}
	return ""
}

// keyList reads the list. With none yet (copies made before agentyard kept
// one), it's the key files of agents agentyard has a state folder of,
// without those in own.
func keyList(home string, own []string) (list []string, there bool, err error) {
	dir := filepath.Join(home, "secrets")
	b, err := os.ReadFile(filepath.Join(dir, keyCopies))
	if err == nil {
		err = json.Unmarshal(b, &list)
		return list, true, err
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return nil, false, err
	}
	des, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, false, err
	}
	for _, de := range des {
		a := keyAgent(de.Name())
		if a == "" || isOneOf(filepath.Join(dir, de.Name()), own) {
			continue
		}
		if st, err := os.Stat(filepath.Join(home, "state", a)); err == nil && st.IsDir() {
			list = append(list, de.Name())
		}
	}
	return list, false, nil
}

// aloneWithKeys runs fn while nobody else changes the list or the copies: a
// copy is made or deleted together with its line in the list, or one made as
// it's deleted would be off the list, and so pass for the user's own.
func aloneWithKeys(home string, fn func() error) error {
	dir := filepath.Join(home, "secrets")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.Join(dir, "."+keyCopies+".lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := sys.LockWithin(f, 5*time.Second, 20*time.Millisecond); err != nil {
		return err
	}
	defer sys.Unlock(f)
	return fn()
}

// editKeyList changes the list, in aloneWithKeys.
func editKeyList(home string, own []string, edit func([]string) []string) error {
	list, there, err := keyList(home, own)
	if err != nil {
		return err
	}
	was := slices.Clone(list)
	list = edit(list)
	if there && slices.Equal(was, list) {
		return nil
	}
	b, err := json.Marshal(append([]string{}, list...))
	if err != nil {
		return err
	}
	return sys.WriteAtomic(filepath.Join(home, "secrets", keyCopies), append(b, '\n'), 0o600)
}

// noteKeyCopy writes down, before the copy is made, that file is one; or,
// when the key is kept in that very file, that it isn't. In aloneWithKeys.
func noteKeyCopy(home, file string, ref config.SecretRef) error {
	name := filepath.Base(file)
	users := isOneOf(file, refFile(ref))
	return editKeyList(home, refFile(ref), func(l []string) []string {
		l = slices.DeleteFunc(l, func(x string) bool { return x == name && users })
		if !users && !slices.Contains(l, name) {
			l = append(l, name)
		}
		return l
	})
}

// isCopy: file is a copy agentyard made.
func isCopy(home, file string) bool {
	list, _, err := keyList(home, nil)
	st, serr := os.Stat(file)
	return err == nil && serr == nil && st.Size() > 0 && slices.Contains(list, filepath.Base(file))
}

// refFile is the file a reference names, if it names one.
func refFile(ref config.SecretRef) []string {
	if ref.Scheme != "file" {
		return nil
	}
	p := ref.Name
	if strings.HasPrefix(p, "~") {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil
		}
		if p, err = config.ExpandPath(p, home); err != nil {
			return nil
		}
	}
	return []string{p}
}

// KeyFiles are the files these agents' API keys are kept in, the user's own.
func KeyFiles(specs []*spec.Spec) []string {
	var out []string
	for _, s := range specs {
		if s.Auth.APIKey != nil {
			out = append(out, refFile(*s.Auth.APIKey)...)
		}
	}
	return out
}

func isOneOf(file string, of []string) bool {
	st, err := os.Stat(file)
	return slices.ContainsFunc(of, func(o string) bool {
		if filepath.Clean(o) == filepath.Clean(file) {
			return true
		}
		ost, oerr := os.Stat(o)
		return err == nil && oerr == nil && os.SameFile(st, ost)
	})
}

// KeyCopies are the copies in the secrets folder, own (KeyFiles) never.
func KeyCopies(home string, own []string) ([]KeyCopy, error) {
	list, _, err := keyList(home, own)
	if err != nil {
		return nil, err
	}
	des, err := os.ReadDir(filepath.Join(home, "secrets"))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	var out []KeyCopy
	for _, de := range des {
		at := filepath.Join(home, "secrets", de.Name())
		key, header := strings.CutSuffix(de.Name(), headerSuffix)
		if a := keyAgent(key); a != "" && (header || slices.Contains(list, key)) && !isOneOf(at, own) {
			out = append(out, KeyCopy{Agent: a, File: at})
		}
	}
	return out, nil
}

// DropKeyCopies deletes the copies that drop says, and returns them.
func DropKeyCopies(home string, own []string, drop func(KeyCopy) bool) ([]KeyCopy, error) {
	all, err := KeyCopies(home, own)
	if err != nil {
		return nil, err
	}
	// drop may take a while (it looks at what runs), so it's asked before.
	all = slices.DeleteFunc(all, func(c KeyCopy) bool { return !drop(c) })
	if len(all) == 0 {
		return nil, nil
	}
	var gone []KeyCopy
	err = aloneWithKeys(home, func() error {
		var errs []error
		for _, c := range all {
			if err := os.Remove(c.File); err != nil && !errors.Is(err, fs.ErrNotExist) {
				errs = append(errs, err)
				continue
			}
			gone = append(gone, c)
		}
		if len(gone) > 0 {
			errs = append(errs, editKeyList(home, own, func(l []string) []string {
				return slices.DeleteFunc(l, func(x string) bool {
					return slices.ContainsFunc(gone, func(c KeyCopy) bool { return filepath.Base(c.File) == x })
				})
			}))
		}
		return errors.Join(errs...)
	})
	return gone, err
}

// OwnKeyCopy reports whether c is what s's current settings have it use.
func OwnKeyCopy(c KeyCopy, s *spec.Spec) bool {
	a, ok := harness.Get(s.Harness)
	return ok && s.Name == c.Agent && s.Auth.Mode == spec.AuthAPIKey && s.Auth.APIKey != nil &&
		strings.TrimSuffix(filepath.Base(c.File), headerSuffix) == s.Name+a.Auth().KeyFile
}

// ListKeyCopies makes the list if there's none, while own still says which
// key files there are the user's.
func ListKeyCopies(home string, own []string) error {
	if _, err := os.Stat(filepath.Join(home, "secrets")); err != nil {
		return nil
	}
	return aloneWithKeys(home, func() error {
		return editKeyList(home, own, func(l []string) []string { return l })
	})
}
