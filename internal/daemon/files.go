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

func (d *Daemon) projectFS(agent string) (*projectfs.FS, error) {
	folder, err := d.projectFolder(agent)
	if err != nil {
		return nil, err
	}
	return projectfs.Open(folder)
}

func (d *Daemon) FileList(ctx context.Context, p control.FileParams) (control.FileList, error) {
	host, name, err := d.fileHost(p)
	if err != nil {
		return control.FileList{}, err
	}
	if host != "" {
		var r control.FileList
		err := d.fileRemote(ctx, host, control.MethodFileList, control.FileParams{Agent: name, Path: p.Path}, &r)
		return r, err
	}
	fs, err := d.projectFS(name)
	if err != nil {
		return control.FileList{}, err
	}
	return fs.List(p.Path)
}

func (d *Daemon) FileRead(ctx context.Context, p control.FileParams) (control.FileContent, error) {
	host, name, err := d.fileHost(p)
	if err != nil {
		return control.FileContent{}, err
	}
	if host != "" {
		var r control.FileContent
		err := d.fileRemote(ctx, host, control.MethodFileRead, control.FileParams{Agent: name, Path: p.Path}, &r)
		return r, err
	}
	fs, err := d.projectFS(name)
	if err != nil {
		return control.FileContent{}, err
	}
	return fs.Read(p.Path)
}

func (d *Daemon) FileStat(ctx context.Context, p control.FileParams) (control.FileStat, error) {
	host, name, err := d.fileHost(p)
	if err != nil {
		return control.FileStat{}, err
	}
	if host != "" {
		var r control.FileStat
		err := d.fileRemote(ctx, host, control.MethodFileStat, control.FileParams{Agent: name, Path: p.Path}, &r)
		return r, err
	}
	fs, err := d.projectFS(name)
	if err != nil {
		return control.FileStat{}, err
	}
	return fs.Stat(p.Path)
}

// FileNames is every file of a project's folder (vcs.Files).
func (d *Daemon) FileNames(ctx context.Context, p control.FileParams) (control.FileNames, error) {
	host, name, err := d.fileHost(p)
	if err != nil {
		return control.FileNames{}, err
	}
	if host != "" {
		var r control.FileNames
		err := d.fileRemote(ctx, host, control.MethodFileNames, control.FileParams{Agent: name}, &r)
		return r, err
	}
	folder, err := d.projectFolder(name)
	if err != nil {
		return control.FileNames{}, err
	}
	return vcs.Files(ctx, folder)
}

func (d *Daemon) FileWrite(ctx context.Context, p control.FileWriteParams) (control.FileWritten, error) {
	host, name, err := d.fileHost(p.FileParams)
	if err != nil {
		return control.FileWritten{}, err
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
	fs, err := d.projectFS(name)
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
