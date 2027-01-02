package editor

import (
	"cmp"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/recovery"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/code"
	"github.com/guptap504/agentyard/desktop/ui/icon"
	"github.com/guptap504/agentyard/desktop/ui/kit"
	"github.com/guptap504/agentyard/internal/control"
)

// Unsaved text is in memory, and in a copy on disk (package recovery) in case
// the app ends before it's saved. What the last run left is offered as the
// app starts, to bring back or discard; it stays until the user says.

// keep has the file's unsaved text kept, or its copy dropped.
func (d *doc) keep() {
	if !d.dirty.Peek() {
		d.copy.Drop()
		d.x.a.CloseToast(noCopy(d.x.agent, d.path))
		return
	}
	at, agent, path, disk, base := d.st.Buffer.Snapshot(), d.x.agent, d.path, d.disk, d.from
	merging := d.clash.Peek() != nil
	d.copy.Put(func() recovery.Copy {
		if base == "" && !merging { // still to be merged: no text on disk is the one it was made to
			base = recovery.Hash(disk)
		}
		return recovery.Copy{Agent: agent, Path: path, Base: base, Text: []byte(raw(at))}
	})
}

// unknown is the from of changes made to a text nobody knows any more: no
// text on disk has it for its Hash, so they stay a conflict until settled.
const unknown = "unknown"

// noCopy is the ID of the warning that a file's text isn't kept.
func noCopy(agent, path string) string { return "recovery:" + agent + ":" + path }

// quit drops the copies, for the user agreed that they may go or there are
// none; as the system shuts down (ending) nobody was asked, and they're
// written.
func (e *Editor) quit(ending bool) {
	for _, x := range e.sessions {
		for _, d := range x.docs.Peek() {
			if ending {
				d.copy.Flush()
			} else {
				d.copy.Drop()
			}
		}
	}
}

// lost is a copy that the last run left.
type lost struct {
	recovery.Copy
	// state is what's on disk now, "" while that isn't known, and err why it
	// couldn't be brought back.
	state, err *ui.Signal[string]
	asked      bool // state is being found out, or known
	busy       bool
}

const (
	asItWas  = "The file is as it was."
	hasThem  = "The file has these changes already."
	differs  = "The file changed on disk since: you'll see both, and choose."
	deleted  = "The file was deleted since: saving writes it again."
	noAgent  = "This agent isn't in agentyard now. You can copy the text."
	cantRead = "The file can't be read now: "
	openElse = "The file is open with other changes of yours. Save or close it first."
)

// offer reads what the last run left, before any file is open.
func (e *Editor) offer() {
	e.a.Recovery.Failed = func(agent, path string, err error) {
		e.a.Post(func() {
			if err == nil {
				e.a.CloseToast(noCopy(agent, path))
				return
			}
			e.a.Toast(ui.Toast{ID: noCopy(agent, path), Type: "warning", Title: "Unsaved changes to " + code.Short(path) + " (" + agent + ") have no safety copy",
				Description: "Save them soon: they'd be lost if agentyard stopped. " + code.Error(err).Error(), Timeout: -1})
		})
	}
	var out []*lost
	for _, c := range e.a.Recovery.Left() {
		out = append(out, &lost{Copy: c, state: ui.NewSignal(""), err: ui.NewSignal("")})
	}
	if n := len(e.a.Recovery.Damaged); n > 0 {
		e.a.Toast(ui.Toast{ID: "damaged", Type: "warning", Title: "The safety copies of unsaved changes to " + files(n) + " are damaged",
			Description: "They can't be brought back. What's left of them is kept for 30 days in " + filepath.Dir(e.a.Recovery.Damaged[0]) + ".", Timeout: -1})
	}
	if len(out) > 0 {
		e.left.Set(out)
		e.a.Recovered.Set(true)
	}
}

