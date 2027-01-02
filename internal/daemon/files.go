package daemon

// A project's files, for the app's editor (control.MethodFile*): this
// daemon reads and writes a local project's folder through
// internal/projectfs, which keeps every path inside it; a project on a
// linked host has its folder there, which that host's daemon reads for us
// over the link. They're the user's calls: the control socket's, and the
// link's from the host that dials in. No agent-facing API has them.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/guptap504/agentyard/internal/control"
	"github.com/guptap504/agentyard/internal/projectfs"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/vcs"
)

var _ control.Filer = (*Daemon)(nil)

// fileHost is where p's project is: a linked host ("" = here) and the
// agent's name there. An address with a host names it too.
func (d *Daemon) fileHost(p control.FileParams) (host, name string, err error) {
	host, name = p.Host, p.Agent
	if h, n, ok := d.remoteAgent(p.Agent); ok {
		if host != "" && host != h {
			return "", "", fmt.Errorf("%s isn't on %s", p.Agent, host)
		}
		host, name = h, n
	}
	if host == d.Broker.Mesh().SelfName() {
		host = ""
	}
	if host != "" && d.Broker.Mesh().Host(host) == nil {
		return "", "", fmt.Errorf("mesh.yaml has no host named %s", host)
	}
	return host, name, nil
}

// fileRemote asks host's daemon, for name there.
func (d *Daemon) fileRemote(ctx context.Context, host, method string, params, result any) error {
	err := d.control(ctx, host, method, params, result)
	if err != nil && strings.Contains(err.Error(), "unknown control method") {
		return fmt.Errorf("%s's agentyard is older than this one, so its files can't be opened here: update it in Machines", host)
	}
	return err
}

// projectFolder is where a local project's files are.
func (d *Daemon) projectFolder(agent string) (string, error) {
	s, err := d.specOf(agent)
	if err != nil {
		return "", err
	}
	if s.Kind != spec.KindProject || s.Path == "" || s.Host != "" {
		return "", fmt.Errorf("%s has no project folder (it's an %s)", agent, s.Kind)
	}
	return s.Path, nil
}

func (d *Daemon) FileList(ctx context.Context, p control.FileParams) (control.FileList, error) {
	host, name, err := d.fileHost(p)
	if err != nil {
		return control.FileList{}, err
	}
	p.Host, p.Agent = "", name
	if host != "" {
		var r control.FileList
		err := d.fileRemote(ctx, host, control.MethodFileList, p, &r)
		return r, err
	}
	t, err := d.tree(ctx, name, p.Look)
	if err != nil {
		return control.FileList{}, err
	}
	return t.List(ctx, p.Path)
}

func (d *Daemon) FileRead(ctx context.Context, p control.FileParams) (control.FileContent, error) {
	host, name, err := d.fileHost(p)
	if err != nil {
		return control.FileContent{}, err
	}
	p.Host, p.Agent = "", name
	if host != "" {
		var r control.FileContent
		err := d.fileRemote(ctx, host, control.MethodFileRead, p, &r)
		return r, err
	}
	t, err := d.tree(ctx, name, p.Look)
	if err != nil {
		return control.FileContent{}, err
	}
	return t.Read(ctx, p.Path)
}

func (d *Daemon) FileStat(ctx context.Context, p control.FileParams) (control.FileStat, error) {
	host, name, err := d.fileHost(p)
	if err != nil {
		return control.FileStat{}, err
	}
	p.Host, p.Agent = "", name
	if host != "" {
		var r control.FileStat
		err := d.fileRemote(ctx, host, control.MethodFileStat, p, &r)
		return r, err
	}
	t, err := d.tree(ctx, name, p.Look)
	if err != nil {
		return control.FileStat{}, err
	}
	return t.Stat(ctx, p.Path)
}

// FilePart reads some of a file's bytes: for what the editor doesn't show.
func (d *Daemon) FilePart(ctx context.Context, p control.FilePartParams) (control.FilePart, error) {
	if p.Look != "" {
		return control.FilePart{}, errors.New("only the folder's own files are sent in parts")
	}
	host, name, err := d.fileHost(p.FileParams)
	if err != nil {
		return control.FilePart{}, err
	}
	if host != "" {
		var r control.FilePart
		q := p
		q.FileParams = control.FileParams{Agent: name, Path: p.Path}
		err := d.fileRemote(ctx, host, control.MethodFilePart, q, &r)
		return r, err
	}
	dir, err := d.projectFolder(name)
	if err != nil {
		return control.FilePart{}, err
	}
	fs, err := projectfs.Open(dir)
	if err != nil {
		return control.FilePart{}, err
	}
	return fs.Part(p.Path, p.Off, p.Max)
}

