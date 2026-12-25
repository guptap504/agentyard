package cli

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/guptap504/agentyard/internal/clean"
	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/creds"
	"github.com/guptap504/agentyard/internal/daemon"
	"github.com/guptap504/agentyard/internal/disk"
	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/userns"
)

// `agentyard space join|about|remove` is a space's side (config.Space) of
// adding a machine and removing it: what host add and host remove run there
// over ssh, with the space's own agentyard. Plumbing, not for people.

// Steps of a space's removal.
const (
	stepStop    = "stop"
	stepSandbox = "sandboxes"
	stepLogins  = "logins"
	stepFiles   = "files"
)

// spaceJoined is what space join answers.
type spaceJoined struct {
	Names  []string           `json:"names"`            // of the computers that use it, this one too
	New    bool               `json:"new,omitempty"`    // it was made just now
	Others []config.SpaceSeen `json:"others"`           // the other spaces on the account
	Owner  bool               `json:"owner,omitempty"`  // the account has an agentyard of its own
	Agents []string           `json:"agents,omitempty"` // that run in it already
}

// spaceAbout is what goes with a space, for the question before.
type spaceAbout struct {
	Agents []spaceAgent `json:"agents"`
	// Sandboxes are its VMs, containers and gVisor sandboxes.
	Sandboxes []spaceSandbox `json:"sandboxes"`
	Bytes     int64          `json:"bytes"`  // of the folder
	Logins    []string       `json:"logins"` // the harnesses whose login it has a copy of
	Service   bool           `json:"service,omitempty"`
	// Others are the names of other computers that use it too.
	Others  []string `json:"others,omitempty"`
	Leaving bool     `json:"leaving,omitempty"`
	// Inside are its agents' project folders that are in the folder itself,
	// which would go with it.
	Inside []string `json:"inside,omitempty"`
}

type spaceAgent struct {
	Name    string `json:"name"`
	Path    string `json:"path"`
	Running bool   `json:"running,omitempty"`
}

type spaceSandbox struct {
	Agent string `json:"agent,omitempty"` // "": it's no agent's by itself
	Name  string `json:"name"`
	Kind  string `json:"kind"`
	Bytes int64  `json:"bytes"`
}

func runSpace(ctx context.Context, args []string, env Env) error {
	const how = "usage: agentyard space join|about|remove --for ID … (agentyard host add and host remove run it on the other machine)"
	if len(args) == 0 {
		return usagef(how)
	}
	fs := newFlagSet("space "+args[0], "space "+args[0], env)
	id := fs.String("for", "", "the id of the computer it's for")
	name := fs.String("name", "", "what that computer calls itself, in base64url")
	exists := fs.Bool("exists", false, "join: only one that's there")
	all := fs.Bool("all", false, "remove: also when other computers use it")
	pos, err := parseFlags(fs, args[1:])
	if err != nil {
		return flagErr(err)
	}
	if args[0] == "bare" && len(pos) == 0 {
		// Is there nothing here but this program, which host remove put back
		// to ask?
		es, err := os.ReadDir(env.dir())
		if err != nil {
			return err
		}
		if slices.ContainsFunc(es, func(e os.DirEntry) bool {
			fi, err := e.Info()
			return e.Name() != "bin" && (err != nil || !fi.Mode().IsRegular() || fi.Size() > 0) // a lock file is empty
		}) {
			return errors.New("there's more here than the program")
		}
		fmt.Fprintln(env.Stdout, "bare")
		return nil
	}
	if len(pos) > 0 || !config.ValidID(*id) {
		return usagef(how)
	}
	dir := env.dir()
	switch args[0] {
	case "join":
		b, err := base64.RawURLEncoding.DecodeString(*name)
		if err != nil {
			return usagef("--name isn't base64url")
		}
		_, err = config.ReadSpace(dir)
		fresh := errors.Is(err, os.ErrNotExist)
		if fresh && *exists {
			return fmt.Errorf("%s isn't there any more", config.AbbrevPath(dir, env.UserHome))
		}
		s, err := config.JoinSpace(dir, *id, string(b), time.Now())
		if err != nil {
			return err
		}
		j := spaceJoined{Names: s.Names(), New: fresh, Others: config.SeeSpaces(env.UserHome, dir, time.Now()), Owner: config.HasOwnHome(env.UserHome), Agents: env.localAgents()}
		return json.NewEncoder(env.Stdout).Encode(j)
	case "about":
		a, err := env.aboutSpace(ctx, *id)
		if err != nil {
			return err
		}
		return json.NewEncoder(env.Stdout).Encode(a)
	case "remove":
		pf := progressFlags{json: true}
		r, err := pf.renderer(env, []string{"space"}, false)
		if err != nil {
			return err
		}
		return env.removeSpace(ctx, *id, *all, progress.NewReporter(progress.SinkFunc(r.Event), "space", progress.OpSetup, nil))
	}
	return usagef(how)
}

