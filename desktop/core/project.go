package core

// What a project has: its files, git and canvas, through the daemon and
// never read here, so a project on a linked machine opens the same way,
// over the daemon's link. Paths are relative to the project's folder, with
// forward slashes on every OS; the daemon keeps them inside it.

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/control"
	"github.com/guptap504/agentyard/internal/vcs"
	"github.com/guptap504/agentyard/internal/wire"
)

// What's read with a look is another branch or worktree of the project's repo,
// in its folder's place: "" is the folder itself, the others are in Places.

// FileList lists a folder of the agent's project ("" = the folder itself).
func (c *Core) FileList(agent, look, path string) (control.FileList, error) {
	return c.b.FileList(c.ctx, agent, look, path)
}

// FileRead reads a text file of the agent's project (up to 2 MB, no NUL
// bytes, UTF-8).
//
// A UTF-8 byte order mark, as many Windows programs put first in a file, is
// left out, and FileWrite puts it back: in an editor's text it's a character
// that nothing shows, which text typed at the top would come before.
func (c *Core) FileRead(agent, look, path string) (control.FileContent, error) {
	f, err := c.b.FileRead(c.ctx, agent, look, path)
	if err == nil {
		var marked bool
		f.Content, marked = strings.CutPrefix(f.Content, byteOrderMark)
		if look != "" { // it isn't written
			return f, nil
		}
		c.mu.Lock()
		if marked {
			if c.marked == nil {
				c.marked = map[[2]string]bool{}
			}
			c.marked[[2]string{agent, path}] = true
		} else {
			delete(c.marked, [2]string{agent, path})
		}
		c.mu.Unlock()
	}
	return f, err
}

const byteOrderMark = "\ufeff"

// FileWrite saves a file of the agent's project. With base (its stat when
// it was read), a file that changed on disk since isn't written: the
// answer says conflict, with the file's stat now.
func (c *Core) FileWrite(agent, path, content string, base *control.FileStat) (control.FileWritten, error) {
	c.mu.Lock()
	marked := c.marked[[2]string{agent, path}]
	c.mu.Unlock()
	if marked {
		content = byteOrderMark + strings.TrimPrefix(content, byteOrderMark)
	}
	return c.b.FileWrite(c.ctx, agent, path, content, base)
}

// FileStat is a file's size and mtime, for watching it.
func (c *Core) FileStat(agent, look, path string) (control.FileStat, error) {
	return c.b.FileStat(c.ctx, agent, look, path)
}

// FileNames is every file of the agent's project by its path in the folder,
// less what git ignores.
func (c *Core) FileNames(agent, look string) (control.FileNames, error) {
	return c.b.FileNames(c.ctx, agent, look)
}

// FileSearch finds a text in those files, on the project's machine: the first
// lines that have it, by file and line. It blocks until they're found. Each
// call ends the one before it, here and where it searches, as a search typed
// further does; one whose query is too short to search for (q.Short) only
// does that, which is how a search is let go of. fresh lists the project's
// files anew: the first search after the user starts to.
func (c *Core) FileSearch(agent, look string, q control.FileQuery, fresh bool) (control.FileFound, error) {
	ctx, cancel := context.WithCancel(c.ctx)
	defer cancel()
	c.mu.Lock()
	before := c.search
	c.search = &cancel
	if c.searches == "" {
		c.searches = "app-" + rand.Text()
	}
	session := c.searches
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		if c.search == &cancel {
			c.search = nil
		}
		c.mu.Unlock()
	}()
	if before != nil {
		(*before)()
	} else if q.Short() {
		return control.FileFound{Matches: []control.FileMatch{}}, nil // none to end, nothing to find
	}
	return c.b.FileSearch(ctx, agent, look, q, session, fresh)
}

