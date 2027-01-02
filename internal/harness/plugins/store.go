package plugins

import (
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/harness/luaharness"
	"github.com/guptap504/agentyard/internal/harness/scripts"
	"github.com/guptap504/agentyard/internal/pluginindex"
	"github.com/guptap504/agentyard/internal/sys"
)

// Folder is where a home keeps the plugins it got, a folder for each harness
// and in it one for each version: <version>-<the start of its files' hash>.
// It's written whole or not at all, and never changed: what's in it is what
// its name says, or it isn't used. No agent can reach it.
const Folder = "harnesses"

// Dir is the folder of one plugin in base, a home or what sandboxes see of it.
func Dir(base, name, script string) string { return filepath.Join(base, Folder, name, script) }

// A script's name is its version, of numbers and dots, and its hash. One of a
// folder being worked on has the time it was changed after the version.
var scriptRE = regexp.MustCompile(`^[0-9]{1,9}(\.[0-9]{1,12})?-[0-9a-f]{12}$`)

// IsScript reports whether s can name a script (harness.ScriptOf).
func IsScript(s string) bool { return scriptRE.MatchString(s) }

// own are the plugins agentyard comes with, by name.
var own = sync.OnceValue(func() map[string]*luaharness.Adapter {
	out := map[string]*luaharness.Adapter{}
	for _, a := range scripts.All() {
		a.Others = harness.ByName
		out[a.Name()] = a
	}
	return out
})

// Own is the plugin of name that agentyard comes with (nil: none).
func Own(name string) *luaharness.Adapter { return own()[name] }

// Open reads one that's kept in base. What's damaged, or needs a newer
// agentyard, is an error.
func Open(base, name, script string) (*luaharness.Adapter, error) {
	if !pluginindex.IsName(name) || !IsScript(script) {
		return nil, fmt.Errorf("%.80q is no plugin of %.40q", script, name)
	}
	files, err := readFiles(Dir(base, name, script))
	if err != nil {
		return nil, err
	}
	if fp := luaharness.Fingerprint(files); !strings.HasSuffix(script, "-"+fp[:12]) {
		return nil, fmt.Errorf("the plugin of %s here, %s, isn't what it was", name, script)
	}
	a := luaharness.New(name, luaharness.MemFS(files)).Named(script)
	if a.API() > luaharness.API {
		return nil, ErrNewer
	}
	a.Others = harness.ByName
	return a, nil
}

