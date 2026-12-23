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
}

// files is the daemon's file calls, and agent (an address) as their host
// and name.
func (b *uiBackend) files(ctx context.Context, agent, path string) (filer, control.FileParams, error) {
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
	return f, control.FileParams{Host: a.Host, Agent: a.Name, Path: path}, nil
}

// filesOlder says so for a daemon from before the editor.
func older(err error) error {
	if err != nil && strings.Contains(err.Error(), "unknown method file_") {
		return errors.New("the daemon is older than this app and can't open files: restart it (agentyard daemon restart; agents keep running)")
	}
	return err
}

func (b *uiBackend) FileList(ctx context.Context, agent, path string) (control.FileList, error) {
	f, p, err := b.files(ctx, agent, path)
	if err != nil {
		return control.FileList{}, err
	}
	r, err := f.FileList(ctx, p)
	return r, older(err)
}

func (b *uiBackend) FileRead(ctx context.Context, agent, path string) (control.FileContent, error) {
	f, p, err := b.files(ctx, agent, path)
	if err != nil {
		return control.FileContent{}, err
	}
	r, err := f.FileRead(ctx, p)
	return r, older(err)
}

func (b *uiBackend) FileWrite(ctx context.Context, agent, path, content string, base *control.FileStat) (control.FileWritten, error) {
	f, p, err := b.files(ctx, agent, path)
	if err != nil {
		return control.FileWritten{}, err
	}
	r, err := f.FileWrite(ctx, control.FileWriteParams{FileParams: p, Content: content, Base: base})
	return r, older(err)
}

func (b *uiBackend) FileStat(ctx context.Context, agent, path string) (control.FileStat, error) {
	f, p, err := b.files(ctx, agent, path)
	if err != nil {
		return control.FileStat{}, err
	}
	r, err := f.FileStat(ctx, p)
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