// compare finds out what's on disk for those that aren't known yet.
func (e *Editor) compare() {
	for _, l := range e.left.Peek() {
		if l.asked || !app.CanEdit(e.a.PeekAgent(l.Agent)) {
			continue
		}
		l.asked = true
		app.Go(e.a, func() (string, error) {
			st, err := e.a.Core.FileStat(l.Agent, "", l.Path)
			if err != nil || !st.Exists {
				return deleted, err
			}
			f, err := e.a.Core.FileRead(l.Agent, "", l.Path)
			switch {
			case err != nil:
				return "", err
			case f.Content == string(l.Text):
				return hasThem, nil
			case recovery.Hash(f.Content) != l.Base:
				return differs, nil
			}
			return asItWas, nil
		}, func(state string, err error) {
			if err != nil {
				l.asked = false // away, or no text any more: Restore says
				l.state.Set(cantRead + code.Text(err.Error()))
				return
			}
			l.state.Set(state)
		})
	}
}

// restore brings copies back, one after the other: as changes that aren't
// saved, in the file as it is now.
func (e *Editor) restore(ls ...*lost) {
	if len(ls) == 0 {
		return
	}
	l := ls[0]
	next := func(err error) {
		l.busy = false
		if err != nil {
			l.err.Set(code.Text(err.Error()))
		} else {
			e.settled(l)
		}
		e.restore(ls[1:]...)
	}
	if l.busy {
		return
	}
	l.busy = true
	l.err.Set("")
	if !app.CanEdit(e.a.PeekAgent(l.Agent)) {
		next(errors.New(noAgent))
		return
	}
	type now struct {
		stat control.FileStat
		file control.FileContent
	}
	app.Go(e.a, func() (n now, err error) {
		if n.stat, err = e.a.Core.FileStat(l.Agent, "", l.Path); err == nil && n.stat.Exists {
			n.file, err = e.a.Core.FileRead(l.Agent, "", l.Path)
		}
		return n, err
	}, func(n now, err error) {
		if err == nil {
			err = e.folder(l.Agent).recover(l.Copy, n.stat.Exists, n.file)
		}
		if err == nil {
			e.a.LookAt(app.Place{Agent: l.Agent})
			e.a.ShowPane(l.Agent, app.Editor)
		}
		next(err)
	})
}

// recover opens a file with a copy's text in it.
func (x *session) recover(c recovery.Copy, exists bool, f control.FileContent) error {
	text := string(c.Text)
	d := x.find(c.Path)
	if d != nil && (d.dirty.Peek() || d.saving.Peek()) {
		return errors.New(openElse)
	}
	if d == nil {
		d = x.newDoc(c.Path, f)
		x.docs.Set(append(slices.Clone(x.docs.Peek()), d))
	} else if exists {
		d.put(f.Content)
		d.saved(d.st.Buffer.Snapshot(), f.Content, f.Stat)
	}
	b := d.st.Buffer
	was := b.Snapshot()
	b.EndGroup()
	b.Set(text)
	if raw(b.Snapshot()) != text { // its line endings differ
		b.Reset(text)
		b.MarkSavedAt(was)
	}
	d.gone.Set(!exists)
	d.marks()
	if exists && recovery.Hash(f.Content) != c.Base {
		d.from = cmp.Or(c.Base, unknown)
	}
	d.copy.Adopt(c.ID) // now: on the way there the text may have been the disk's
	d.follow()
	if d.dirty.Peek() && exists && recovery.Hash(f.Content) != c.Base {
		d.clashes(found{d: d, text: f.Content, stat: f.Stat})
		d.keep()
	}
	x.opening.Set("")
	x.show(d)
	return nil
}

// discardLeft asks, then deletes copies.
func (e *Editor) discardLeft(ls ...*lost) {
	what := fmt.Sprintf("the unsaved changes to %d files", len(ls))
	if len(ls) == 1 {
		what = "the unsaved changes to " + code.Short(ls[0].Path)
	}
	e.a.Confirm(app.Confirm{Title: "Discard " + what + "?", Body: "They're from the last time agentyard ran, and can't be brought back after this.", Action: "Discard", Danger: true, Run: func() {
		for _, l := range ls {
			if l.busy {
				continue
			}
			if err := e.a.Recovery.Drop(l.ID); err != nil {
				l.err.Set(code.Text(err.Error()))
				continue
			}
			e.settled(l)
		}
	}})
}