func readFiles(dir string) (map[string][]byte, error) {
	des, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	if len(des) > maxFiles {
		return nil, fmt.Errorf("there are %d files in it", len(des))
	}
	out := map[string][]byte{}
	for _, de := range des {
		if !de.Type().IsRegular() {
			return nil, fmt.Errorf("%s in it is no file", de.Name())
		}
		if fi, err := de.Info(); err != nil || fi.Size() > maxFile {
			return nil, fmt.Errorf("%s in it can't be read, or is too long", de.Name())
		}
		if out[de.Name()], err = sys.ReadAtomic(filepath.Join(dir, de.Name())); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// Keep puts a plugin's files in base, and gives the name of the script. What's
// there already, whole, is left as it is.
func Keep(base, name, script string, files map[string][]byte) error {
	if !pluginindex.IsName(name) || !IsScript(script) {
		return fmt.Errorf("%.80q is no plugin of %.40q", script, name)
	}
	dir := Dir(base, name, script)
	whole := func() bool {
		have, err := readFiles(dir)
		return err == nil && luaharness.Fingerprint(have) == luaharness.Fingerprint(files)
	}
	if whole() {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
		return err
	}
	tmp, err := os.MkdirTemp(filepath.Dir(dir), newPrefix)
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	if err := os.Chmod(tmp, 0o755); err != nil { // a sandbox's user reads it too
		return err
	}
	for n, b := range files {
		if err := writeSynced(filepath.Join(tmp, n), b); err != nil {
			return err
		}
	}
	for try := range 20 {
		// What's in the way is damaged, or another program's that was just
		// written.
		if err = os.Rename(tmp, dir); err == nil || whole() {
			return nil
		}
		if try == 0 || errors.Is(err, fs.ErrExist) {
			_ = os.RemoveAll(dir)
		}
		time.Sleep(time.Duration(try+1) * 10 * time.Millisecond) // Windows: one that's read can't be replaced just then, nor moved
	}
	return err
}

// newPrefix begins the name of a folder that's being written.
const newPrefix = ".new-"

func writeSynced(p string, b []byte) error {
	f, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	return errors.Join(err, f.Sync(), f.Close())
}

// Drop removes the plugins of name in base that aren't in keep, and what a
// program that was stopped left half written.
func Drop(base, name string, keep []string) {
	if !pluginindex.IsName(name) {
		return
	}
	dir := filepath.Join(base, Folder, name)
	des, _ := os.ReadDir(dir)
	for _, de := range des {
		old := false
		if strings.HasPrefix(de.Name(), newPrefix) {
			fi, err := de.Info()
			old = err == nil && time.Since(fi.ModTime()) > time.Hour
		}
		if old || IsScript(de.Name()) && !slices.Contains(keep, de.Name()) {
			_ = os.RemoveAll(filepath.Join(dir, de.Name()))
		}
	}
}

// ---- what this process uses

// home is the one whose plugins this process uses ("": only its own).
var home atomic.Pointer[string]

// Use has this process find plugins in h, the agentyard home.
func Use(h string) {
	home.Store(&h)
	harness.SetPast(func(name, script string) (harness.Adapter, bool) {
		if o := Own(name); o != nil && o.Script() == script {
			return o, true
		}
		a, err := Open(h, name, script)
		if err != nil {
			return nil, false
		}
		return a, true
	})
}

// came is the repository that the plugin in use of each harness is from.
var came sync.Map

// Came says that name's is from the repository from, "" for agentyard's own.
func Came(name, from string) { came.Store(name, from) }

func cameFrom(name string) string {
	from, _ := came.Load(name)
	s, _ := from.(string)
	return s
}

func base() string {
	if h := home.Load(); h != nil {
		return *h
	}
	return ""
}

// Take has this process use one script of the harness name from now on, "" for
// the one agentyard comes with. Agents that were started with another go on
// with that (harness.At).
func Take(name, script string) error {
	if script == "" {
		o := Own(name)
		if o == nil {
			return fmt.Errorf("agentyard comes with no plugin of %q", name)
		}
		if cur, ok := harness.Get(name); !ok || cur != harness.Adapter(o) {
			harness.Put(name, o)
		}
		return nil
	}
	cur, _ := harness.Get(name)
	if cur != nil && harness.ScriptOf(cur) == script {
		return nil
	}
	a, _ := harness.At(name, script)
	if a == nil || harness.ScriptOf(a) != script {
		_, err := Open(base(), name, script)
		return cmp.Or(err, fmt.Errorf("the plugin of %s, %s, isn't here", name, script))
	}
	if l, ok := a.(*luaharness.Adapter); ok {
		if err := l.Load(); err != nil { // an agentyard it isn't for
			return err
		}
	}
	harness.Put(name, a)
	return nil
}

// Gone has there be a harness name whose plugin was lost and that agentyard
// doesn't come with, so that an agent that has it says that, and nothing else
// of the user's is refused for it.
func Gone(name string) {
	if _, ok := harness.Get(name); !ok && pluginindex.IsName(name) {
		harness.Put(name, luaharness.New(name, luaharness.MemFS{}))
	}
}

// Has reports whether a script is here. Whether it's whole shows when it's
// taken.
func Has(name, script string) bool {
	if o := Own(name); o != nil && o.Script() == script {
		return true
	}
	if !pluginindex.IsName(name) || !IsScript(script) {
		return false
	}
	_, err := os.Stat(filepath.Join(Dir(base(), name, script), name+".lua"))
	return err == nil
}

// At puts a in h if it isn't there, and gives its folder ("": it's no plugin).
func At(h string, a harness.Adapter) (string, error) {
	l, ok := a.(*luaharness.Adapter)
	if !ok || l.Script() == "" {
		return "", nil
	}
	files, err := l.Files()
	if err == nil {
		err = Keep(h, l.Name(), l.Script(), files)
	}
	return Dir(h, l.Name(), l.Script()), err
}

// UseDir has this process use the plugin in the folder dir, as At gave it: to
// try it.
func UseDir(dir string) error {
	name, script := filepath.Base(filepath.Dir(dir)), filepath.Base(dir)
	a, err := Open(filepath.Dir(filepath.Dir(filepath.Dir(dir))), name, script)
	if err != nil {
		return err
	}
	harness.Put(name, a)
	return nil
}

// ---- what an agent was started with

// startedFile, in an agent's state folder, says which plugin it was started
// with: its hooks and its MCP server, programs of their own in its sandbox,
// read it there. An agent can write to it, and gains nothing: what it names is
// run as the agent, where the agent is.
const startedFile = "agentyard-plugin"

// Started has the hooks of an agent that's started now use a, whichever comes
// into use while it runs. root is its state folder and h the home. For one in
// a sandbox, guest is the folder of h that it has agentyard's own program in,
// and see what that's called there.
func Started(root *os.Root, h, guest, see string, a harness.Adapter) error {
	dir, err := At(h, a)
	if err == nil && guest != "" {
		dir, err = At(guest, a)
	} else {
		see = h
	}
	if err != nil {
		return fmt.Errorf("its plugin: %w", err)
	}
	if dir == "" {
		if err := root.Remove(startedFile); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	}
	return sys.WriteAtomicIn(root, startedFile, []byte(filepath.Base(filepath.Dir(dir))+"\n"+filepath.Base(dir)+"\n"+see+"\n"), 0o644)
}

// UseStarted has this process, a hook or an MCP server of an agent, use the
// plugin the agent was started with. state is its state folder. With none
// there, or one that can't be read, what agentyard comes with is used.
func UseStarted(state string) error {
	b, err := sys.ReadAtomic(filepath.Join(state, startedFile))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	f := strings.Split(string(b), "\n")
	if len(f) < 3 || !filepath.IsAbs(f[2]) {
		return fmt.Errorf("%s says nothing", startedFile)
	}
	if o := Own(f[0]); o != nil && o.Script() == f[1] {
		return Take(f[0], "")
	}
	a, err := Open(f[2], f[0], f[1])
	if err != nil {
		return err
	}
	harness.Put(f[0], a)
	return nil
}
