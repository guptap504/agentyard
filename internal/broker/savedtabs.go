package broker

// An agent's tabs come back at its next start (P-tabs): a VM, sandbox or
// harness stop ends what runs in them, and Rex removes a session with no
// windows left, so agentyard keeps what its tabs were and reopens them in
// the same order, with the same names, focus and folders.
//
// What a tab ran can't survive its sandbox: a shell comes back as a fresh
// shell in its folder, and a tab that ran a command comes back as a shell
// there that says what ran, never running it again (it may have side
// effects). A spec windows: entry is the exception: it reopens as the
// spec says. Tabs still open (a Mac tab of a sandboxed agent, every tab
// after a daemon restart) stay as they are, in their place. A tab closed
// while the agent ran stays closed; a removed agent's tabs are forgotten.
//
// Windows are named by Rex's IDs, never by label: two tabs may share one.

import (
	"cmp"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"maps"
	"os"
	pathpkg "path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/driver"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/spec"
)

// savedTabs is an agent's session as it last was while the agent ran.
type savedTabs struct {
	Session string     `json:"session"`          // the Rex session ID they were in
	Server  string     `json:"server,omitempty"` // its server (agentRecord.Server)
	Tabs    []savedTab `json:"tabs"`
}

// tabOf is the saved tab of a window, if it's a VM one.
func (s *savedTabs) tabOf(window string) (savedTab, bool) {
	for _, t := range s.Tabs {
		if window != "" && t.Window == window && !t.Agent && t.Kind == tabVM {
			return t, true
		}
	}
	return savedTab{}, false
}

// savedTab is one window of it.
type savedTab struct {
	Window string `json:"window"`          // its Rex window ID
	Agent  bool   `json:"agent,omitempty"` // the agent's own: only its place counts
	Label  string `json:"label,omitempty"`
	// Kind is tabVM, tabHost or tabOwn; "" for a tab of an unisolated
	// agent (it runs on this machine as the agent does).
	Kind    string `json:"kind,omitempty"`
	Dir     string `json:"dir,omitempty"`     // where its program was: in the sandbox for a sandbox tab
	Command string `json:"command,omitempty"` // what it ran, if not a plain shell
	By      string `json:"by,omitempty"`      // the agent that opened it (agentyard_open_tab)
	Focus   bool   `json:"focus,omitempty"`   // the session's active window
}

// tabsSnap is what reading an agent's tabs needs, taken under the lock.
type tabsSnap struct {
	rex                 driver.Rex
	sid, own, server    string
	kinds, opened, cmds map[string]string
	subs                map[string]bool // its subagents' blocks
	host, inVM          bool            // unisolated; its session is on its VM's own Rex server
	read                map[string]tabRead
	changes             map[string]int
}

// tabRead is a tab's folder and program as read last, which takes Rex three
// processes: a session of many tabs isn't read whole for each program that
// starts in one of them.
type tabRead struct {
	at                       time.Time
	changes                  int // agent.tabChanges then
	reported, local, command string
}

// tabReadFor is how long it's taken as it was: a shell's cd may be told of
// by nobody.
const tabReadFor = time.Minute

// snapLocked takes it; ok is false if the agent has no session to read.
// Callers hold mu.
func (b *Broker) snapLocked(a *agent) (tabsSnap, bool) {
	if b.closed || a.removed || a.block.ID == "" || a.restoring > 0 || config.SubOf(a.addr) != "" { // a subagent's only tab is its own
		return tabsSnap{}, false
	}
	subs := map[string]bool{} // its subagents' own tabs, which come with them
	for _, o := range b.crew(a) {
		subs[o.block.ID], subs[o.deadLaunch.ID] = true, true
	}
	return tabsSnap{subs: subs, rex: b.rexOf(a), sid: a.block.SessionID, own: a.block.ID, server: b.serverOfLocked(a),
		kinds: clonedMap(a.tabs), opened: clonedMap(a.opened), cmds: clonedMap(a.tabCmd), host: b.unisolated(a.spec), inVM: a.spec != nil && a.spec.RexInVM(),
		read: a.tabRead, changes: maps.Clone(a.tabChanges)}, true
}