// FileNames is every file of a project's folder (vcs.Files).
func (d *Daemon) FileNames(ctx context.Context, p control.FileParams) (control.FileNames, error) {
	host, name, err := d.fileHost(p)
	if err != nil {
		return control.FileNames{}, err
	}
	p.Host, p.Agent = "", name
	if host != "" {
		var r control.FileNames
		err := d.fileRemote(ctx, host, control.MethodFileNames, p, &r)
		return r, err
	}
	t, err := d.tree(ctx, name, p.Look)
	if err != nil {
		return control.FileNames{}, err
	}
	return t.Names(ctx)
}

func (d *Daemon) FileWrite(ctx context.Context, p control.FileWriteParams) (control.FileWritten, error) {
	host, name, err := d.fileHost(p.FileParams)
	if err != nil {
		return control.FileWritten{}, err
	}
	if p.Look != "" {
		return control.FileWritten{}, errLookOnly
	}
	if why := projectfs.TooLarge(p.Content); why != "" {
		return control.FileWritten{}, fmt.Errorf("%s isn't saved: it's %s", p.Path, why)
	}
	if host != "" {
		var r control.FileWritten
		q := p
		q.FileParams = control.FileParams{Agent: name, Path: p.Path}
		err := d.fileRemote(ctx, host, control.MethodFileWrite, q, &r)
		return r, err
	}
	folder, err := d.projectFolder(name)
	if err != nil {
		return control.FileWritten{}, err
	}
	fs, err := projectfs.Open(folder)
	if err != nil {
		return control.FileWritten{}, err
	}
	st, err := fs.Write(p.Path, []byte(p.Content), p.Base)
	if errors.Is(err, projectfs.ErrConflict) {
		return control.FileWritten{FileStat: st, Conflict: true}, nil
	}
	if err != nil {
		return control.FileWritten{}, err
	}
	d.log.Info("files: the user saved "+p.Path+" in "+name, "agent", name, "path", p.Path, "bytes", len(p.Content))
	return control.FileWritten{FileStat: st}, nil
}

// filesFromLink is the dialing host's app at one of our projects' files.
// It names an agent of this host, never another hop.
func (d *Daemon) filesFromLink(ctx context.Context, host, method string, raw json.RawMessage) (any, error) {
	if method == control.MethodFilePart {
		var p control.FilePartParams
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		if p.Host != "" || strings.Contains(p.Agent, "@") {
			return nil, errors.New("files from another host name a project of this one")
		}
		d.log.Debug("links: "+host+" asks to "+method+" "+p.Path+" in "+p.Agent, "host", host)
		return d.FilePart(ctx, p)
	}
	var p control.FileWriteParams // a FileParams, or a write
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, err
	}
	if p.Host != "" || strings.Contains(p.Agent, "@") {
		return nil, errors.New("files from another host name a project of this one")
	}
	if method == control.MethodFileWrite {
		d.log.Info("links: "+host+" saves "+p.Path+" in "+p.Agent, "host", host)
		return d.FileWrite(ctx, p)
	}
	d.log.Debug("links: "+host+" asks to "+method+" "+p.Path+" in "+p.Agent, "host", host)
	switch method {
	case control.MethodFileList:
		return d.FileList(ctx, p.FileParams)
	case control.MethodFileRead:
		return d.FileRead(ctx, p.FileParams)
	case control.MethodFileNames:
		return d.FileNames(ctx, p.FileParams)
	}
	return d.FileStat(ctx, p.FileParams)
}

// searches are the searches of projects' files under way, by the session
// that asked for each, and the files last listed for one.
type searches struct {
	mu    sync.Mutex
	by    map[string]*context.CancelFunc
	of    string // the folder, and what's looked at in it, whose names these are
	names vcs.Names
	at    time.Time
}

