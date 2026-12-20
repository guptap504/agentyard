package driver

import (
	"context"
	"errors"
)

// NoRex is the Rex of a machine that runs no agents (a Windows PC that
// manages its other machines' agents): no server, no events, and every
// session call fails with Why. The agents' own machines run their Rex.
type NoRex struct{ Why string }

func (r NoRex) err() error { return errors.New("no agents run on this machine: " + r.Why) }

func (r NoRex) FindSession(context.Context, string) (string, bool, error) { return "", false, nil }
func (r NoRex) NewSession(context.Context, []string) (Block, error)       { return Block{}, r.err() }
func (r NoRex) NewWindow(context.Context, []string) (Block, error)        { return Block{}, r.err() }
func (r NoRex) Write(context.Context, string, string) error               { return r.err() }
func (r NoRex) Capture(context.Context, string) (Capture, error)          { return Capture{}, r.err() }
func (r NoRex) ProgramStatus(context.Context, string, string) ([]ProgramStatus, error) {
	return nil, r.err()
}
func (r NoRex) View(context.Context, string) (View, error) { return View{}, r.err() }
func (r NoRex) Watch(context.Context, string, func(Event)) (func(), error) {
	return nil, r.err()
}

// WatchServer has no server to watch: nothing happens, stop does nothing.
func (r NoRex) WatchServer(context.Context, func(Event)) (func(), error) { return func() {}, nil }
func (r NoRex) CloseBlock(context.Context, string, string) error         { return r.err() }
func (r NoRex) Windows(context.Context, string) (int, error)             { return 0, r.err() }
func (r NoRex) DestroySession(context.Context, string) error             { return r.err() }

// Instance is a fixed name: there's no server to restart.
func (r NoRex) Instance(context.Context) (string, error) { return "none", nil }
func (r NoRex) Adopt(Block)                              {}
func (r NoRex) Process(context.Context, string, string) (Proc, error) {
	return Proc{}, r.err()
}
func (r NoRex) Layout(context.Context, string) ([]Window, error) { return nil, r.err() }
func (r NoRex) ReplaceBlock(context.Context, string, string, []string, string, bool) (Block, error) {
	return Block{}, r.err()
}

var _ Rex = NoRex{}
