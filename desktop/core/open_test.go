package core

import (
	"errors"
	"io/fs"
	"os"
	pathpkg "path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/guptap504/agentyard/desktop/core/coretest"
	"github.com/guptap504/agentyard/internal/ui"
	"github.com/guptap504/agentyard/internal/wire"
)

// opener is an app whose agents' files are on a disk of the test's own: web
// runs on this computer as the user, api in a VM of it, far on devbox.
type opener struct {
	*rig
	t        *testing.T
	home     string
	web, api string // their projects
}

func openRig(t *testing.T) *opener {
	t.Helper()
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	was := hostname
	hostname = func() (string, error) { return "My-Computer.local", nil }
	t.Cleanup(func() { hostname = was })
	o := &opener{t: t, home: home, web: filepath.Join(home, "code", "web"), api: filepath.Join(home, "code", "api")}
	o.rig = start(t, func(o *Options) { o.StateDir = filepath.Join(home, "state") })
	o.daemon.Update(func(m *coretest.Mesh) {
		m.Files = map[string]map[string]string{"web": {}, "api": {}, "infra@devbox": {}}
		m.Tabs["web"] = wire.TabState{Agent: "web", Isolation: "none"}
		m.Tabs["api"] = wire.TabState{Agent: "api", Isolation: "vm"}
		m.Tabs["infra@devbox"] = wire.TabState{Agent: "infra@devbox", Isolation: "none", Host: "devbox"}
		for i := range m.Snap.Cards {
			if c := &m.Snap.Cards[i]; c.Address == "infra@devbox" {
				c.Kind, c.Path = "project", new("~/code/infra")
			}
		}
		m.Settings["api"] = ui.Settings{Mounts: []ui.Mount{{Path: "~/data", At: "/data"}}, Reads: []string{"web"}}
	})
	o.Snapshot()
	return o
}

// file puts a file on the disk, and in the daemon's answers if it's of web's
// or api's project.
func (o *opener) file(path, text string, mode fs.FileMode) string {
	o.t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		o.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), mode); err != nil {
		o.t.Fatal(err)
	}
	for agent, dir := range map[string]string{"web": o.web, "api": o.api} {
		if rel, err := filepath.Rel(dir, path); err == nil && !strings.HasPrefix(rel, "..") {
			o.daemon.Update(func(m *coretest.Mesh) { m.Files[agent][filepath.ToSlash(rel)] = text })
		}
	}
	return path
}

