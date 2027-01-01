package backup

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/guptap504/agentyard/internal/a2a"
	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/schedule"
	"github.com/guptap504/agentyard/internal/sys"
)

// An import takes the place of the settings that are here: agents, machines
// and links. It isn't added to them, as two lists that both name a "web" have
// no right answer. What was there is kept in <home>/replaced/<when>.
//
// The id. A machine keeps what's this computer's in ~/.agentyard-<id>, and
// lets in who has that id. So a computer that was erased, or a new one in its
// place, takes the id of the backup and finds its agents there again. But two
// computers in use with one id throw each other's links out in turns: the
// second one keeps an id of its own, and each machine has to let it in once
// (agentyard host add, or Update in the app), after which both have the same
// agents there.

// Plan is what an import would do, to show before it's done.
type Plan struct {
	Manifest
	// SameID: this computer has that id already, so there's nothing to
	// choose. TakeID is the choice to begin with: yes, unless this one's own
	// is known to a machine by now.
	SameID, TakeID bool
	Agents         []Agent
	Machines       []string // that this computer dials
	// Going are the agents and machines here that aren't in the backup.
	Going, GoingMachines []string
	// Running are this computer's agents that run now, which goes on.
	Running []string
	Moved   []config.Moved
	// Again is what the user has to give again: what was left out, and keys
	// that mesh.yaml only says the place of.
	Again []string
	// Broken is why the mesh.yaml here can't be read, if it can't.
	Broken string
}

// Agent is one in the backup.
type Agent struct {
	Address string
	Folder  string // on this computer, "" for one elsewhere
	Missing bool   // the folder isn't there
}

// Plan works out what importing b into home does. It changes nothing.
func (b *Backup) Plan(home, userHome string) (Plan, error) {
	p := Plan{Manifest: b.Manifest}
	path := config.MeshFile(home)
	now, err := config.ReadMeshText(path)
	if err != nil {
		return p, err
	}
	here, err := config.ParseMeshAt(path, now, userHome)
	if err != nil {
		p.Broken, here = err.Error(), &config.Mesh{}
	}
	m, _, still, moved, err := b.meshFor(path, userHome, now, false)
	if err != nil {
		return p, err
	}
	p.Moved = moved
	for _, l := range still {
		p.Again = append(p.Again, l.String())
	}
	p.Again = append(p.Again, keys(m, here, home)...)
	for _, x := range m.Projects {
		a := Agent{Address: x.Address().String()}
		if x.Host == "" {
			fi, err := os.Stat(x.Path)
			a.Folder, a.Missing = config.AbbrevPath(x.Path, userHome), err != nil || !fi.IsDir()
		}
		p.Agents = append(p.Agents, a)
	}
	for _, o := range m.Folderless {
		p.Agents = append(p.Agents, Agent{Address: o.Name})
	}
	for _, h := range m.Hosts {
		if h.Dials() {
			p.Machines = append(p.Machines, h.Name)
		}
	}
	for _, n := range addresses(here) {
		if !slices.ContainsFunc(p.Agents, func(a Agent) bool { return a.Address == n }) {
			p.Going = append(p.Going, n)
		}
	}
	used := false
	for _, h := range here.Hosts {
		used = used || h.Dials()
		if h.Dials() && m.Host(h.Name) == nil {
			p.GoingMachines = append(p.GoingMachines, h.Name)
		}
	}
	mine := idHere(home)
	p.SameID = mine == b.ID()
	p.TakeID = p.SameID || mine == "" || !used
	return p, nil
}

// addresses are m's agents.
func addresses(m *config.Mesh) (out []string) {
	for _, p := range m.Projects {
		out = append(out, p.Address().String())
	}
	for _, o := range m.Folderless {
		out = append(out, o.Name)
	}
	return out
}

// idHere is the id home has, "" for none: it isn't made for the asking.
func idHere(home string) string {
	if _, err := os.Stat(filepath.Join(home, idFile)); err != nil {
		return ""
	}
	id, _ := config.ID(home)
	return id
}

// meshFor is the backup's mesh.yaml for this computer, whose own is now.
func (b *Backup) meshFor(path, userHome string, now []byte, second bool) (m *config.Mesh, text []byte, still []config.LeftOut, moved []config.Moved, err error) {
	const file = "the backup's " + meshFile
	text, still, moved, err = config.CarryIn(file, b.files[meshFile], now, b.LeftOut, userHome, second)
	if err == nil {
		m, err = config.ParseMesh(file, text, userHome)
	}
	if err != nil {
		return nil, nil, nil, nil, fmt.Errorf("agentyard here can't use it, as it is:\n%w", err)
	}
	return m, text, still, moved, nil
}