func (e *Editor) settled(l *lost) {
	left := slices.DeleteFunc(slices.Clone(e.left.Peek()), func(x *lost) bool { return x == l })
	e.left.Set(left)
	if len(left) == 0 {
		e.a.Recovered.Set(false)
	}
}

func files(n int) string {
	if n == 1 {
		return "1 file"
	}
	return fmt.Sprintf("%d files", n)
}

// foot brings the offer back after "Later".
func (e *Editor) foot() {
	ui.DynamicOn(func() int { return len(e.left.Get()) }, func(n int) {
		if n > 0 {
			kit.FootLine(icon.Undo2, "Unsaved changes to "+files(n), "From the last time agentyard ran: restore or discard them", func() { e.a.Recovered.Set(true) })
		}
	})
}

func (e *Editor) recovered() {
	kit.Dialog{
		Title: "Restore unsaved changes?", Width: 620, Icon: icon.Undo2,
		Description: "agentyard stopped before these were saved. Restoring opens a file with your changes in it, still not saved.",
		Body: func() {
			ui.Watch(func() time.Time { return e.a.Snap.Get().At }, func(_, _ time.Time) { e.compare() })
			e.a.Post(e.compare)
			ui.Column().Style(kit.Wide, s.Gap(8)).Children(func() {
				ui.For(e.left.Get, func(l *lost) string { return l.ID }, e.row)
			})
		},
		Footer: func() {
			kit.Button(kit.Ghost, kit.MD, nil, "Not now", func() { e.a.Recovered.Set(false) })
			ui.DynamicOn(func() bool { return len(e.left.Get()) > 1 }, func(many bool) {
				if many {
					kit.Button(kit.Outline, kit.MD, nil, "Discard all", func() { e.discardLeft(e.left.Peek()...) })
					kit.Button(kit.Default, kit.MD, nil, "Restore all", func() { e.restore(e.left.Peek()...) })
				}
			})
		},
	}.Show(e.a.Recovered)
}

func (e *Editor) row(l *lost) {
	name := code.Short(l.Path)
	ui.Column().Role(ui.RoleGroup).Label(name).Style(kit.Wide, s.Gap(4), s.Padding(10, 12), s.Radius(10), s.BorderWidth(1), s.BorderColor(kit.Ring)).Children(func() {
		ui.Row().Style(kit.Row, kit.Wide, s.Gap(8)).Children(func() {
			ui.Text(name).Style(kit.One, kit.Grow, s.FontWeight(500)).Tooltip(code.Text(l.Path))
			ui.Text(l.Agent).Style(kit.Small, kit.One).TooltipTruncated()
			ui.Text("· "+kit.Stamp(l.At, time.Now())).Style(kit.Small, s.NoShrink(true))
		})
		ui.Text(func() string {
			if !app.CanEdit(e.a.Agent(l.Agent)) {
				if e.a.Snap.Get().At.IsZero() {
					return "Looking for the agent…"
				}
				return noAgent
			}
			if st := l.state.Get(); st != "" {
				return st
			}
			return "Comparing with the file…"
		}).Style(kit.Small).Hidden(func() bool {
			return l.err.Get() != "" && (l.state.Get() == "" || strings.HasPrefix(l.state.Get(), cantRead))
		}) // which says it
		ui.DynamicOn(l.err.Get, func(err string) {
			if err != "" {
				ui.Text("Not restored: "+err).Role(ui.RoleAlert).Style(kit.Small, s.TextColor(kit.Red))
			}
		})
		ui.Row().Style(kit.Row, s.Gap(6), s.PaddingTop(4)).Children(func() {
			kit.Button(kit.Outline, kit.SM, icon.Undo2, "Restore", func() { e.restore(l) }).
				Disabled(func() bool { return !app.CanEdit(e.a.Agent(l.Agent)) })
			kit.Button(kit.Ghost, kit.SM, icon.Copy, "Copy text", func() { ui.Current().WriteClipboard(string(l.Text)) })
			kit.Button(kit.Ghost, kit.SM, icon.Trash2, "Discard", func() { e.discardLeft(l) })
		})
	})
}
