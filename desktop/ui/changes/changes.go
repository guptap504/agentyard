// Package changes is the git pane beside the editor's files: the project's
// conflicts, staged and other changes, a diff of each, staging, discarding,
// commits, branches and sync. Of another branch or worktree that's looked at
// (app.Place) it shows what changed there, to read.
//
// Git runs on the machine the project's folder is on, through the daemon,
// never in the agent's sandbox, and commits and pushes are the user's own.
// Reads are always there; a write waits while the agent is in a turn. The
// daemon holds to that and says why in the status; here the buttons only
// follow it.
package changes

import (
	"cmp"
	"fmt"
	"net/url"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/guptap504/agentyard/desktop/core"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/code"
	"github.com/guptap504/agentyard/internal/control"
	"github.com/guptap504/agentyard/internal/vcs"
)

// Changes are the git panes of all agents. The editor shows them (its Side).
type Changes struct {
	a       *app.App
	repos   map[app.Place]*repo
	drafts  map[app.Place]string // commit messages of closed editors
	unified *ui.Signal[bool]     // diffs show one text over the other
	wrap    *ui.Signal[bool]
}

// New is the pane.
func New(a *app.App) *Changes {
	c := &Changes{a: a, repos: map[app.Place]*repo{}, drafts: map[app.Place]string{}, unified: ui.NewSignal(false), wrap: ui.NewSignal(false)}
	c.readPrefs()
	app.On(a, func(core.PrefsChanged) { c.readPrefs() })
	return c
}

func (c *Changes) readPrefs() {
	c.unified.Set(core.Pref(c.a.Core, "diff-unified", false))
	c.wrap.Set(core.Pref(c.a.Core, "diff-wrap", false))
}

// selection is the diff on screen: a file's staged change (HEAD to the
// index) or the other (to the file); or what a branch that's looked at changed
// since it left its base.
type selection struct {
	Path, Orig    string
	Staged, Since bool
}

// repo is what's kept of a repo until its editor closes.
type repo struct {
	c      *Changes
	a      *app.App
	agent  string
	at     app.Place // the folder, or what's looked at: only to read
	status *app.Load[control.GitStatus]
	busy   *ui.Signal[string] // the write under way, "" none
	sel    *ui.Signal[selection]
	diff   *app.Load[control.GitDiff]
	shown  *editor.DiffState // the diff on screen, nil none

	message *ui.Signal[string]
	amend   *ui.Signal[bool]
	naming  *ui.Signal[bool] // the new branch's name is being typed
	name    *ui.Signal[string]
	closed  *ui.Set[string] // sections folded away

	took  time.Duration // how long the last status took
	next  time.Time     // when a change on disk may ask for another
	later bool          // one is to be asked for then
}

func (c *Changes) repo(at app.Place) *repo {
	r := c.repos[at]
	if r != nil {
		return r
	}
	r = &repo{c: c, a: c.a, agent: at.Agent, at: at, busy: ui.NewSignal(""), sel: ui.NewSignal(selection{}), message: ui.NewSignal(c.drafts[at]), amend: ui.NewSignal(false),
		naming: ui.NewSignal(false), name: ui.NewSignal(""), closed: ui.NewSet[string]()}
	r.status = app.NewLoad(c.a, func() (control.GitStatus, error) {
		began := time.Now()
		st, err := c.a.Core.GitStatus(at.Agent, at.Look)
		took := time.Since(began)
		c.a.Post(func() { r.took, r.next = took, time.Now().Add(2*took) })
		return st, code.Error(err)
	})
	r.diff = app.NewLoad[control.GitDiff](c.a, nil)
	c.repos[at] = r
	return r
}

// Status is an agent's repo as last read; ok is false until it was. It
// follows it.
func (c *Changes) Status(at app.Place) (st control.GitStatus, ok bool) {
	r := c.repo(at)
	return r.status.Value.Get(), r.status.Ready.Get()
}

// Refresh reads it again.
func (c *Changes) Refresh(at app.Place) { c.repo(at).status.Reload() }

// Changed is Refresh for something that changed on disk, which an agent at
// work does all the time: a repo so big that its status takes long isn't
// read without a pause.
func (c *Changes) Changed(at app.Place) {
	r := c.repo(at)
	wait := time.Until(r.next)
	switch {
	case r.later:
	case wait <= 0:
		r.status.Reload()
	default:
		r.later = true
		time.AfterFunc(wait, func() {
			c.a.Post(func() {
				r.later = false
				if c.repos[at] == r {
					r.status.Reload()
				}
			})
		})
	}
}