// captureTabs records the agent's tabs while its harness runs, so tabs
// that its sandbox's end took with it (VM gone, harness gone) never count
// as closed. Called without the lock.
func (b *Broker) captureTabs(a *agent) {
	b.mu.Lock()
	if a.saving {
		a.saveAgain = true
		b.mu.Unlock()
		return
	}
	sn, ok := b.snapLocked(a)
	if !ok || a.spawning {
		b.mu.Unlock()
		return
	}
	a.saving = true
	b.mu.Unlock()
	defer func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		again := a.saveAgain
		a.saving, a.saveAgain = false, false
		if again && !b.closed {
			b.captureSoon(a)
		}
	}()
	if p, err := sn.rex.Process(b.ctx, sn.sid, sn.own); err != nil || p.Exited {
		return
	}
	out, read := b.readTabs(sn)
	if out == nil {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	a.tabRead = read
	maps.DeleteFunc(a.tabChanges, func(blk string, _ int) bool { _, open := read[blk]; return !open })
	if a.removed || a.block.ID != sn.own || a.restoring > 0 {
		return // it stopped, restarted or is being restored meanwhile
	}
	a.saved = out
	b.persistLocked()
}

// saveTabsSettle is how long a change in a tab waits for more before the
// tabs are recorded again.
var saveTabsSettle = time.Second

// saveTabsSoon records the tabs of the agent whose session this is, a
// moment after a tab's folder or program changed (block, not the agent's
// own). Callers hold mu.
func (b *Broker) saveTabsSoon(session, block string) {
	a := b.agentOfSession(session)
	if a == nil || block == "" || block == a.block.ID {
		return
	}
	if a.tabChanges == nil {
		a.tabChanges = map[string]int{}
	}
	a.tabChanges[block]++
	b.captureSoon(a)
}

// captureSoon is captureTabs once for a burst of changes. Callers hold mu.
func (b *Broker) captureSoon(a *agent) {
	if a.saveCue != nil {
		return
	}
	a.saveCue = b.clk.AfterFunc(saveTabsSettle, func() {
		b.mu.Lock()
		a.saveCue = nil
		closed := b.closed
		b.mu.Unlock()
		if !closed {
			b.captureTabs(a)
		}
	})
}