// namesFor is how long a project's list of files serves the searches typed
// after it: a key apart, they needn't each ask git again.
const namesFor = 5 * time.Second

// begin ends the session's search before this one, and gives this one's
// context; done lets go of it.
func (s *searches) begin(ctx context.Context, session string) (_ context.Context, done func()) {
	ctx, cancel := context.WithCancel(ctx)
	if session == "" {
		return ctx, cancel
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if before := s.by[session]; before != nil {
		(*before)()
	}
	if s.by == nil {
		s.by = map[string]*context.CancelFunc{}
	}
	s.by[session] = &cancel
	return ctx, func() {
		cancel()
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.by[session] == &cancel {
			delete(s.by, session)
		}
	}
}

// files is a project's files to search (vcs.Tree.Names), listed again once the
// list is namesFor old, or now if fresh.
func (s *searches) files(ctx context.Context, of string, t vcs.Tree, fresh bool) (vcs.Names, error) {
	s.mu.Lock()
	if !fresh && s.of == of && time.Since(s.at) < namesFor {
		defer s.mu.Unlock()
		return s.names, nil
	}
	s.mu.Unlock()
	names, err := t.Names(ctx)
	if err == nil {
		err = ctx.Err() // cut short, it lists what it had found
	}
	if err != nil {
		return vcs.Names{}, err
	}
	s.mu.Lock()
	s.of, s.names, s.at = of, names, time.Now()
	s.mu.Unlock()
	return names, nil
}

// methodFileSearch is what a host is asked to search by. A test asks by a
// name that no host knows, as 0.9.0 doesn't know this one.
var methodFileSearch = control.MethodFileSearch

// maxSession is the longest name of a search's session.
const maxSession = 128

// FileSearch finds a text in a project's files, where the folder is: the
// files that FileNames lists, so what git ignores isn't searched. It ends
// the search its session asked for before, here and on the project's host.
func (d *Daemon) FileSearch(ctx context.Context, p control.FileSearchParams) (control.FileFound, error) {
	if len(p.Session) > maxSession {
		return control.FileFound{}, errors.New("a search's session has a shorter name")
	}
	return d.fileSearch(ctx, p)
}

func (d *Daemon) fileSearch(ctx context.Context, p control.FileSearchParams) (control.FileFound, error) {
	none := control.FileFound{Matches: []control.FileMatch{}}
	host, name, err := d.fileHost(p.FileParams)
	if err != nil {
		return none, err
	}
	ctx, done := d.searches.begin(ctx, p.Session)
	defer done()
	if host != "" {
		if p.Query.Short() && p.Session == "" {
			return none, nil
		}
		r := none
		err := d.control(ctx, host, methodFileSearch, control.FileSearchParams{Agent: name, Look: p.Look, Query: p.Query, Session: p.Session, Fresh: p.Fresh}, &r)
		if err != nil && strings.Contains(err.Error(), "unknown control method") {
			return none, fmt.Errorf("%s's agentyard is older than this one: update %s in Machines to search its files", host, host)
		}
		return r, err
	}
	folder, err := d.projectFolder(name)
	if err != nil || p.Query.Short() {
		return none, err
	}
	t, err := d.tree(ctx, name, p.Look)
	if err != nil {
		return none, err
	}
	names, err := d.searches.files(ctx, folder+"\x00"+p.Look, t, p.Fresh)
	if err != nil {
		return none, err
	}
	found, err := t.Search(ctx, names, p.Query)
	found.Part = found.Part || names.More && !found.More
	return found, err
}

// searchFromLink is the dialing host's app searching one of our projects.
// Its sessions are its own: none of them ends another host's, or ours.
func (d *Daemon) searchFromLink(ctx context.Context, host string, raw json.RawMessage) (any, error) {
	var p control.FileSearchParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, err
	}
	if p.Host != "" || strings.Contains(p.Agent, "@") {
		return nil, errors.New("files from another host name a project of this one")
	}
	if p.Session != "" {
		if len(p.Session) > maxSession {
			return nil, errors.New("a search's session has a shorter name")
		}
		p.Session = host + "\x00" + p.Session
	}
	d.log.Debug("links: "+host+" searches the files of "+p.Agent, "host", host) // never the text
	return d.fileSearch(ctx, p)
}
