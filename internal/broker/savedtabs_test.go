package broker

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf16"

	"github.com/guptap504/agentyard/internal/driver"
	"github.com/guptap504/agentyard/internal/spec"
)

func windowsOf(t *testing.T, h *harness, session string) []driver.Window {
	t.Helper()
	ws, err := h.rex.Layout(context.Background(), session)
	if err != nil {
		t.Fatal(err)
	}
	return ws
}

func labelsOf(ws []driver.Window) []string {
	var out []string
	for _, w := range ws {
		out = append(out, w.Label)
	}
	return out
}

// A stop takes the VM's tabs with it; the next start reopens them in
// their order, with their names, folders and focus: a shell as a fresh
// shell where it was, a tab that ran a command as a shell that says what
// ran (never running it again). A Mac tab that outlived the VM keeps its
// window and place; a tab closed while the agent ran stays closed.
func TestTabsReopened(t *testing.T) {
	h := newHarness(t, withStore())
	be := h.up("backend")
	open := func(w WindowSpec) Opened {
		t.Helper()
		o, err := h.b.OpenWindow("backend", w)
		if err != nil {
			t.Fatal(err)
		}
		return o
	}
	logs := open(WindowSpec{Label: "logs"})
	dev := open(WindowSpec{Label: "dev", Command: []string{"npm", "run", "dev"}, By: "backend"})
	gone := open(WindowSpec{Label: "scratch"})
	mac := open(WindowSpec{Label: "mac", Host: true})
	h.rex.SetDir(logs.Block.ID, "/workspace/api", "/Users/me")
	h.rex.SetDir(gone.Block.ID, "/tmp", "")
	h.rex.CloseByUser(gone.Block.ID) // closed while it ran: stays closed
	if err := h.rex.FocusWindow(context.Background(), be.session, dev.Block.Window); err != nil {
		t.Fatal(err)
	}
	h.advance(time.Second)

	if err := h.b.Stop("backend"); err != nil {
		t.Fatal(err)
	}
	// The VM's end ends its shells: their windows close.
	h.rex.CloseByUser(logs.Block.ID)
	h.rex.CloseByUser(dev.Block.ID)
	h.advance(time.Second)
	if got := labelsOf(windowsOf(t, h, be.session)); !slices.Equal(got, []string{"mac"}) {
		t.Fatalf("after the stop: %q", got)
	}
	h.restartBroker() // what to reopen outlives the daemon

	be = h.up("backend")
	var ws []driver.Window
	for range 200 {
		ws = windowsOf(t, h, be.session)
		if len(ws) == 4 && h.rex.Active("backend") != "" && ws[0].Label == "agent" {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if got := labelsOf(ws); !slices.Equal(got, []string{"agent", "logs", "dev", "mac"}) {
		t.Fatalf("after the start: %q", got)
	}
	if ws[3].ID != mac.Block.Window {
		t.Errorf("the Mac tab was reopened, not kept: %+v", ws[3])
	}
	logsArgv, _ := h.rex.BlockArgv(ws[1].Blocks[0])
	if j := strings.Join(logsArgv, " "); !strings.Contains(j, "-w /workspace/api") || !strings.HasSuffix(j, strings.Join(spec.LoginShell, " ")) {
		t.Errorf("logs reopened as %q", j)
	}
	devArgv, _ := h.rex.BlockArgv(ws[2].Blocks[0])
	j := strings.Join(devArgv, " ")
	if !strings.Contains(j, "agentyard-tab") || !strings.Contains(j, "this tab ran npm run dev before backend stopped") || slices.Contains(devArgv, "npm") {
		t.Errorf("dev reopened as %q", j)
	}
	if got := h.rex.Active("backend"); got != ws[2].ID {
		t.Errorf("active window %s, want dev's %s", got, ws[2].ID)
	}
	h.b.mu.Lock()
	by := h.b.agents["backend"].opened[ws[2].Blocks[0]]
	h.b.mu.Unlock()
	if by != "backend" {
		t.Errorf("the reopened tab is no longer the agent's to close: %q", by)
	}

	// Stopped again with every tab still open (a daemon restart, an
	// unisolated agent): nothing is opened twice.
	if err := h.b.Stop("backend"); err != nil {
		t.Fatal(err)
	}
	h.advance(time.Second)
	be = h.up("backend")
	h.advance(time.Second)
	time.Sleep(50 * time.Millisecond)
	if got := labelsOf(windowsOf(t, h, be.session)); len(got) != 4 {
		t.Errorf("after a stop that kept the tabs: %q", got)
	}
}

// A removed agent's tabs are forgotten: a re-add starts with none.
func TestTabsForgottenOnRemove(t *testing.T) {
	h := newHarness(t, withStore())
	h.up("backend")
	if _, err := h.b.OpenWindow("backend", WindowSpec{Label: "logs"}); err != nil {
		t.Fatal(err)
	}
	if err := h.b.Stop("backend"); err != nil {
		t.Fatal(err)
	}
	h.b.mu.Lock()
	a := h.b.agents["backend"]
	saved := a.saved != nil && len(a.saved.Tabs) == 2
	a.removed = true
	h.b.pruneLocked()
	h.b.mu.Unlock()
	if !saved {
		t.Fatal("the stop kept no tabs")
	}
	if r := h.record("backend"); r.SavedTabs != nil {
		t.Errorf("a removed agent's tabs are kept: %+v", r.SavedTabs)
	}
}

// An unisolated agent's tabs are this machine's: one lost with its session
// (a Rex server restart) comes back as a shell in its folder, if that's
// still there, and a tab that ran a program says what ran.
func TestTabsReopenedUnisolated(t *testing.T) {
	h := newHarness(t, withStore(), withHost())
	be := h.up("backend")
	sub := filepath.Join(h.root, "backend", "web")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	sh, err := h.b.OpenWindow("backend", WindowSpec{Label: "web"})
	if err != nil {
		t.Fatal(err)
	}
	top, err := h.b.OpenWindow("backend", WindowSpec{Label: "top"})
	if err != nil {
		t.Fatal(err)
	}
	h.rex.SetDir(sh.Block.ID, "/elsewhere", sub)
	h.rex.Foreground(top.Block.ID, "htop")
	h.advance(time.Second)
	time.Sleep(50 * time.Millisecond)
	if err := h.b.Stop("backend"); err != nil {
		t.Fatal(err)
	}
	h.rex.CloseByUser(sh.Block.ID) // gone with the session, not closed while it ran
	h.rex.CloseByUser(top.Block.ID)
	h.advance(time.Second)
	be = h.up("backend")
	var ws []driver.Window
	for range 200 {
		if ws = windowsOf(t, h, be.session); len(ws) == 3 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if got := labelsOf(ws); !slices.Equal(got, []string{"agent", "web", "top"}) {
		t.Fatalf("after the start: %q", got)
	}
	argv, _ := h.rex.BlockArgv(ws[1].Blocks[0])
	if i := slices.Index(argv, "--"); i < 0 || !slices.Equal(argv[i+1:], spec.HostExec(sub, nil)) || !slices.Contains(argv, "--cwd") {
		t.Errorf("web reopened as %q", argv)
	}
	argv, _ = h.rex.BlockArgv(ws[2].Blocks[0])
	if j := strings.Join(argv, " ") + " " + decodedPS(argv); !strings.Contains(j, "this tab ran htop") || slices.Contains(argv, "htop") {
		t.Errorf("top reopened as %q", j)
	}
}

// Closing the whole session is closing every tab: none comes back.
func TestTabsForgottenWhenSessionClosed(t *testing.T) {
	h := newHarness(t, withStore())
	h.up("backend")
	if _, err := h.b.OpenWindow("backend", WindowSpec{Label: "logs"}); err != nil {
		t.Fatal(err)
	}
	h.advance(time.Second)
	time.Sleep(50 * time.Millisecond)
	h.b.mu.Lock()
	saved := h.b.agents["backend"].saved != nil
	h.b.mu.Unlock()
	if !saved {
		t.Fatal("the tabs weren't recorded while it ran")
	}
	h.rex.KillSession("backend")
	h.advance(time.Second)
	be := h.up("backend")
	h.advance(time.Second)
	time.Sleep(50 * time.Millisecond)
	if got := labelsOf(windowsOf(t, h, be.session)); !slices.Equal(got, []string{"agent"}) {
		t.Errorf("after the session was closed: %q", got)
	}
}

// decodedPS is the script of a PowerShell -EncodedCommand in argv, or "".
func decodedPS(argv []string) string {
	i := slices.Index(argv, "-EncodedCommand")
	if i < 0 || i+1 >= len(argv) {
		return ""
	}
	b, err := base64.StdEncoding.DecodeString(argv[i+1])
	if err != nil || len(b)%2 != 0 {
		return ""
	}
	u := make([]uint16, len(b)/2)
	for j := range u {
		u[j] = binary.LittleEndian.Uint16(b[2*j:])
	}
	return string(utf16.Decode(u))
}

// psNoteShell's note survives quotes and every character a command line
// would read.
func TestPSNoteShell(t *testing.T) {
	note := `agentyard: this tab ran npm run "dev" & echo it's $HOME | x`
	argv := psNoteShell(note)
	if argv[0] != "powershell.exe" || !slices.Contains(argv, "-NoExit") {
		t.Fatalf("%q", argv)
	}
	if got, want := decodedPS(argv), "Write-Host '"+strings.ReplaceAll(note, "'", "''")+"'"; got != want {
		t.Errorf("script %q, want %q", got, want)
	}
}

// Programs that come and go in one tab have that tab read again, not every
// tab of the session: each read is a few processes of Rex's. What the tabs
// were is right all the same, a cd nobody told of included.
func TestOnlyTheChangedTabIsRead(t *testing.T) {
	h := newHarness(t, withStore(), withHost())
	h.up("backend")
	var tabs []string
	for range 10 {
		o, err := h.b.OpenWindow("backend", WindowSpec{Label: "t"})
		if err != nil {
			t.Fatal(err)
		}
		h.rex.SetDir(o.Block.ID, "", "/a")
		tabs = append(tabs, o.Block.ID)
	}
	h.advance(3 * time.Second)
	reads := func() (n int) {
		for _, blk := range tabs {
			n += h.rex.DirReads(blk)
		}
		return n
	}
	before := reads()
	h.rex.SetDir(tabs[1], "", "/quiet")
	for i := range 20 {
		h.rex.SetDir(tabs[0], "", "/b")
		h.rex.Foreground(tabs[0], []string{"make", ""}[i%2])
		h.advance(1100 * time.Millisecond)
	}
	if n := reads() - before; n > 60 { // all ten each time would be 200
		t.Errorf("%d reads for 20 changes in one tab", n)
	}
	h.advance(tabReadFor)
	h.rex.Foreground(tabs[0], "make")
	var saved []savedTab
	for range 50 { // Rex's events come when they come
		h.advance(1100 * time.Millisecond)
		h.b.mu.Lock()
		saved = h.b.agents["backend"].saved.Tabs
		h.b.mu.Unlock()
		if saved[1].Command != "" {
			break
		}
	}
	for i, want := range []string{"/b", "/quiet", "/a"} {
		if got := saved[i+1]; got.Dir != want || (i == 0) != (got.Command == "make") {
			t.Errorf("tab %d: %+v", i, got)
		}
	}
}