// keepTabs records the tabs of an agent being stopped now (sn taken
// before the stop), which are still open. Called without the lock.
func (b *Broker) keepTabs(a *agent, sn tabsSnap) {
	sn.read = nil // all of it, as it is now
	out, _ := b.readTabs(sn)
	if out == nil {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if !a.removed {
		a.saved = out
		b.persistLocked()
	}
}

// readTabs reads the session's tabs (nil if it can't), and says what it read
// of each block or knew (sn.read). Called without the lock.
func (b *Broker) readTabs(sn tabsSnap) (*savedTabs, map[string]tabRead) {
	rex, sid, own := sn.rex, sn.sid, sn.own
	kinds, opened, cmds, host, server := sn.kinds, sn.opened, sn.cmds, sn.host, sn.server
	wins, err := rex.Layout(b.ctx, sid)
	if err != nil {
		return nil, nil
	}
	now, seen := b.clk.Now(), map[string]tabRead{}
	v, _ := rex.View(b.ctx, sid)
	out := &savedTabs{Session: sid, Server: server, Tabs: []savedTab{}}
	for _, w := range wins {
		t := savedTab{Window: w.ID, Label: w.Label, Focus: w.ID == v.ActiveWindow}
		if slices.Contains(w.Blocks, own) {
			t.Agent, t.Label = true, ""
			out.Tabs = append(out.Tabs, t)
			continue
		}
		if len(w.Blocks) == 0 || slices.ContainsFunc(w.Blocks, func(blk string) bool { return sn.subs[blk] }) {
			continue
		}
		blk := w.Blocks[0]
		if opened[blk] == CheckSender {
			continue // each check opens its own
		}
		t.Kind, t.By, t.Command = kinds[blk], opened[blk], cmds[blk]
		switch {
		case host && t.Kind == tabVM:
			t.Kind = "" // an unisolated agent's shells are this machine's
		case t.Kind == "" && sn.inVM:
			t.Kind = tabVM // its VM's server has only the VM's tabs
		case t.Kind == "" && !host:
			t.Kind = tabHost // not replaced, not opened by agentyard: a tab of this machine's
		}
		is, known := sn.read[blk]
		if !known || is.changes != sn.changes[blk] || now.Sub(is.at) > tabReadFor {
			is = tabRead{at: now, changes: sn.changes[blk]}
			var err error
			if is.reported, is.local, err = rex.Dir(b.ctx, sid, blk); errors.Is(err, driver.ErrNoBlock) {
				continue // closed meanwhile
			}
			if t.Command == "" && t.Kind != tabVM {
				// What runs in front of its shell (the shell itself is the
				// block's own program: a wrapper's exec, so not a command).
				p, perr := rex.Process(b.ctx, sid, blk)
				if perr == nil && p.Started && !p.ForegroundSelf && !isShell(p.Foreground) {
					is.command = p.Foreground
				}
				err = cmp.Or(err, perr)
			}
			if err != nil {
				is.at = time.Time{} // read it again
			}
		}
		seen[blk] = is
		switch {
		case sn.inVM:
			t.Dir = firstOf(is.reported, is.local) // its server runs in the VM: both are the VM's
		case t.Kind == tabVM:
			t.Dir = is.reported // only the shell in the sandbox can say
		default:
			t.Dir = firstOf(is.local, is.reported)
		}
		t.Command = firstOf(t.Command, is.command)
		out.Tabs = append(out.Tabs, t)
	}
	return out, seen
}

// reopenTabs reopens the tabs the agent's last run had that its session
// lacks, in their order, then focuses the one that was. specWins are this
// start's windows: entries. Called without the lock, after the agent's
// window opened.
func (b *Broker) reopenTabs(addr string, specWins []config.Window) {
	b.mu.Lock()
	a := b.agents[addr]
	if a == nil || a.removed || a.saved == nil || a.block.ID == "" {
		b.mu.Unlock()
		return
	}
	saved := *a.saved
	saved.Tabs = slices.Clone(saved.Tabs)
	rex, sid, own := b.rexOf(a), a.block.SessionID, a.block.ID
	server, s := b.serverOfLocked(a), a.spec
	host := b.unisolated(s)
	a.restoring++
	b.mu.Unlock()
	defer func() {
		b.mu.Lock()
		a.restoring--
		b.mu.Unlock()
		b.captureTabs(a)
	}()
	wins, err := rex.Layout(b.ctx, sid)
	if err != nil {
		return
	}
	have, agentWin := map[string]bool{}, ""
	for _, w := range wins {
		have[w.ID] = true
		if slices.Contains(w.Blocks, own) {
			agentWin = w.ID
		}
	}
	var order, reopened, failed []string
	focus := ""
	for _, t := range saved.Tabs {
		id := ""
		switch {
		case t.Agent:
			id = agentWin
		case have[t.Window]:
			id = t.Window // still open
		case (t.Kind == tabHost || t.Kind == tabOwn) && saved.Server != server:
			continue // a Mac tab on the server it ran on before: it stays there
		default:
			w, how := b.reopenSpec(s, host, t, specWins)
			o, err := b.OpenWindow(addr, w)
			if err != nil {
				failed = append(failed, fmt.Sprintf("%s (%v)", firstOf(t.Label, "a tab"), err))
				continue
			}
			id = o.Block.Window
			if id == "" {
				id = windowOf(rex, b, sid, o.Block.ID)
			}
			b.mu.Lock()
			if how != "" {
				if a.tabCmd == nil {
					a.tabCmd = map[string]string{}
				}
				a.tabCmd[o.Block.ID] = t.Command // what it ran stays known, for the next stop
			}
			b.mu.Unlock()
			reopened = append(reopened, o.Label+how)
		}
		if id == "" {
			continue
		}
		order = append(order, id)
		if t.Focus {
			focus = id
		}
	}
	// Their order, if it isn't (the agent's new window opened last), and
	// the focus they had.
	var now []string
	if ws, err := rex.Layout(b.ctx, sid); err == nil {
		for _, w := range ws {
			if slices.Contains(order, w.ID) {
				now = append(now, w.ID)
			}
		}
	}
	if !slices.Equal(now, order) {
		for _, id := range order {
			_ = rex.MoveWindow(b.ctx, sid, id)
		}
	}
	if focus != "" {
		_ = rex.FocusWindow(b.ctx, sid, focus)
	}
	if len(reopened) == 0 && len(failed) == 0 {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(reopened) > 0 {
		msg := fmt.Sprintf("reopened %s as they were when it stopped: %s", nTabs(len(reopened)), strings.Join(reopened, ", "))
		if !host {
			msg += "; what ran in them ended with its sandbox, so each is a fresh shell in its folder"
		}
		b.note(addr, progress.OpTabs, progress.StepTabs, msg, map[string]any{"action": "reopened", "tabs": len(reopened)})
	}
	if len(failed) > 0 {
		b.note(addr, progress.OpTabs, progress.StepTabs, "couldn't reopen "+strings.Join(failed, ", "), map[string]any{"action": "failed"})
	}
}

// reopenSpec is how a saved tab opens again: as the spec says for a
// windows: entry of the same name and kind, else a shell in its folder,
// one that first says what ran there if something did. how says that
// for the note.
func (b *Broker) reopenSpec(s *spec.Spec, host bool, t savedTab, specWins []config.Window) (WindowSpec, string) {
	w := WindowSpec{Label: t.Label, Host: t.Kind == tabHost || t.Kind == tabOwn, By: t.By}
	for _, sw := range specWins {
		if sw.Name == t.Label && sw.Host == w.Host {
			w.Command = sw.Command
			return w, ""
		}
	}
	w.Dir = b.reopenDir(s, host, w.Host, t.Dir)
	if t.Command == "" {
		return w, ""
	}
	note := "agentyard: this tab ran " + t.Command + " before " + s.Name + " stopped; it isn't run again on its own"
	w.Raw, w.Note = true, note // agentyard's own shell, which says so
	switch {
	case !w.Host && !host: // in the sandbox, whose shell is bash, set up as its plain shells are
		w.Command = []string{"/bin/sh", "-c", `printf '%s\n' "$1"; export SHELL=/bin/bash PROMPT_COMMAND="$2"; exec /bin/bash -l`, "agentyard-tab", note,
			strings.TrimPrefix(spec.ReportDir, "PROMPT_COMMAND=")}
	case runtime.GOOS != "windows":
		w.Command = []string{"/bin/sh", "-c", `printf '%s\n' "$1"; exec "${SHELL:-/bin/sh}" -l`, "agentyard-tab", note}
	default: // a host shell on Windows is PowerShell
		w.Command = psNoteShell(note)
	}
	return w, " (it ran " + t.Command + ")"
}

// reopenDir is the folder a reopened tab starts in: where it was, if
// that's still there (in a sandbox, only under its workspace, which
// outlives it), else "" for the usual one.
func (b *Broker) reopenDir(s *spec.Spec, host, onHost bool, dir string) string {
	if dir == "" {
		return ""
	}
	if onHost || host {
		if fi, err := os.Stat(dir); err != nil || !fi.IsDir() || !filepath.IsAbs(dir) {
			return ""
		}
		return dir
	}
	ws := s.Workdir()
	if c := pathpkg.Clean(dir); c == ws || strings.HasPrefix(c, ws+"/") {
		return c
	}
	return ""
}

// windowOf is the window holding block, by the session's layout.
func windowOf(rex driver.Rex, b *Broker, sid, block string) string {
	wins, err := rex.Layout(b.ctx, sid)
	if err != nil {
		return ""
	}
	for _, w := range wins {
		if slices.Contains(w.Blocks, block) {
			return w.ID
		}
	}
	return ""
}

func clonedMap(m map[string]string) map[string]string {
	out := make(map[string]string, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

func firstOf(s ...string) string {
	for _, v := range s {
		if v != "" {
			return v
		}
	}
	return ""
}

func nTabs(n int) string {
	if n == 1 {
		return "1 tab"
	}
	return fmt.Sprintf("%d tabs", n)
}

// isShell says a foreground program is a shell (or none): nothing to note.
func isShell(prog string) bool {
	switch strings.TrimPrefix(filepath.Base(prog), "-") {
	case "", "sh", "bash", "zsh", "fish", "dash", "ksh", "tcsh", "csh", "nu", "login", "pwsh", "powershell", "pwsh.exe", "powershell.exe", "cmd.exe":
		return true
	}
	return false
}

// psNoteShell is a PowerShell that first prints note. The script is
// passed encoded (-EncodedCommand: base64 of UTF-16LE), so nothing in the
// note needs quoting for a command line.
func psNoteShell(note string) []string {
	script := "Write-Host '" + strings.ReplaceAll(note, "'", "''") + "'"
	u := utf16.Encode([]rune(script))
	b := make([]byte, 2*len(u))
	for i, c := range u {
		binary.LittleEndian.PutUint16(b[2*i:], c)
	}
	return []string{"powershell.exe", "-NoLogo", "-NoExit", "-EncodedCommand", base64.StdEncoding.EncodeToString(b)}
}