// localAgents are this home's agents that run on this machine, by name.
func (env Env) localAgents() []string {
	m, err := config.LoadMesh(config.MeshFile(env.dir()), env.UserHome)
	if err != nil {
		return nil
	}
	var out []string
	for _, p := range m.Projects {
		if p.Host == "" {
			out = append(out, p.Name)
		}
	}
	return out
}

// ourSpace is the space this agentyard is, if the computer id uses it.
func (env Env) ourSpace(id string) (config.Space, error) {
	dir := env.dir()
	s, err := config.ReadSpace(dir)
	if err != nil {
		return s, fmt.Errorf("not touching %s: %w", dir, err)
	}
	if !s.Uses(id) {
		return s, fmt.Errorf("not touching %s: it's the space of %s, not of the computer that asks", dir, strings.Join(s.Names(), ", "))
	}
	return s, nil
}

// aboutSpace says what goes with this space.
func (env Env) aboutSpace(ctx context.Context, id string) (spaceAbout, error) {
	s, err := env.ourSpace(id)
	if err != nil {
		return spaceAbout{}, err
	}
	a := spaceAbout{Agents: []spaceAgent{}, Sandboxes: []spaceSandbox{}, Logins: []string{}, Leaving: s.Leaving, Inside: env.projectsInside()}
	for _, c := range s.Computers {
		if c.ID != id {
			a.Others = append(a.Others, c.Name)
		}
	}
	running := runningAgents(ctx, env)
	m, _ := config.LoadMesh(config.MeshFile(env.dir()), env.UserHome)
	if m != nil {
		for _, p := range m.Projects {
			if p.Host == "" {
				a.Agents = append(a.Agents, spaceAgent{Name: p.Name, Path: config.AbbrevPath(p.Path, env.UserHome),
					Running: slices.ContainsFunc(running, func(r string) bool { return r == p.Name || strings.HasPrefix(r, p.Name+" ") })})
			}
		}
		for _, o := range m.Orchestrators {
			a.Agents = append(a.Agents, spaceAgent{Name: o.Name, Running: slices.Contains(running, o.Name)})
		}
	}
	if p, err := clean.Make(ctx, env.everything()); err == nil {
		for _, it := range append(slices.Clone(p.Remove), p.Kept...) {
			if !isSandbox(it.Kind) {
				continue
			}
			sb := spaceSandbox{Name: it.Name, Kind: kindWord(it.Kind), Bytes: it.Bytes}
			for _, g := range a.Agents {
				if env.agentVM(g.Name) == it.Name {
					sb.Agent = g.Name
				}
			}
			a.Sandboxes = append(a.Sandboxes, sb)
		}
	}
	for _, h := range harness.All() {
		for _, n := range []string{h.Info().Name, creds.OfMachine(h.Info().Name)} {
			st := creds.StoreNamed(env.dir(), n)
			if fi, err := os.Lstat(st.Token); err == nil && fi.Mode().IsRegular() && !slices.Contains(a.Logins, h.Info().Short) {
				a.Logins = append(a.Logins, h.Info().Short)
			}
		}
	}
	size := env.Size
	if size == nil {
		size = disk.Allocated
	}
	a.Bytes = size(env.dir())
	if sp, err := newServiceSpec(env); err == nil {
		_, err := os.Lstat(sp.Path)
		a.Service = err == nil
	}
	return a, nil
}

func isSandbox(kind string) bool {
	return slices.Contains([]string{clean.KindVM, clean.KindBuildVM, clean.KindContainer, clean.KindSandbox}, kind)
}