// GitStatus is the agent's project's repo for the git pane: its branch,
// changes, and whether it may be changed now (not while the agent works).
func (c *Core) GitStatus(agent, look string) (control.GitStatus, error) {
	var p control.GitStatusParams
	p.Look = look
	return c.b.GitStatus(c.ctx, agent, p)
}

// Places are the branches and the worktrees of the agent's project's repo
// that can be looked at, and whether there are more.
func (c *Core) Places(agent string) (ps []vcs.Place, more bool, err error) {
	st, err := c.b.GitStatus(c.ctx, agent, control.GitStatusParams{Places: true})
	if err == nil && st.Places == nil { // it read the folder's status
		if _, host, far := strings.Cut(agent, "@"); far {
			err = fmt.Errorf("%s's agentyard is older than this one: update %s in Machines to look at its other branches", host, host)
		} else {
			err = errors.New("the daemon is older than this app: restart it to look at other branches (agentyard daemon restart; agents keep running)")
		}
	}
	return st.Places, st.MorePlaces, err
}

// GitDiff is one file's change: staged (HEAD to the index) or not (the
// index to the file); orig is a staged rename's old path. With a look, Since
// is what its commits changed.
func (c *Core) GitDiff(agent string, p control.GitDiffParams) (control.GitDiff, error) {
	return c.b.GitDiff(c.ctx, agent, p)
}

// GitDo is one of the git pane's writes (op: stage, unstage, discard,
// commit, switch, fetch, pull, push, unlock); it returns the repo after.
func (c *Core) GitDo(agent string, p control.GitDoParams) (control.GitStatus, error) {
	return c.b.GitDo(c.ctx, agent, p)
}

// CanvasLoad reads an agent's canvas (an empty one if it has none yet), made
// safe to show: deleted elements included, so a merge keeps deletions. An
// agent's change to it comes as a Progress with op progress.OpCanvas.
func (c *Core) CanvasLoad(agent string) (control.CanvasScene, error) {
	return c.b.CanvasLoad(c.ctx, agent)
}

// CanvasSave merges the page's elements (JSON, deleted ones included) and
// its new files (JSON by file id, or "") into the agent's canvas, and
// returns the canvas as merged: it has the agent's changes too.
func (c *Core) CanvasSave(agent, elements, files string) (control.CanvasScene, error) {
	return c.b.CanvasSave(c.ctx, agent, elements, files)
}

// ---- tabs and ports

// TabState is what shows on the agent's tabs (the program in front,
// progress, bells) and the ports its programs listen on.
func (c *Core) TabState(agent string) (wire.TabState, error) { return c.b.TabState(c.ctx, agent) }

// Forward forwards one of the agent's ports to this machine's 127.0.0.1:
// your click. It's remembered until you close it.
func (c *Core) Forward(agent string, port int) (wire.TabState, error) {
	return c.b.Forward(c.ctx, agent, port, true)
}

// Unforward closes this machine's forward to one of the agent's ports.
func (c *Core) Unforward(agent string, port int) (wire.TabState, error) {
	return c.b.Forward(c.ctx, agent, port, false)
}

// SetAutoForward writes defaults.forward_ports: auto (true) or ask.
func (c *Core) SetAutoForward(auto bool) error {
	mode := config.ForwardAsk
	if auto {
		mode = config.ForwardAuto
	}
	return c.b.SetForwardPorts(c.ctx, mode)
}

// OpenPort opens a port's URL in the browser: only this machine's loopback
// (what TabState gives), never another address a sandbox named.
func (c *Core) OpenPort(raw string) error {
	if !loopbackURL(raw) {
		return errors.New("only a localhost URL opens from a port")
	}
	return c.sys.OpenExternal(raw)
}

func loopbackURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil {
		return false
	}
	switch u.Hostname() {
	case "localhost", "127.0.0.1", "::1":
	default:
		return false
	}
	p, err := strconv.Atoi(u.Port())
	return err == nil && p > 0 && p < 65536
}

// webURL is a link that may leave the app.
func webURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Hostname() != ""
}