// keys are the API keys m says the place of, where they aren't known to be:
// not in here's mesh either.
func keys(m, here *config.Mesh, home string) []string {
	type kept struct{ of, ref string }
	all := func(m *config.Mesh) (out []kept) {
		add := func(of string, l config.Layer) {
			for h, a := range l.Auth.V {
				switch a.APIKey.Scheme {
				case "file", "env", "keychain":
					out = append(out, kept{of + ": the API key for " + h, a.APIKey.String()})
				}
			}
		}
		add("defaults", m.Defaults)
		for _, p := range m.Projects {
			add(p.Address().String(), p.Overrides)
		}
		for _, o := range m.Folderless {
			add(o.Name, o.Overrides)
		}
		if m.A2A == nil {
			return out
		}
		if t := m.A2A.Token; t != nil {
			out = append(out, kept{"a2a: the token", t.String()})
		} else {
			out = append(out, kept{"a2a: the token", "file:" + a2a.TokenFile(home)})
		}
		for _, c := range m.A2A.Clients {
			if c.Token != nil {
				out = append(out, kept{"a2a: the token of " + c.Name, c.Token.String()})
			}
		}
		return out
	}
	known := all(here)
	var out []string
	for _, k := range all(m) {
		ref, _ := config.ParseSecretRef(k.ref)
		at := ref.Name
		if ref.Scheme == "file" {
			at, _ = config.ExpandPath(ref.Name, m.Home)
		}
		if ref.Scheme == "file" && isFile(at) || ref.Scheme == "env" && os.Getenv(at) != "" || slices.Contains(known, k) {
			continue
		}
		out = append(out, k.of+", in "+ref.Scheme+":"+config.AbbrevPath(ref.Name, m.Home))
	}
	slices.Sort(out)
	return out
}

func isFile(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.Mode().IsRegular()
}

// Done is what an import did.
type Done struct {
	Kept string // the folder with what it replaced, "" when there was nothing
	// Restart: a daemon that runs has to begin anew to take it all up. It
	// follows mesh.yaml by itself, and reads the rest as it starts.
	Restart bool
}

// Import puts the backup in place of home's settings. takeID: this computer
// takes the place of the one it's from. app is the app's choices as they are,
// to keep with the rest.
//
// mesh.yaml, written last, is what makes it so. All else is on the disk by
// then under other names, so that nothing but a few renames is left to go
// wrong, and an error undoes those.
func (b *Backup) Import(home, userHome string, takeID bool, app []byte, now time.Time) (done Done, err error) {
	next := map[string][]byte{}
	for name := range tidy {
		next[name] = b.files[name]
	}
	if raw := b.files[schedule.File]; raw != nil { // without any, those here stay
		next[schedule.File] = raw
	}
	if takeID {
		next[idFile] = []byte(b.ID() + "\n")
	}
	staged := func(name string) string { return filepath.Join(home, "."+name+".import") }
	defer func() {
		for name := range next {
			_ = os.Remove(staged(name))
		}
	}()
	for name, data := range next {
		if err := sys.WriteAtomic(staged(name), data, 0o600); err != nil {
			return done, fmt.Errorf("nothing was imported: %w", err)
		}
	}
	var put []string // of next, in place
	undo := func() error {
		var errs []error
		for _, name := range put {
			was, at := filepath.Join(done.Kept, name), filepath.Join(home, name)
			if done.Kept != "" && isFile(was) {
				errs = append(errs, sys.ReplaceFile(was, at))
			} else { // there was none
				errs = append(errs, os.Remove(at))
			}
		}
		if err := errors.Join(errs...); err != nil {
			return fmt.Errorf("putting back what was there: %w (it's in %s)", err, done.Kept)
		}
		put = nil
		if done.Kept != "" {
			_ = os.RemoveAll(done.Kept)
		}
		return nil
	}
	path := config.MeshFile(home)
	err = config.ReplaceMeshFile(path, func(was []byte) ([]byte, error) {
		if len(put) > 0 {
			return nil, errors.New("mesh.yaml changed meanwhile: import it again")
		}
		_, text, _, _, err := b.meshFor(path, userHome, was, !takeID && idHere(home) != b.ID())
		if err != nil {
			return nil, err
		}
		if done, err = keep(home, was, app, next, now); err != nil {
			return nil, fmt.Errorf("keeping what's there now: %w", err)
		}
		for name := range next {
			if err := replace(staged(name), filepath.Join(home, name)); err != nil {
				return nil, err
			}
			put = append(put, name)
		}
		return text, nil
	})
	if err != nil {
		if uerr := undo(); uerr != nil {
			return Done{}, errors.Join(err, uerr)
		}
		return Done{}, fmt.Errorf("nothing was imported: %w", err)
	}
	return done, nil
}

var replace = sys.ReplaceFile // a test has it fail

// keep copies what next and a new mesh.yaml replace to a folder of its own.
func keep(home string, mesh, app []byte, next map[string][]byte, now time.Time) (done Done, err error) {
	old := map[string][]byte{}
	if mesh != nil {
		old[meshFile] = mesh
	}
	for name, data := range next {
		b, err := os.ReadFile(filepath.Join(home, name))
		switch {
		case errors.Is(err, fs.ErrNotExist):
			b = nil
		case err != nil:
			return done, err
		default:
			old[name] = b
		}
		if tidied := tidy[name]; tidied != nil {
			if b, err = tidied(b); err != nil { // none is an empty one
				b, _ = tidied([]byte("null"))
			}
		} else if name == schedule.File {
			b, _ = schedule.Carry(b)
		}
		done.Restart = done.Restart || string(b) != string(data)
	}
	if len(old) == 0 {
		return done, nil
	}
	if app != nil {
		old[appFile] = app
	}
	dir := filepath.Join(home, "replaced")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return done, err
	}
	for i := 1; ; i++ {
		done.Kept = filepath.Join(dir, now.Format("2006-01-02-150405"))
		if i > 1 {
			done.Kept += fmt.Sprintf("-%d", i)
		}
		if err = os.Mkdir(done.Kept, 0o700); !errors.Is(err, fs.ErrExist) {
			break
		}
	}
	for name, data := range old {
		if err == nil {
			err = sys.WriteAtomic(filepath.Join(done.Kept, name), data, 0o600)
		}
	}
	return done, err
}
