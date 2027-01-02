package cli

import (
	"context"
	"errors"
	"strings"

	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/control"
)

// filer is a daemon connection that reads and writes projects' files.
type filer interface {
	FileList(ctx context.Context, p control.FileParams) (control.FileList, error)
	FileRead(ctx context.Context, p control.FileParams) (control.FileContent, error)
	FileWrite(ctx context.Context, p control.FileWriteParams) (control.FileWritten, error)
	FileStat(ctx context.Context, p control.FileParams) (control.FileStat, error)
	FilePart(ctx context.Context, p control.FilePartParams) (control.FilePart, error)
	FileNames(ctx context.Context, p control.FileParams) (control.FileNames, error)
	FileSearch(ctx context.Context, p control.FileSearchParams) (control.FileFound, error)
}

// files is the daemon's file calls, and agent (an address) as their host
// and name; look is what's read in its folder's place.
func (b *uiBackend) files(ctx context.Context, agent, look, path string) (filer, control.FileParams, error) {
	a, err := config.ParseAddress(agent)
	if err != nil {
		return nil, control.FileParams{}, err
	}
	src, err := b.src(ctx)
	if err != nil {
		return nil, control.FileParams{}, err
	}
	f, ok := src.(filer)
	if !ok {
		return nil, control.FileParams{}, errors.New("this daemon can't open files: agentyard daemon restart")
	}
	return f, control.FileParams{Host: a.Host, Agent: a.Name, Look: look, Path: path}, nil
}

// filesOlder says so for a daemon from before the editor.
func older(err error) error {
	if err != nil && strings.Contains(err.Error(), "unknown method file_") {
		return errors.New("the daemon is older than this app and can't open files: restart it (agentyard daemon restart; agents keep running)")
	}
	return err
}

func (b *uiBackend) FileList(ctx context.Context, agent, look, path string) (control.FileList, error) {
	f, p, err := b.files(ctx, agent, look, path)
	if err != nil {
		return control.FileList{}, err
	}
	r, err := f.FileList(ctx, p)
	return r, older(err)
}

func (b *uiBackend) FileRead(ctx context.Context, agent, look, path string) (control.FileContent, error) {
	f, p, err := b.files(ctx, agent, look, path)
	if err != nil {
		return control.FileContent{}, err
	}
	r, err := f.FileRead(ctx, p)
	return r, older(err)
}

func (b *uiBackend) FileWrite(ctx context.Context, agent, path, content string, base *control.FileStat) (control.FileWritten, error) {
	f, p, err := b.files(ctx, agent, "", path)
	if err != nil {
		return control.FileWritten{}, err
	}
	r, err := f.FileWrite(ctx, control.FileWriteParams{FileParams: p, Content: content, Base: base})
	return r, older(err)
}

func (b *uiBackend) FileStat(ctx context.Context, agent, look, path string) (control.FileStat, error) {
	f, p, err := b.files(ctx, agent, look, path)
	if err != nil {
		return control.FileStat{}, err
	}
	r, err := f.FileStat(ctx, p)
	return r, older(err)
}

func (b *uiBackend) FilePart(ctx context.Context, agent, path string, off int64, most int) (control.FilePart, error) {
	f, p, err := b.files(ctx, agent, "", path)
	if err != nil {
		return control.FilePart{}, err
	}
	r, err := f.FilePart(ctx, control.FilePartParams{FileParams: p, Off: off, Max: most})
	return r, older(err)
}

// Keys tells the daemon you typed in agent's own window (control.MethodKeys).
func (b *uiBackend) Keys(ctx context.Context, agent string, ended bool) error {
	src, err := b.src(ctx)
	if err != nil {
		return err
	}
	k, ok := src.(interface {
		Keys(ctx context.Context, p control.KeysParams) error
	})
	if !ok {
		return nil // a daemon from before key reports: nothing reads them
	}
	err = k.Keys(ctx, control.KeysParams{Agent: agent, Ended: ended})
	if err != nil && strings.Contains(err.Error(), "unknown method "+control.MethodKeys) {
		return nil
	}
	return err
}

// gitter is a daemon connection with the git pane's calls.
type gitter interface {
	GitStatus(ctx context.Context, p control.GitStatusParams) (control.GitStatus, error)
	GitDiff(ctx context.Context, p control.GitDiffParams) (control.GitDiff, error)
	GitDo(ctx context.Context, p control.GitDoParams) (control.GitStatus, error)
}

func (b *uiBackend) git(ctx context.Context, agent string) (gitter, control.GitParams, error) {
	a, err := config.ParseAddress(agent)
	if err != nil {
		return nil, control.GitParams{}, err
	}
	src, err := b.src(ctx)
	if err != nil {
		return nil, control.GitParams{}, err
	}
	g, ok := src.(gitter)
	if !ok {
		return nil, control.GitParams{}, errors.New("this daemon has no git pane: agentyard daemon restart")
	}
	return g, control.GitParams{Host: a.Host, Agent: a.Name}, nil
}

// gitOlder says so for a daemon from before the git pane.
func gitOlder(err error) error {
	if err != nil && strings.Contains(err.Error(), "unknown method git_") {
		return errors.New("the daemon is older than the app, so it has no git pane: agentyard daemon restart")
	}
	return err
}

func (b *uiBackend) GitStatus(ctx context.Context, agent string, q control.GitStatusParams) (control.GitStatus, error) {
	g, p, err := b.git(ctx, agent)
	if err != nil {
		return control.GitStatus{}, err
	}
	q.Host, q.Agent = p.Host, p.Agent
	st, err := g.GitStatus(ctx, q)
	return st, gitOlder(err)
}

func (b *uiBackend) GitDiff(ctx context.Context, agent string, q control.GitDiffParams) (control.GitDiff, error) {
	g, p, err := b.git(ctx, agent)
	if err != nil {
		return control.GitDiff{}, err
	}
	q.Host, q.Agent = p.Host, p.Agent
	d, err := g.GitDiff(ctx, q)
	return d, gitOlder(err)
}

func (b *uiBackend) GitDo(ctx context.Context, agent string, q control.GitDoParams) (control.GitStatus, error) {
	g, p, err := b.git(ctx, agent)
	if err != nil {
		return control.GitStatus{}, err
	}
	q.GitParams = p
	st, err := g.GitDo(ctx, q)
	return st, gitOlder(err)
}

func (b *uiBackend) FileNames(ctx context.Context, agent, look string) (control.FileNames, error) {
	f, p, err := b.files(ctx, agent, look, "")
	if err != nil {
		return control.FileNames{}, err
	}
	r, err := f.FileNames(ctx, p)
	return r, older(err)
}

func (b *uiBackend) FileSearch(ctx context.Context, agent, look string, q control.FileQuery, session string, fresh bool) (control.FileFound, error) {
	f, p, err := b.files(ctx, agent, look, "")
	if err != nil {
		return control.FileFound{}, err
	}
	r, err := f.FileSearch(ctx, control.FileSearchParams{FileParams: p, Query: q, Session: session, Fresh: fresh})
	if err != nil && strings.Contains(err.Error(), "unknown method "+control.MethodFileSearch) {
		return r, errors.New("the daemon is older than this app and can't search files: restart it (agentyard daemon restart; agents keep running)")
	}
	return r, older(err)
}