// Diff is the path of the file whose diff is over the files, "" for none.
// It follows it.
func (c *Changes) Diff(at app.Place) string { return c.repo(at).sel.Get().Path }

// CloseDiff takes the diff away.
func (c *Changes) CloseDiff(at app.Place) { c.repo(at).show(selection{}) }

// Find opens the diff's find bar.
func (c *Changes) Find(at app.Place) {
	if d := c.repo(at).shown; d != nil {
		d.Focus()
		d.Run(editor.Find)
	}
}

// Forget drops what's kept of an agent, as its editor closes: all but a
// commit message being written, which nobody asked about.
func (c *Changes) Forget(at app.Place) {
	delete(c.drafts, at)
	if r := c.repos[at]; r != nil {
		if m := r.message.Peek(); strings.TrimSpace(m) != "" {
			c.drafts[at] = m
		}
		delete(c.repos, at)
	}
}

// Count is how many files changed, in what's looked at also since it left its
// base. It follows the repo.
func (c *Changes) Count(at app.Place) int {
	st, _ := c.Status(at)
	paths := map[string]bool{}
	for _, f := range slices.Concat(st.Files, st.Since) {
		paths[f.Path] = true
	}
	return len(paths)
}

func (r *repo) show(sel selection) {
	if r.sel.Peek() == sel {
		return
	}
	r.sel.Set(sel)
	if sel.Path == "" {
		return
	}
	r.diff.Fetch(func() (control.GitDiff, error) {
		p := control.GitDiffParams{Path: sel.Path, Orig: sel.Orig, Staged: sel.Staged, Since: sel.Since}
		p.Look = r.at.Look
		d, err := r.a.Core.GitDiff(r.agent, p)
		return d, code.Error(err)
	})
}

// ---- writes

var failed = map[string]string{
	control.GitStage: "Not staged", control.GitUnstage: "Not unstaged", control.GitDiscard: "Not discarded", control.GitCommit: "Not committed",
	control.GitSwitch: "The branch didn't change", control.GitFetch: "Fetch failed", control.GitPull: "Pull failed", control.GitPush: "Push failed",
	control.GitUnlock: "The lock wasn't removed",
}

// do is one write, when none is under way; then follows a success.
func (r *repo) do(p control.GitDoParams, done string, then ...func()) {
	if r.busy.Peek() != "" {
		return
	}
	r.busy.Set(p.Op)
	app.Go(r.a, func() (control.GitStatus, error) { return r.a.Core.GitDo(r.agent, p) }, func(st control.GitStatus, err error) {
		r.busy.Set("")
		id := "git:" + r.agent
		if err != nil {
			r.a.Toast(ui.Toast{ID: id, Type: "error", Title: failed[p.Op], Description: code.Error(err).Error(), Timeout: -1})
			r.status.Reload()
			return
		}
		r.a.CloseToast(id)
		r.status.Set(st)
		if done != "" {
			r.a.Toast(ui.Toast{ID: id, Type: "success", Title: done})
		}
		for _, fn := range then {
			fn()
		}
	})
}

// can says whether a write may be asked for now.
func (r *repo) can() bool { return r.status.Value.Get().Writable && r.busy.Get() == "" }

func (r *repo) peekCan() bool { return r.status.Value.Peek().Writable && r.busy.Peek() == "" }

func (r *repo) stage(fs ...vcs.File) {
	r.do(control.GitDoParams{Op: control.GitStage, Paths: paths(fs, false)}, "")
}

// unstage takes both names of a rename back.
func (r *repo) unstage(fs ...vcs.File) {
	r.do(control.GitDoParams{Op: control.GitUnstage, Paths: paths(fs, true)}, "")
}

func paths(fs []vcs.File, orig bool) []string {
	var out []string
	for _, f := range fs {
		out = append(out, f.Path)
		if orig && f.Orig != "" {
			out = append(out, f.Orig)
		}
	}
	return out
}