// everything is a clean plan's inputs with no agent in use: all that this
// home made goes.
func (env Env) everything() clean.Inputs {
	in := env.cleanInputs(&config.Mesh{Dir: env.dir(), Home: env.UserHome}, true)
	in.All = true
	return in
}

// projectsInside are the agents' project folders that are in this home.
func (env Env) projectsInside() []string {
	m, err := config.LoadMesh(config.MeshFile(env.dir()), env.UserHome)
	if err != nil {
		return nil
	}
	real := func(p string) string {
		if r, err := filepath.EvalSymlinks(p); err == nil {
			return r
		}
		return filepath.Clean(p)
	}
	home := real(env.dir()) + string(filepath.Separator)
	var out []string
	for _, p := range m.Projects {
		if p.Host == "" && strings.HasPrefix(real(p.Path)+string(filepath.Separator), home) {
			out = append(out, p.Path)
		}
	}
	return out
}

// removeSpace stops everything of this space and deletes it: its agents,
// daemon and Rex server, its sandboxes, its service, what its agents'
// harnesses keep in the account, and the folder. It can be cut anywhere and
// run again: the folder's own file and this program go last, and from the
// first step on nothing starts in it. With other computers in it only id
// leaves, unless all.
func (env Env) removeSpace(ctx context.Context, id string, all bool, rep *progress.Reporter) error {
	s, err := env.ourSpace(id)
	if err != nil {
		return err
	}
	dir := env.dir()
	if !all && len(s.Computers) > 1 {
		names, err := config.LeaveSpace(dir, id)
		if err != nil {
			return err
		}
		if m, err := config.LoadMesh(config.MeshFile(dir), env.UserHome); err == nil {
			for _, h := range m.Hosts {
				if h.ID == id {
					if _, err := config.RemoveHost(config.MeshFile(dir), env.UserHome, h.Name); err != nil {
						return err
					}
				}
			}
		}
		rep.OK(stepFiles, "left as it is: "+strings.Join(names, ", ")+" uses it too", map[string]any{"left": names})
		return nil
	}
	if in := env.projectsInside(); len(in) > 0 {
		return fmt.Errorf("nothing was deleted: %s is a project folder inside %s, which would go with it. Move it out first (or remove its agent)", strings.Join(in, ", "), dir)
	}

	// 1. Nothing starts in it from here on; then what runs is stopped.
	rep.Start(stepStop, "stopping its agents, daemon and Rex server", nil)
	s.Leaving = true
	if err := config.WriteSpace(dir, s); err != nil {
		rep.Fail(stepStop, "", err, "", nil)
		return err
	}
	if sp, err := newServiceSpec(env); err == nil { // else it starts the daemon again
		quiet := env
		quiet.Stdout = io.Discard
		if err := serviceUninstall(ctx, quiet, sp); err != nil {
			rep.Fail(stepStop, "", err, "", nil)
			return fmt.Errorf("removing its service %s: %w", sp.Path, err)
		}
	}
	err = stopAgentyard(ctx, env, nil, stopOptions{Timeout: time.Minute, Force: true}, func(l string) {
		rep.Info(stepStop, l, nil)
	})
	if err != nil && daemon.Held(dir) {
		rep.Fail(stepStop, "", err, "", nil)
		return fmt.Errorf("stopping what runs in %s: %w", dir, err)
	}
	if err != nil { // some of it was gone already, as after a removal that was cut
		rep.Warn(stepStop, err.Error(), nil)
	}
	rep.OK(stepStop, "nothing of it runs any more", nil)

	// 2. Its VMs, containers and images, which others keep files of.
	rep.Start(stepSandbox, "deleting its sandboxes", nil)
	p, err := clean.Make(ctx, env.everything())
	if err != nil {
		rep.Fail(stepSandbox, "", err, "", nil)
		return err
	}
	res := p.Do(ctx)
	var failed []string
	gone := 0
	for _, it := range res.Removed {
		if isSandbox(it.Kind) {
			gone++
		}
	}
	for _, it := range p.Kept {
		if isSandbox(it.Kind) {
			failed = append(failed, it.Name+": "+it.Why)
		}
	}
	for _, f := range res.Failed {
		if isSandbox(f.Kind) || f.Kind == clean.KindImage {
			failed = append(failed, f.Name+": "+f.Error)
		}
	}
	if len(failed) > 0 {
		err := errors.New(strings.Join(failed, "; "))
		rep.Fail(stepSandbox, "", err, "", nil)
		return fmt.Errorf("deleting its sandboxes: %w", err)
	}
	if gone == 0 {
		rep.OK(stepSandbox, "it has no sandboxes left", nil)
	} else {
		rep.OK(stepSandbox, fmt.Sprintf("deleted %d of its sandboxes (%s)", gone, disk.Human(res.Freed)), nil)
	}

	// 3. What its agents' harnesses keep in the account, not in the folder.
	env.forgetOutside(ctx)
	rep.OK(stepLogins, "deleted its agents' logins and its copies of yours", nil)

	// 4. The folder: this program and the file that says whose it is last.
	rep.Start(stepFiles, "deleting "+dir, nil)
	size := disk.Allocated(dir)
	if err := emptySpace(ctx, dir); err != nil {
		rep.Fail(stepFiles, "", err, "", nil)
		return fmt.Errorf("deleting %s: %w", dir, err)
	}
	rep.OK(stepFiles, "deleted "+config.AbbrevPath(dir, env.UserHome)+" ("+disk.Human(size)+")", nil)
	return nil
}