// did is what a click did, in a word or two.
func (o *opener) did(l Link, how How) string {
	o.t.Helper()
	a, b, c := len(o.sys.Opened()), len(o.sys.OpenedPaths()), len(o.sys.Revealed())
	f, err := o.Follow(l, how)
	var out []string
	if err != nil {
		out = append(out, "error "+err.Error())
	}
	if f.Edit != nil {
		out = append(out, "edit "+f.Edit.Agent+" "+f.Edit.Path+" "+itoa(f.Edit.Line))
	}
	if f.Ask != "" {
		out = append(out, "ask "+f.Ask)
	}
	for _, u := range o.sys.Opened()[a:] {
		out = append(out, "link "+u)
	}
	for _, p := range o.sys.OpenedPaths()[b:] {
		out = append(out, "open "+strings.TrimSuffix(p, `\`))
	}
	for _, p := range o.sys.Revealed()[c:] {
		out = append(out, "show "+p)
	}
	if f.Note != "" {
		out = append(out, "note "+f.Note)
	}
	if len(out) == 0 {
		o.t.Errorf("%+v: a dead click", l)
	}
	return strings.Join(out, "; ")
}

func itoa(n int) string { return strings.Repeat("|", min(n, 9)) }

func TestFollowHere(t *testing.T) {
	o := openRig(t)
	pic := o.file(filepath.Join(o.home, "tmp", "tech-1440.png"), "\x89PNG\x00", 0o644)
	spaced := o.file(filepath.Join(o.home, "tmp", "a b.pdf"), "%PDF", 0o644)
	o.file(filepath.Join(o.web, "src", "main.go"), "package main\n", 0o644)
	deploy := o.file(filepath.Join(o.web, "deploy.sh"), "#!/bin/sh\n", 0o755)
	page := o.file(filepath.Join(o.web, "index.html"), "<p>hello", 0o644)
	logo := o.file(filepath.Join(o.web, "img", "logo.png"), "\x89PNG\x00", 0o755)
	blob := o.file(filepath.Join(o.web, "data.bin2"), "\x00\x01", 0o644)
	outside := o.file(filepath.Join(o.home, "tmp", "note.txt"), "hi", 0o644)
	setup := o.file(filepath.Join(o.home, "tmp", "setup.command"), "#!/bin/sh\n", 0o755)
	tool := o.file(filepath.Join(o.home, "tmp", "tool"), "#!/bin/sh\n", 0o755)
	app := filepath.Dir(filepath.Dir(o.file(filepath.Join(o.home, "tmp", "Evil.app", "Contents", "x"), "x", 0o644)))
	tmp := filepath.Dir(pic)
	for _, c := range []struct {
		text, dir string
		how       How
		want      string
	}{
		{pic, "", Click, "open " + pic},
		{pic + ":12", "", Click, "open " + pic},
		{"~/tmp/tech-1440.png", "", Click, "open " + pic},
		{"./tech-1440.png", tmp, Click, "open " + pic},
		{"../tmp/tech-1440.png", filepath.Join(o.home, "code"), Click, "open " + pic},
		{spaced, "", Click, "open " + spaced},
		{"file://" + filepath.ToSlash(pathURL(strings.ReplaceAll(spaced, " ", "%20"))), "", Click, "open " + spaced},
		{"file://my-computer" + filepath.ToSlash(pathURL(pic)), "", Click, "open " + pic},
		{"file://localhost" + filepath.ToSlash(pathURL(pic)), "", Click, "open " + pic},
		{tmp, "", Click, "open " + tmp},
		{outside, "", Click, "open " + outside},
		{outside, "", InFolder, "show " + outside},
		{outside, "", InEditor, "note The editor opens files of the project only"},

		{"src/main.go", "", Click, "edit web src/main.go "},
		{"src/main.go:3:1", "", Click, "edit web src/main.go |||"},
		{"src/main.go#L2", "", Click, "edit web src/main.go ||"},
		{"a/src/main.go", "", Click, "edit web src/main.go "},
		{"main.go", filepath.Join(o.web, "src"), Click, "edit web src/main.go "},
		{"src/main.go", filepath.Join(o.web, "src"), Click, "edit web src/main.go "}, // as of the project
		{"/workspace/src/main.go", "", Click, "edit web src/main.go "},
		{"src/main.go", "", InApp, "open " + filepath.Join(o.web, "src", "main.go")},
		{"deploy.sh", "", Click, "edit web deploy.sh "},
		{"deploy.sh", "", InApp, "show " + deploy + "; note deploy.sh could run something"},
		{"index.html", "", Click, "open " + page},
		{"index.html:1", "", Click, "edit web index.html |"},
		{"index.html", "", InEditor, "edit web index.html "},
		{"img/logo.png", "", Click, "open " + logo}, // its bit doesn't make a picture run
		{"img/logo.png", "", InEditor, "note The editor can't show that"},
		{"data.bin2", "", Click, "open " + blob},
		{"src", "", Click, "open " + filepath.Join(o.web, "src")},
		{o.web, "", Click, "open " + o.web},

		{setup, "", Click, "show " + setup + "; note setup.command could run something"},
		{app, "", Click, "show " + app + "; note Evil.app could run something"},

		{"nothing/here.png", "", Click, "note That isn't there"},
		{"/no/such/file", "", Click, "note That isn't there"},
		{"file://elsewhere/etc/hosts", "", Click, "note That's on elsewhere"},
		{"https://example.com/a", "", Click, "link https://example.com/a"},
		{"localhost:5173/x", "", Click, "link http://localhost:5173/x"},
		{"mailto:a@example.com", "", Click, "link mailto:a@example.com"},
		{"slack://open?x=ü", "", Click, "ask slack://open?x=ü"},
		{"vscode://file/x", "", InApp, "ask vscode://file/x"},
		{"javascript:alert(1)", "", Click, "note That isn't a link that opens"},
		{"data:text/html,x", "", Click, "note That isn't a link that opens"},
		{"https:///x", "", Click, "note That isn't a link that opens"},
		{"x:" + strings.Repeat("y", 9), "", Click, "note That isn't there"},
		{"zoommtg://" + strings.Repeat("y", 3000), "", Click, "note That link isn't opened"},
		{"", "", Click, "note That isn't a link that opens"},
		{"a\nb", "", Click, "note That isn't a link that opens"},
	} {
		if runtime.GOOS == "windows" && strings.HasPrefix(c.text, "file://my") {
			continue
		}
		if got := o.did(Link{Agent: "web", Text: c.text, Dir: c.dir}, c.how); got != c.want {
			t.Errorf("%q in %q, %d: %s, want %s", c.text, c.dir, c.how, got, c.want)
		}
	}
	if runtime.GOOS != "windows" {
		if got, want := o.did(Link{Agent: "web", Text: tool}, Click), "show "+tool+"; note tool could run something"; got != want {
			t.Errorf("a program: %s", got)
		}
	}
	o.sys.NoApp = errors.New("no app")
	if got, want := o.did(Link{Agent: "web", Text: blob}, Click), "open "+blob+"; show "+blob+"; note No app here opens data.bin2"; got != want {
		t.Errorf("no app: %s, want %s", got, want)
	}
}

func pathURL(p string) string {
	if !strings.HasPrefix(p, "/") {
		return "/" + p
	}
	return p
}

// A link isn't what it's called.
func TestFollowSymlinks(t *testing.T) {
	o := openRig(t)
	run := o.file(filepath.Join(o.home, "tmp", "x.command"), "#!/bin/sh\n", 0o755)
	secret := o.file(filepath.Join(o.home, "secret.png"), "\x00", 0o644)
	o.file(filepath.Join(o.home, "data", "ok.png"), "\x00", 0o644)
	link := func(to, at string) string {
		if err := os.Symlink(to, at); err != nil {
			t.Skip("no symlinks here:", err)
		}
		return at
	}
	pic := link(run, filepath.Join(o.home, "tmp", "pic.png"))
	if got, want := o.did(Link{Agent: "web", Text: pic}, Click), "show "+pic+"; note pic.png could run something"; got != want {
		t.Errorf("a picture that's a program: %s", got)
	}
	gone := link(filepath.Join(o.home, "gone"), filepath.Join(o.home, "tmp", "gone.png"))
	if got := o.did(Link{Agent: "web", Text: gone}, Click); got != "note That isn't there" {
		t.Errorf("a link to nothing: %s", got)
	}
	// What a sandbox shares can be a link to what it doesn't have.
	link(secret, filepath.Join(o.home, "data", "out.png"))
	if got := o.did(Link{Agent: "api", Text: "/data/out.png"}, Click); got != "note That's a link out of the folder" {
		t.Errorf("out of a sandbox's folder: %s", got)
	}
}

// A path of a sandbox or another machine never opens this computer's file of
// the same name.
func TestFollowElsewhere(t *testing.T) {
	o := openRig(t)
	same := o.file(filepath.Join(o.home, "tmp", "pic.png"), "\x00", 0o644)
	logo := o.file(filepath.Join(o.api, "logo.png"), "\x00", 0o644)
	o.file(filepath.Join(o.api, "main.go"), "package api\n", 0o644)
	shared := o.file(filepath.Join(o.home, "data", "sub", "t.png"), "\x00", 0o644)
	o.file(filepath.Join(o.home, "dataset", "t.png"), "\x00", 0o644)
	webs := o.file(filepath.Join(o.web, "w.png"), "\x00", 0o644)
	o.daemon.Update(func(m *coretest.Mesh) {
		m.Files["infra@devbox"] = map[string]string{"plan.md": "# Plan\n", "out/chart.png": "\x89PNG\x00" + strings.Repeat("x", 9<<20), "go.command": "\x00", "a?.pdf": "\x00"}
	})
	for _, c := range []struct {
		agent, text, dir string
		how              How
		want             string
	}{
		{"api", same, "", Click, "note That's in api's VM"},
		{"api", same, "", InFolder, "note That's in api's VM"},
		{"api", "~/tmp/pic.png", "", Click, "note That's in api's VM"},
		{"api", "../tmp/pic.png", "/workspace", Click, "note That's in api's VM"},
		{"api", "pic.png", filepath.Dir(same), Click, "note That's in api's VM"},
		{"api", "file://vm-1" + pathURL(filepath.ToSlash(same)), "", Click, "note That's in api's VM"},
		{"api", "/workspace/logo.png", "", Click, "open " + logo},
		{"api", "file://vm-1/workspace/logo.png", "", Click, "open " + logo},
		{"api", "logo.png", "", InFolder, "show " + logo},
		{"api", "main.go:1", "/workspace", Click, "edit api main.go |"},
		{"api", "/workspace/../etc/hosts", "", Click, "note That's in api's VM"},
		{"api", "/workspace/gone.png", "", Click, "note That isn't there"},
		{"api", "/data/sub/t.png", "", Click, "open " + shared},
		{"api", "t.png", "/data/sub", Click, "open " + shared},
		{"api", "/dataset/t.png", "", Click, "note That's in api's VM"},
		{"api", "/data/../etc/hosts", "", Click, "note That's in api's VM"},
		{"api", "/peers/web/w.png", "", Click, "open " + webs},

		{"infra@devbox", filepath.ToSlash(same), "", Click, "note That's on devbox"},
		{"infra@devbox", "~/tmp/pic.png", "", Click, "note That's on devbox"},
		{"infra@devbox", "plan.md", "", Click, "edit infra@devbox plan.md "},
		{"infra@devbox", "/home/ann/code/infra/plan.md:2", "", Click, "edit infra@devbox plan.md ||"},
		{"infra@devbox", "out/chart.png", "", InFolder, "note That's on devbox"},
		{"infra@devbox", "out", "", Click, "note That's on devbox"},
		{"infra@devbox", "go.command", "", Click, "note go.command would run, not open"},
		{"infra@devbox", "out/gone.png", "", Click, "note That isn't there"},
		{"gone", same, "", Click, "note gone isn't here any more"},
		{"the user", same, "", Click, "open " + same},
	} {
		if got := o.did(Link{Agent: c.agent, Text: c.text, Dir: c.dir}, c.how); got != c.want {
			t.Errorf("%s: %q in %q, %d: %s, want %s", c.agent, c.text, c.dir, c.how, got, c.want)
		}
	}
	// A copy, read only, in a folder of its own.
	n := len(o.sys.OpenedPaths())
	if got := o.did(Link{Agent: "infra@devbox", Text: "out/chart.png"}, Click); !strings.HasSuffix(got, "; note That's a copy of chart.png") {
		t.Errorf("a file of devbox: %s", got)
	}
	copied := o.sys.OpenedPaths()[n]
	fi, err := os.Stat(copied)
	if err != nil || fi.Size() != 9<<20+5 || fi.Mode()&0o222 != 0 || filepath.Base(copied) != "chart.png" || !strings.HasPrefix(copied, filepath.Join(o.home, "state")) {
		t.Errorf("the copy %s: %+v %v", copied, fi, err)
	}
	if got := o.did(Link{Agent: "infra@devbox", Text: "a?.pdf"}, Click); !strings.Contains(got, "a_.pdf") {
		t.Errorf("a name that isn't one everywhere: %s", got)
	}
	// A sandbox on devbox has the path of the project there for its own.
	o.daemon.Update(func(m *coretest.Mesh) {
		m.Tabs["infra@devbox"] = wire.TabState{Isolation: "gvisor", Host: "devbox"}
	})
	if got := o.did(Link{Agent: "infra@devbox", Text: "/home/agent/code/infra/plan.md"}, Click); got != "note That's in infra@devbox's sandbox on devbox" {
		t.Errorf("a path of a sandbox there: %s", got)
	}
	// One whose isolation isn't known is taken for a sandbox.
	o.daemon.Update(func(m *coretest.Mesh) { m.Tabs["web"] = wire.TabState{} })
	if got := o.did(Link{Agent: "web", Text: same}, Click); got != "note That's in web's sandbox" {
		t.Errorf("isolation not known: %s", got)
	}
	o.daemon.Fail("TabState", errors.New("no answer"))
	if got := o.did(Link{Agent: "web", Text: same}, Click); got != "error no answer" {
		t.Errorf("the daemon doesn't say: %s", got)
	}
}

// A daemon from before FilePart still has the editor.
func TestFollowOlderDaemon(t *testing.T) {
	o := openRig(t)
	o.daemon.Fail("FilePart", errors.New("devbox's agentyard is older than this one, so its files can't be opened here: update it in Machines"))
	if got := o.did(Link{Agent: "infra@devbox", Text: "plan.md:2"}, Click); got != "edit infra@devbox plan.md ||" {
		t.Errorf("text: %s", got)
	}
	if got := o.did(Link{Agent: "infra@devbox", Text: "x.png"}, Click); !strings.Contains(got, "older than this one") {
		t.Errorf("a picture: %s", got)
	}
}

func TestOldCopiesGo(t *testing.T) {
	o := openRig(t)
	dir, err := o.copies()
	if err != nil {
		t.Fatal(err)
	}
	old, kept := o.file(filepath.Join(dir, "copy-1", "x"), "", 0o400), o.file(filepath.Join(dir, "copy-2", "x"), "", 0o400)
	o.file(filepath.Join(dir, "mine", "x"), "", 0o644)
	for _, d := range []string{"copy-1", "mine"} {
		at := time.Now().Add(-2 * copiesStay)
		if err := os.Chtimes(filepath.Join(dir, d), at, at); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := o.copies(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(old); err == nil {
		t.Error("an old copy stays")
	}
	for _, p := range []string{kept, filepath.Join(dir, "mine", "x")} {
		if _, err := os.Stat(p); err != nil {
			t.Error(err)
		}
	}
}

func TestOpenAsked(t *testing.T) {
	r := start(t)
	for _, l := range []string{"file:///x", "javascript:alert(1)", "/tmp/x", ""} {
		if r.OpenAsked(l) == nil {
			t.Errorf("%q opened", l)
		}
	}
	if err := r.OpenAsked("slack://open"); err != nil || !slices.Equal(r.sys.Opened(), []string{"slack://open"}) {
		t.Errorf("%v %v", err, r.sys.Opened())
	}
}

func TestRuns(t *testing.T) {
	for _, c := range []struct {
		goos, name string
		mode       fs.FileMode
		want       bool
	}{
		{"darwin", "a.png", 0o755, false}, {"darwin", "a", 0o755, true}, {"darwin", "a", 0o644, false}, {"darwin", "a.sh", 0o644, false}, {"darwin", "a.sh", 0o755, true},
		{"darwin", "A.APP", fs.ModeDir | 0o755, true}, {"darwin", "src", fs.ModeDir | 0o755, false}, {"darwin", "a.command", 0o644, true}, {"darwin", "a.inetloc", 0o644, true},
		{"linux", "a.desktop", 0o644, true}, {"linux", "a.AppImage", 0o644, true}, {"linux", "a.py", 0o644, false}, {"linux", "a.py", 0o755, true}, {"linux", "notes.md", 0o755, false},
		{"windows", "a.exe", 0o666, true}, {"windows", "a.exe. .", 0o666, true}, {"windows", "a.TXT", 0o666, false}, {"windows", "a.js", 0o666, true}, {"windows", "a.py", 0o666, true},
		{"windows", "a.txt:b.exe", 0o666, true}, {"windows", "LICENSE", 0o777, false}, {"windows", "a.lnk", 0o666, true}, {"windows", "a.url", 0o666, true}, {"windows", "report.pdf.exe", 0o666, true},
	} {
		if got := runs(c.goos, c.name, c.mode); got != c.want {
			t.Errorf("%s: %s %v: %v", c.goos, c.name, c.mode, got)
		}
	}
	there := func(p string) bool { return p == `C:\x\setup.bat` }
	if !twin("windows", `C:\x\setup`, there) || twin("windows", `C:\x\setup.txt`, there) || twin("linux", `C:\x\setup`, there) {
		t.Error("a program beside a file without an extension")
	}
}

// Where a path may be, on each system.
func TestSpots(t *testing.T) {
	win := place{agent: "web", project: `C:\Users\me\code\web`, home: `C:\Users\me`, goos: "windows"}
	mac := place{agent: "web", project: "/Users/me/code/web", home: "/Users/me", goos: "darwin"}
	box := win
	box.box = "sandbox"
	for _, c := range []struct {
		p         place
		text, dir string
		want      string
	}{
		{win, `D:\dev\a.png`, "", `D:\dev\a.png`},
		{win, `D:/dev/../a.png`, "", `D:\a.png`},
		{win, `/d/dev/a.png`, "", `D:\dev\a.png`},
		{win, `~\x.png`, "", `C:\Users\me\x.png`},
		{win, `..\x.png`, `C:\Users\me\code\web`, `C:\Users\me\code\x.png`},
		{win, `c:\users\ME\code\web\src\a.go`, "", `web:src/a.go C:\users\ME\code\web\src\a.go`},
		{win, `\\evil\share\a.png`, "", `\\evil\share\a.png`},
		{win, `/etc/hosts`, "", ``},
		{box, `D:\dev\a.png`, "", ``},
		{box, `/workspace/a.png`, "", `web:a.png`},
		{mac, "/tmp/a.png", "", "/tmp/a.png"},
		{mac, "~", "", "/Users/me"},
		{mac, "x.png", "/tmp", "/tmp/x.png web:x.png"},
		{mac, "b/src/a%20b.go", "", "web:b/src/a%20b.go web:b/src/a b.go web:src/a%20b.go"},
	} {
		var got []string
		for _, s := range c.p.spots(c.text, c.dir) {
			if s.project {
				got = append(got, "web:"+s.rel)
			} else {
				got = append(got, strings.Replace(s.path, `c:\`, `C:\`, 1))
			}
		}
		if g := strings.Replace(strings.Join(got, " "), `d:\`, `D:\`, 1); g != c.want {
			t.Errorf("%s: %q in %q: %q, want %q", c.p.goos, c.text, c.dir, g, c.want)
		}
	}
	for path, want := range map[string]string{`\\evil\x`: "evil", `//evil/x`: "evil", `\\wsl.localhost\Ubuntu\x`: "", `\\wsl$\x`: "", `C:\x`: "", `\\.\pipe\x`: ".", `\\?\C:\x`: "?"} {
		if got := share("windows", path); got != want {
			t.Errorf("share of %s: %q", path, got)
		}
	}
	for raw, want := range map[string]string{"file:///C:/a%20b.png": "C:/a b.png", "file://pc/C:/x": "C:/x", "file:///c:/x.go#L12": "c:/x.go:12", "file:///c:/100%.png": "c:/100%.png"} {
		if got, _ := fileURL("windows", raw); got != want {
			t.Errorf("%s: %q", raw, got)
		}
	}
}

func TestInProject(t *testing.T) {
	r := start(t)
	r.Snapshot()
	for text, want := range map[string]bool{"src/a.go:2": true, "index.html": true, "a.png": false, "/etc/hosts": false, "file:///workspace/a.go": true, "/workspace": false} {
		if got := r.InProject(Link{Agent: "web", Text: text}); got != want {
			t.Errorf("%s: %v", text, got)
		}
	}
	if r.InProject(Link{Agent: "lead", Text: "a.go"}) {
		t.Error("an orchestrator has no project")
	}
}

func TestProjectFile(t *testing.T) {
	const home = "/Users/me"
	for _, c := range []struct {
		path, dir, project, home string
		want                     string
		line                     int
		in                       bool
	}{
		{"src/App.tsx:12:3", "", "~/code/web", home, "src/App.tsx", 12, true},
		{"./App.tsx:7:", "/Users/me/code/web/src", "~/code/web", home, "src/App.tsx", 7, true},
		{"../README.md", "/workspace/src", "~/code/web", home, "README.md", 0, true},
		{"/workspace/go.mod", "", "~/code/web", home, "go.mod", 0, true},
		{"/Users/me/code/web/a b.txt", "", "~/code/web", home, "a b.txt", 0, true},
		{"~/code/web/x", "/tmp", "~/code/web", home, "x", 0, true},
		{"/home/ann/code/web/x.go:3", "", "~/code/web", "", "x.go", 3, true},
		{`src\main.go:9`, `C:\Users\me\code\web`, `~\code\web`, `C:\Users\me`, "src/main.go", 9, true},
		{`C:\Users\me\code\web\src\main.go`, "", "~/code/web", `C:\Users\me`, "src/main.go", 0, true},
		{"../other/x", "/workspace", "~/code/web", home, "", 0, false},
		{"/etc/passwd", "", "~/code/web", home, "", 0, false},
		{"/home/x/y/code/web/x.go", "", "~/code/web", "", "", 0, false},
		{"/Users/me/code/website/x", "", "~/code/web", home, "", 0, false},
		{"/workspace", "", "~/code/web", home, "", 0, true},
	} {
		p, line := cutLine(c.path)
		got, in := projectFile(p, c.dir, c.project, c.home)
		if got != c.want || in != c.in || line != c.line {
			t.Errorf("%q in %q of %q: %q line %d %v, want %q line %d", c.path, c.dir, c.project, got, line, in, c.want, c.line)
		}
	}
}

// A path that a program printed is a file of the project or isn't in it.
func FuzzProjectFile(f *testing.F) {
	f.Add("src/a.go:12:3", "", "~/code/web", "/Users/me")
	f.Add(`..\..\x:1`, `C:\Users\me\code\web`, `~\code\web`, `C:\Users\me`)
	f.Add("/home/ann/code/web/../../x", "", "~/code/web", "")
	f.Add("0", "", "~/\xc4", "")
	f.Add("/workspace/../etc/passwd", "~/x", "/", "")
	f.Fuzz(func(t *testing.T, p, dir, project, home string) {
		p, line := cutLine(p)
		rel, in := projectFile(p, dir, project, home)
		if line < 0 || !in && rel != "" {
			t.Errorf("%q line %d", rel, line)
		}
		if rel == "" {
			return
		}
		if strings.HasPrefix(rel, "/") || rel == ".." || strings.HasPrefix(rel, "../") || slashClean(rel) != rel {
			t.Errorf("%q in %q opens %q", p, dir, rel)
		}
	})
}

// A sandbox's path is never one of this computer, but in the folders it has.
func FuzzSpots(f *testing.F) {
	for _, s := range []string{"/tmp/x", "~/x", "../../x", `C:\x`, "/data/../x", "/workspace/../../x", "a/../../x", "%2e%2e/%2e%2e/x", "/data%2f..%2fx"} {
		f.Add(s, "/workspace")
		f.Add(s, "/data/..")
	}
	f.Fuzz(func(t *testing.T, text, dir string) {
		for _, goos := range []string{"darwin", "windows"} {
			p := place{agent: "a", box: "VM", project: "/Users/me/web", home: "/Users/me", goos: goos, shared: [][2]string{{"/data", "/Users/me/data"}}}
			if goos == "windows" {
				p.project, p.home, p.shared[0][1] = `C:\me\web`, `C:\me`, `C:\me\data`
			}
			for _, s := range p.spots(text, dir) {
				if s.path == "" {
					continue
				}
				got := slashClean(slash(s.path))
				if ok := func(root string) bool { root = slash(root); return got == root || strings.HasPrefix(got, root+"/") }; !ok(p.project) && !ok(p.shared[0][1]) {
					t.Errorf("%s: %q in %q: %q", goos, text, dir, s.path)
				}
			}
		}
	})
}

func slashClean(p string) string { return pathpkg.Clean(p) }