func (r *repo) discard(fs ...vcs.File) {
	seen := &vcs.Seen{Discard: true}
	for _, f := range fs {
		if f.Work == "?" {
			seen.Untracked = append(seen.Untracked, f.Path)
		}
	}
	untracked := len(seen.Untracked)
	title, body := fmt.Sprintf("Discard %d files' changes?", len(fs)), "Unstaged changes go back to what's staged or committed. This can't be undone."
	if len(fs) == 1 {
		title = "Discard the changes to " + code.Short(path.Base(fs[0].Path)) + "?"
	}
	switch {
	case untracked == 1 && len(fs) == 1:
		title, body = "Delete "+code.Short(path.Base(fs[0].Path))+"?", "It's untracked: git has no copy of it. This can't be undone."
	case untracked == len(fs):
		body = "Untracked files are deleted. " + body
	case untracked == 1:
		body = "1 untracked file is deleted. " + body
	case untracked > 0:
		body = fmt.Sprintf("%d untracked files are deleted. ", untracked) + body
	}
	r.a.Confirm(app.Confirm{Title: title, Body: body, Action: "Discard", Danger: true, Run: func() {
		r.do(control.GitDoParams{Op: control.GitDiscard, Paths: paths(fs, false), Seen: seen}, "")
	}})
}

// commitOff says whether there is nothing to commit, or no message.
func (r *repo) commitOff() bool {
	amend, message := r.amend.Get(), r.message.Get()
	return !r.can() || !amend && (!committable(r.status.Value.Get()) || strings.TrimSpace(message) == "")
}

// committable says whether there is something to commit: what's staged, or a
// merge whose conflicts all went our way, which leaves nothing staged.
func committable(st control.GitStatus) bool {
	conflicts, staged, _ := sections(st)
	return len(staged) > 0 || st.Op == "merge" && len(conflicts) == 0
}

func (r *repo) commit() {
	if ui.Untrack(r.commitOff) {
		return
	}
	st := r.status.Value.Peek()
	p := control.GitDoParams{Op: control.GitCommit, Message: r.message.Peek(), Amend: r.amend.Peek(), Seen: &vcs.Seen{Branch: st.Branch}}
	if p.Amend || st.Branch == "" {
		p.Seen.Head = st.Head
	}
	r.do(p, "", func() {
		if r.message.Peek() == p.Message {
			r.message.Set("")
		}
		r.amend.Set(false)
	})
}

// where says whose login a sync uses.
func (r *repo) where() string {
	if _, host, ok := strings.Cut(r.agent, "@"); ok {
		return "on " + host
	}
	return "on this computer"
}

func (r *repo) push() {
	st := r.status.Value.Peek()
	to := cmp.Or(st.PushTo, st.Upstream, st.Remote+"/"+st.Branch) // a machine's older agentyard has no PushTo
	address := st.PushURL
	if address == "" {
		address = st.Remote
	}
	r.a.Confirm(app.Confirm{Title: "Push " + code.Short(st.Branch) + " to " + code.Short(to) + "?",
		Body:   "To " + code.Short(noLogin(address)) + ", with your own git login " + r.where() + ".",
		Action: "Push", Run: func() {
			r.do(control.GitDoParams{Op: control.GitPush, Seen: &vcs.Seen{Branch: st.Branch, PushTo: st.PushTo, PushURL: st.PushURL}}, "Pushed "+code.Short(st.Branch))
		}})
}

// noLogin is a remote's address without the token some have in it.
func noLogin(raw string) string {
	if a, b, ok := strings.Cut(raw, " and "); ok { // a remote may have more than one
		return noLogin(a) + " and " + noLogin(b)
	}
	if u, err := url.Parse(raw); err == nil && u.User != nil && u.Scheme != "ssh" {
		u.User = nil
		return u.String()
	}
	return raw
}

func (r *repo) switchTo(branch string, create bool) {
	done := "On " + code.Short(branch)
	if create {
		done = "Made " + code.Short(branch)
	}
	r.do(control.GitDoParams{Op: control.GitSwitch, Branch: branch, Create: create}, done)
}

func (r *repo) unlock() {
	r.a.Confirm(app.Confirm{Title: "Remove the repo's index.lock?",
		Body:   "Only if no git is running there: a git that crashed leaves it behind, and while it's there nothing can change the repo. Removing it from under a git that's running can damage the index.",
		Action: "Remove the lock", Danger: true, Run: func() { r.do(control.GitDoParams{Op: control.GitUnlock}, "") }})
}