// spaceRun runs a command that deletes something outside the space (tests
// replace it).
var spaceRun = serviceRun

// forgetOutside deletes what the harnesses of this home's agents keep
// outside their state dirs.
func (env Env) forgetOutside(ctx context.Context) {
	dirs, _ := os.ReadDir(filepath.Join(env.dir(), "state"))
	for _, a := range harness.All() {
		h := a.Auth().Host
		if h == nil || h.Outside == nil {
			continue
		}
		for _, d := range dirs {
			for _, cmd := range h.Outside(filepath.Join(env.dir(), "state", d.Name()), runtime.GOOS) {
				cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
				_, _ = spaceRun(cctx, cmd[0], cmd[1:]...) // most have none
				cancel()
			}
		}
	}
}

// emptySpace deletes the space dir is. On Windows this program, which runs,
// and the folder's own file stay, for the caller (remoteOS.wipe).
func emptySpace(ctx context.Context, dir string) error {
	es, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	last := func(e os.DirEntry) bool { return e.Name() == "bin" || e.Name() == "space.json" }
	for _, e := range es {
		if last(e) {
			continue
		}
		if err := removeTree(ctx, filepath.Join(dir, e.Name())); err != nil {
			return err
		}
	}
	if runtime.GOOS == "windows" {
		return nil
	}
	// The file that says whose it is goes last, whatever cuts this.
	if err := removeTree(ctx, filepath.Join(dir, "bin")); err != nil {
		return err
	}
	return removeTree(ctx, dir)
}

// removeTree is os.RemoveAll, which follows no link, for a tree that may
// have folders that can't be written in (Go's module cache) and files that
// a rootless container's agent owns.
func removeTree(ctx context.Context, path string) error {
	err := os.RemoveAll(path)
	for range purgeTries {
		if err == nil || !errors.Is(err, fs.ErrPermission) && runtime.GOOS != "windows" {
			break
		}
		openTree(path)
		if err = os.RemoveAll(path); err == nil || runtime.GOOS != "windows" {
			break
		}
		time.Sleep(purgeRetry) // a program that has just exited holds its files a moment longer
	}
	if errors.Is(err, fs.ErrPermission) && userns.Reclaim(ctx, []string{path}) == nil {
		openTree(path)
		err = os.RemoveAll(path)
	}
	return err
}

// openTree makes the folders below path, and on Windows its files, ones that
// can be deleted from.
func openTree(path string) {
	_ = filepath.WalkDir(path, func(p string, d fs.DirEntry, err error) error {
		switch {
		case d == nil:
		case d.IsDir():
			_ = os.Chmod(p, 0o700)
			if err != nil { // it couldn't be read before
				if es, rerr := os.ReadDir(p); rerr == nil {
					for _, e := range es {
						if e.IsDir() {
							openTree(filepath.Join(p, e.Name()))
						}
					}
				}
				return fs.SkipDir
			}
		case runtime.GOOS == "windows" && d.Type().IsRegular():
			_ = os.Chmod(p, 0o600)
		}
		return nil
	})
}
