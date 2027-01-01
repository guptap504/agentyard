package setup

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ulikunitz/xz"

	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/testkit"
)

type entry struct {
	name, body, link string
	dir              bool
}

func tarOf(t *testing.T, entries []entry) []byte {
	t.Helper()
	var b bytes.Buffer
	tw := tar.NewWriter(&b)
	for _, e := range entries {
		h := &tar.Header{Name: e.name, Mode: 0o755}
		switch {
		case e.dir:
			h.Typeflag = tar.TypeDir
		case e.link != "":
			h.Typeflag, h.Linkname = tar.TypeSymlink, e.link
		default:
			h.Typeflag, h.Size = tar.TypeReg, int64(len(e.body))
		}
		if err := tw.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if h.Typeflag == tar.TypeReg {
			tw.Write([]byte(e.body))
		}
	}
	tw.Close()
	return b.Bytes()
}

func gz(b []byte) []byte {
	var out bytes.Buffer
	w := gzip.NewWriter(&out)
	w.Write(b)
	w.Close()
	return out.Bytes()
}

// debOf is a .deb: an ar archive whose data.tar.xz holds entries.
func debOf(t *testing.T, entries []entry) []byte {
	t.Helper()
	var x bytes.Buffer
	w, err := xz.NewWriter(&x)
	if err != nil {
		t.Fatal(err)
	}
	w.Write(tarOf(t, entries))
	w.Close()
	var b bytes.Buffer
	b.WriteString("!<arch>\n")
	member := func(name string, data []byte) {
		fmt.Fprintf(&b, "%-16s%-12s%-6s%-6s%-8s%-10d`\n", name, "0", "0", "0", "100644", len(data))
		b.Write(data)
		if len(data)%2 == 1 {
			b.WriteByte('\n')
		}
	}
	member("debian-binary", []byte("2.0\n"))
	member("control.tar.gz", gz(tarOf(t, nil)))
	member("data.tar.xz", x.Bytes())
	return b.Bytes()
}

func shaOf(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

// offline is srv's client, which reaches only this machine's test
// servers (a host install asks its package's server for its size).
func offline(srv *httptest.Server) *http.Client {
	c := *srv.Client()
	inner := c.Transport
	c.Transport = roundTrip(func(r *http.Request) (*http.Response, error) {
		if r.URL.Hostname() != "127.0.0.1" {
			return nil, errors.New("offline: " + r.URL.Host)
		}
		return inner.RoundTrip(r)
	})
	return &c
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// answers has m's downloads of url be body.
func (m *machine) answers(t *testing.T, url string, body []byte) {
	srv, rest := serve(t, map[string][]byte{"/it": body}), m.o.HTTP.Transport
	m.o.HTTP = &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		if r.URL.String() != url {
			return rest.RoundTrip(r)
		}
		r2, _ := http.NewRequestWithContext(r.Context(), r.Method, srv.URL+"/it", nil)
		return http.DefaultTransport.RoundTrip(r2)
	})}
}

// A host install's download counts as it lands where the adapter says,
// against the size its package's server gives, and stays at the most it
// reached once the script removes it.
func TestWatchDownload(t *testing.T) {
	body := bytes.Repeat([]byte("x"), 4000)
	srv := serve(t, map[string][]byte{"/pkg": body})
	o := Options{Home: t.TempDir(), GOOS: "linux", GOARCH: "amd64", HTTP: offline(srv)}
	var mu sync.Mutex
	var got []progress.Event
	rep := progress.NewReporter(progress.SinkFunc(func(e progress.Event) { mu.Lock(); got = append(got, e); mu.Unlock() }), "a", progress.OpUp, nil)
	h := &harness.HostInstall{Download: filepath.Join("pkgdir", "*download*"), Package: func(string) string { return srv.URL + "/pkg" }}
	dir := filepath.Join(o.installs(), "pkgdir")
	os.MkdirAll(dir, 0o755)
	stop := watchDownload(context.Background(), o, rep, "thing", "downloading thing", h)
	if err := os.WriteFile(filepath.Join(dir, "download.tar.gz"), body[:3000], 0o644); err != nil {
		t.Fatal(err)
	}
	time.Sleep(600 * time.Millisecond)
	os.Remove(filepath.Join(dir, "download.tar.gz"))
	time.Sleep(300 * time.Millisecond)
	stop()
	stop()
	mu.Lock()
	defer mu.Unlock()
	if len(got) < 2 {
		t.Fatalf("%d events", len(got))
	}
	if b := got[0].Bytes; b == nil || b.Total != 4000 || b.Done != 0 {
		t.Errorf("first: %+v", b)
	}
	if b := got[len(got)-1].Bytes; b == nil || b.Done != 3000 {
		t.Errorf("last: %+v", b)
	}
	// None said: nothing counted.
	n := len(got)
	watchDownload(context.Background(), o, rep, "other", "x", &harness.HostInstall{})()
	if len(got) != n {
		t.Error("an install with no Download counted bytes")
	}
}

func serve(t *testing.T, files map[string][]byte) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, ok := files[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Length", strconv.Itoa(len(b)))
		w.Write(b)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestFetchChecksThePin(t *testing.T) {
	body := []byte("the release")
	srv := serve(t, map[string][]byte{"/a": body})
	dir := t.TempDir()
	if f, err := fetch(context.Background(), srv.Client(), asset{URL: srv.URL + "/a", SHA: shaOf(body)}, dir, nil); err != nil {
		t.Fatal(err)
	} else if b, _ := os.ReadFile(f); !bytes.Equal(b, body) {
		t.Errorf("fetched %q", b)
	}
	_, err := fetch(context.Background(), srv.Client(), asset{URL: srv.URL + "/a", SHA: strings.Repeat("0", 64)}, dir, nil)
	if err == nil || !strings.Contains(err.Error(), "isn't the file agentyard pins") {
		t.Errorf("wrong pin: %v", err)
	}
	if left, _ := filepath.Glob(filepath.Join(dir, "download-*")); len(left) != 1 {
		t.Errorf("a rejected download stays behind: %v", left)
	}
	if _, err := fetch(context.Background(), srv.Client(), asset{URL: srv.URL + "/missing"}, dir, nil); err == nil || !strings.Contains(err.Error(), "404") {
		t.Errorf("missing: %v", err)
	}
}

// A download counts its bytes: from 0, against the server's size (not
// the pin's rounded one), to the whole file.
func TestFetchCountsBytes(t *testing.T) {
	body := bytes.Repeat([]byte("x"), 300_000)
	srv := serve(t, map[string][]byte{"/a": body})
	var got []progress.Event
	rep := progress.NewReporter(progress.SinkFunc(func(e progress.Event) { got = append(got, e) }), "setup", progress.OpSetup, nil)
	f, err := fetch(context.Background(), srv.Client(), asset{URL: srv.URL + "/a", SHA: shaOf(body), Size: 1 << 20}, t.TempDir(),
		rep.Bytes(StepSmolvm, "downloading smolvm", 1<<20, nil))
	if err != nil {
		t.Fatal(err)
	}
	os.Remove(f)
	if len(got) < 2 {
		t.Fatalf("%d events", len(got))
	}
	first, last := got[0], got[len(got)-1]
	if !first.Tick() || first.Bytes.Done != 0 || first.Bytes.Total != 1<<20 {
		t.Errorf("first: %+v", first.Bytes)
	}
	if !last.Tick() || last.Bytes.Done != int64(len(body)) || last.Bytes.Total != int64(len(body)) || last.Step != StepSmolvm {
		t.Errorf("last: %+v", last.Bytes)
	}
}

func TestUntarStaysInside(t *testing.T) {
	testkit.NeedSymlinks(t)
	dir := t.TempDir()
	write := func(entries []entry) error {
		f := filepath.Join(dir, "a.tar.gz")
		os.WriteFile(f, gz(tarOf(t, entries)), 0o644)
		return untarGz(f, filepath.Join(dir, "out"), 1)
	}
	// A guest filesystem's absolute links are kept as they are.
	if err := write([]entry{{name: "r/etc/", dir: true}, {name: "r/etc/cert.pem", link: "/etc/ssl/cert.pem"}, {name: "r/bin/tool", body: "x"}}); err != nil {
		t.Fatal(err)
	}
	if l, _ := os.Readlink(filepath.Join(dir, "out", "etc", "cert.pem")); filepath.ToSlash(l) != "/etc/ssl/cert.pem" { // Windows writes it with \
		t.Errorf("link %q", l)
	}
	for name, entries := range map[string][]entry{
		"a path out":              {{name: "r/../../evil", body: "x"}},
		"writing through a link":  {{name: "r/up", link: "/tmp"}, {name: "r/up/evil", body: "x"}},
		"writing through ../link": {{name: "r/up", link: "../.."}, {name: "r/up/evil", body: "x"}},
	} {
		if err := write(entries); err == nil {
			t.Errorf("%s: unpacked", name)
		}
	}
}

func TestUnpackRexDeb(t *testing.T) {
	dir, info := t.TempDir(), t.TempDir()
	os.MkdirAll(filepath.Join(info, "r"), 0o755)
	os.WriteFile(filepath.Join(info, "r", "rex"), []byte("mine"), 0o644)
	deb := filepath.Join(dir, "rex.deb")
	os.WriteFile(deb, debOf(t, []entry{
		{name: "./usr/bin/rex", body: "#!/bin/sh\n"},
		{name: "./usr/lib/systemd/user/rex.service", body: "unit"},
		{name: "./usr/share/terminfo/r/rex", body: "theirs"},
		{name: "./usr/share/terminfo/x/xterm-rex", body: "entry"},
	}), 0o644)
	if err := unpackRexDeb(deb, filepath.Join(dir, "rex-1"), info); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "rex-1", "rex")); err != nil {
		t.Error(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "rex-1", "rex.service")); err == nil {
		t.Error("took more than rex and terminfo")
	}
	if b, _ := os.ReadFile(filepath.Join(info, "x", "xterm-rex")); string(b) != "entry" {
		t.Errorf("terminfo %q", b)
	}
	if b, _ := os.ReadFile(filepath.Join(info, "r", "rex")); string(b) != "mine" {
		t.Errorf("an existing terminfo entry was replaced: %q", b)
	}
}

// machine is a fake Linux host: what runs, and what reports which version.
type machine struct {
	o       Options
	events  []progress.Event
	onPath  map[string]string // name → path found on the PATH
	version map[string]string // path → `--version` / `version` output
	// installed is the Claude versions Anthropic's installer was run for.
	installed []string
}

func newMachine(t *testing.T, kvm bool, rexDeb []byte) *machine {
	srv := serve(t, map[string][]byte{"/rex.deb": rexDeb})
	m := &machine{onPath: map[string]string{}, version: map[string]string{}}
	m.o = Options{
		Home: t.TempDir(), User: t.TempDir(), GOOS: "linux", GOARCH: "arm64", HTTP: offline(srv),
		GVisorAssets: map[string]asset{}, Userns: func() bool { return false },
		KVM: func() KVMAccess {
			if kvm {
				return KVMOK
			}
			return KVMMissing
		},
		Username: "ada",
		LookPath: func(name string) (string, error) {
			if p, ok := m.onPath[name]; ok {
				return p, nil
			}
			return "", errors.New("not found")
		},
		Run: func(_ context.Context, name string, args ...string) ([]byte, error) {
			if name == "sh" && len(args) > 3 && strings.HasPrefix(args[2], "install-") {
				return nil, m.installs(strings.TrimPrefix(args[2], "install-"), args[3])
			}

			p, _ := filepath.EvalSymlinks(name)
			for _, k := range []string{name, p} {
				if out, ok := m.version[k]; ok {
					return []byte(out), nil
				}
			}
			for k, out := range m.version {
				if r, _ := filepath.EvalSymlinks(k); r == p {
					return []byte(out), nil
				}
			}
			if strings.HasSuffix(filepath.ToSlash(p), "/rex-"+RexVersion+"/rex") { // the unpacked one
				return []byte("rex " + RexVersion + "\ncommit: abc\n"), nil
			}
			return nil, errors.New("exit 127")
		},
		RexAssets:    map[string]asset{"linux/arm64": {URL: srv.URL + "/rex.deb", SHA: shaOf(rexDeb), Size: int64(len(rexDeb))}},
		SmolvmAssets: map[string]asset{},
	}
	return m
}

func (m *machine) rep() *progress.Reporter {
	return progress.NewReporter(progress.SinkFunc(func(e progress.Event) { m.events = append(m.events, e) }), "setup", progress.OpSetup, nil)
}

func (m *machine) said(status progress.Status, step, text string) bool {
	for _, e := range m.events {
		if e.Status == status && e.Step == step && strings.Contains(e.Msg, text) {
			return true
		}
	}
	return false
}

func TestEnsureOnALinuxHostWithoutKVM(t *testing.T) {
	testkit.NeedSymlinks(t)
	m := newMachine(t, false, debOf(t, []entry{{name: "./usr/bin/rex", body: "#!/bin/sh\n"}}))
	m.onPath["rex"] = "/usr/bin/rex" // Homebrew-style other rex: not Superlogical's
	if _, err := Check(context.Background(), m.o, m.rep()); !errors.Is(err, ErrMissing) {
		t.Fatalf("check: %v", err)
	}
	if !Needed(m.o.Home) {
		t.Error("check wrote a manifest")
	}
	man, err := Ensure(context.Background(), m.o, m.rep())
	if err != nil {
		t.Fatal(err)
	}
	if man.Sandbox != SandboxNone || !strings.Contains(man.SandboxWhy, "no /dev/kvm") || man.Smolvm != nil || man.Upgrade != nil {
		t.Errorf("manifest %+v", man)
	}
	if !m.said(progress.Warn, StepSandbox, "without isolation, as ada") || !m.said(progress.Skip, StepSmolvm, "") || !m.said(progress.OK, StepRex, "installed in") {
		t.Errorf("events %+v", m.events)
	}
	if target, _ := filepath.EvalSymlinks(filepath.Join(BinDir(m.o.Home), "rex")); !strings.HasSuffix(filepath.ToSlash(target), "runtime/rex-"+RexVersion+"/rex") {
		t.Errorf("runtime/bin/rex → %q", target)
	}
	if _, ok := m.o.load(); !ok { // not Needed: this machine may have a KVM
		t.Error("still needed after Ensure")
	}
	// Again: nothing downloaded.
	m.events = nil
	m.o.RexAssets = nil
	if _, err := Ensure(context.Background(), m.o, m.rep()); err != nil || !m.said(progress.OK, StepRex, "installed by agentyard") {
		t.Errorf("second run: %v %+v", err, m.events)
	}
}

// The user's own smolvm and Rex are used only where agentyard's can't be had
// (here smolvm has no download, and Rex's is damaged).
func TestEnsureGoesOnWithWhatsThere(t *testing.T) {
	testkit.NeedSymlinks(t)
	m := newMachine(t, true, nil)
	bin := t.TempDir()
	smolvm, rex, old := filepath.Join(bin, "smolvm"), filepath.Join(bin, "rex"), filepath.Join(bin, "smolvm-old")
	for _, p := range []string{smolvm, rex, old} {
		os.WriteFile(p, nil, 0o755)
	}
	m.onPath["smolvm"], m.onPath["rex"] = smolvm, rex
	m.version[smolvm] = "smolvm " + SmolvmVersion + "\n"
	m.version[rex] = "rex 1.2.0\ncommit: def\n" // another version, but agentyard's own can't be had here
	man, err := Ensure(context.Background(), m.o, m.rep())
	if err != nil {
		t.Fatal(err)
	}
	// smolvm waits for an agent in a microVM.
	if man.Sandbox != SandboxSmolvm || man.Smolvm != nil || man.Rex.Version != "1.2.0" {
		t.Errorf("manifest %+v %+v %+v", man, man.Smolvm, man.Rex)
	}
	if !m.said(progress.Skip, StepSmolvm, "an agent's first start in a microVM sets it up") {
		t.Errorf("events %+v", m.events)
	}
	if _, err := os.Lstat(filepath.Join(BinDir(m.o.Home), "smolvm")); err == nil {
		t.Error("setup linked smolvm")
	}
	// The first such start links it, and records it.
	if p, err := EnsureSmolvm(context.Background(), m.o, m.rep()); err != nil || p.Path != filepath.Join(BinDir(m.o.Home), "smolvm") {
		t.Fatalf("EnsureSmolvm: %+v %v", p, err)
	}
	if man, ok := m.o.load(); !ok || man.Smolvm == nil || man.Smolvm.Source != smolvm {
		t.Errorf("after EnsureSmolvm: %v %+v", ok, man.Smolvm)
	}
	// From then on setup keeps it ready (a new pin is installed with
	// setup: this home's VMs need it).
	m.events = nil
	if man, err := Ensure(context.Background(), m.o, m.rep()); err != nil || man.Smolvm == nil || !m.said(progress.Warn, StepSmolvm, "agents go on with "+SmolvmVersion) {
		t.Errorf("setup again: %v %+v %+v", err, man.Smolvm, m.events)
	}

	// Another version of the user's isn't for this version's VMs.
	m2 := newMachine(t, true, nil)
	m2.onPath["smolvm"], m2.onPath["rex"] = old, rex
	m2.version[old], m2.version[rex] = "smolvm 1.30.0\n", "rex 1.2.0\ncommit: def\n"
	if _, err := Ensure(context.Background(), m2.o, m2.rep()); err != nil || !m2.said(progress.Skip, StepSmolvm, "an agent's first start in a microVM sets it up") {
		t.Errorf("setup with an old smolvm: %v %+v", err, m2.events)
	}
	if _, err := EnsureSmolvm(context.Background(), m2.o, m2.rep()); err == nil || linkedTarget("linux", m2.o.Home, "smolvm") != "" {
		t.Errorf("old smolvm: %v %+v", err, m2.events)
	}
}

// zipOf is a zip of files (name → body).
func zipOf(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, body := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		w.Write([]byte(body))
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// windowsMachine is a fake Windows PC: smolvm's and Rex's zips to
// download, and what the unpacked programs report.
func windowsMachine(t *testing.T, whp, symlinks bool) *machine {
	smol := zipOf(t, map[string]string{
		"smolvm-" + SmolvmVersion + "-windows-x86_64/smolvm.exe": "MZ",
		"smolvm-" + SmolvmVersion + "-windows-x86_64/krun.dll":   "MZ",
	})
	rex := zipOf(t, map[string]string{"rex.exe": "MZ", "OpenConsole.exe": "MZ"})
	srv := serve(t, map[string][]byte{"/smolvm.zip": smol, "/rex.zip": rex})
	m := newMachine(t, false, nil)
	m.o.GOOS, m.o.GOARCH, m.o.HTTP = "windows", "amd64", srv.Client()
	m.o.WHP = func() bool { return whp }
	m.o.Symlinks = func(string) bool { return symlinks }
	m.o.SmolvmAssets = map[string]asset{"windows/amd64": {URL: srv.URL + "/smolvm.zip", SHA: shaOf(smol), Size: int64(len(smol))}}
	m.o.RexAssets = map[string]asset{"windows/amd64": {URL: srv.URL + "/rex.zip", SHA: shaOf(rex), Size: int64(len(rex))}}
	fake := m.o.Run
	m.o.Run = func(ctx context.Context, name string, args ...string) ([]byte, error) {
		switch {
		case strings.HasSuffix(name, filepath.Join("smolvm-"+SmolvmVersion, "smolvm.exe")):
			return []byte("smolvm " + SmolvmVersion + "\n"), nil
		case strings.HasSuffix(name, filepath.Join("rex-"+RexVersion, "rex.exe")):
			return []byte("rex " + RexVersion + "\ncommit: " + RexCommit + "\n"), nil
		case name == "powershell":
			_, v, _ := strings.Cut(args[len(args)-1], "\n} ") // the script's argument
			return nil, m.installs("claude", v)
		}
		return fake(ctx, name, args...)
	}
	return m
}

// On Windows, setup installs smolvm's and Rex's zips, and records where
// they are (a symlink there needs Developer Mode): agentyard runs them,
// and their folders go on PATH.
func TestWindowsSetup(t *testing.T) {
	m := windowsMachine(t, true, true)
	man, err := Ensure(context.Background(), m.o, m.rep())
	if err != nil {
		t.Fatal(err)
	}
	if man.Smolvm != nil || !m.said(progress.Skip, StepSmolvm, "first start in a microVM sets it up (a ") {
		t.Fatalf("setup installed smolvm before an agent needs it: %+v %+v", man.Smolvm, m.events)
	}
	// An agent's first start in a microVM installs it.
	if _, err := EnsureSmolvm(context.Background(), m.o, m.rep()); err != nil {
		t.Fatal(err)
	}
	man, _ = m.o.load()
	smolvm := filepath.Join(Dir(m.o.Home), "smolvm-"+SmolvmVersion, "smolvm.exe")
	rex := filepath.Join(Dir(m.o.Home), "rex-"+RexVersion, "rex.exe")
	if man.Sandbox != SandboxSmolvm || man.Smolvm == nil || man.Smolvm.Path != smolvm || man.Rex == nil || man.Rex.Path != rex {
		t.Fatalf("manifest %+v %+v %+v", man, man.Smolvm, man.Rex)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(smolvm), "krun.dll")); err != nil {
		t.Error("smolvm's DLL isn't beside it:", err)
	}
	if !m.said(progress.OK, StepSandbox, "Windows Hypervisor Platform") || !m.said(progress.Skip, StepContainer, "not supported on Windows yet") {
		t.Errorf("events %+v", m.events)
	}
	if c := man.Container; c == nil || c.Fix != "" { // least of all "in a microVM", where that may not run either
		t.Errorf("dev containers: %+v", c)
	}
	t.Setenv("PATH", "/usr/bin")
	usePath("windows", m.o.Home)
	usePath("windows", m.o.Home)
	if want := strings.Join([]string{filepath.Dir(smolvm), filepath.Dir(rex), "/usr/bin"}, string(filepath.ListSeparator)); os.Getenv("PATH") != want {
		t.Errorf("PATH %q, want %q", os.Getenv("PATH"), want)
	}
	// Again: what's recorded is used, nothing downloaded.
	m.events = nil
	m.o.SmolvmAssets, m.o.RexAssets = nil, nil
	if _, err := Ensure(context.Background(), m.o, m.rep()); err != nil || !m.said(progress.OK, StepSmolvm, "installed by agentyard") || !m.said(progress.OK, StepRex, "installed by agentyard") {
		t.Errorf("second run: %v %+v", err, m.events)
	}
}

// Without the hypervisor, or without symlinks, a Windows PC runs agents
// unisolated, and setup names the admin step that would change that.
func TestWindowsAdminSteps(t *testing.T) {
	for _, c := range []struct {
		whp, symlinks bool
		want          *Upgrade
		why           string
	}{
		{false, true, WHPUpgrade, "Hypervisor Platform is off"},
		{true, false, DevModeUpgrade, "Developer Mode is off"},
		{false, false, nil, "Hypervisor Platform is off, and this account can't make symbolic links"},
	} {
		m := windowsMachine(t, c.whp, c.symlinks)
		man, err := Ensure(context.Background(), m.o, m.rep())
		if err != nil {
			t.Fatal(err)
		}
		if c.want == nil { // both: one step that does the two
			c.want = &Upgrade{Command: WHPUpgrade.Command + " && " + DevModeUpgrade.Command}
			if man.Upgrade == nil || man.Upgrade.Command != c.want.Command || !man.Upgrade.Restart {
				t.Errorf("both off: upgrade %+v", man.Upgrade)
			}
		} else if man.Upgrade != c.want {
			t.Errorf("whp %v symlinks %v: upgrade %+v", c.whp, c.symlinks, man.Upgrade)
		}
		if man.Sandbox != SandboxNone || !strings.Contains(man.SandboxWhy, c.why) || man.Smolvm != nil || man.Rex == nil {
			t.Errorf("whp %v symlinks %v: %+v", c.whp, c.symlinks, man)
		}
		if !m.said(progress.Info, StepSandbox, c.want.Command) {
			t.Errorf("the admin step isn't shown: %+v", m.events)
		}
		// No harness until an agent needs one; then its own, as the user.
		if man.HostHarnesses["claude"] != nil || len(m.installed) != 0 {
			t.Errorf("setup installed a harness: %+v %v", man.HostHarnesses["claude"], m.installed)
		}
		if p, err := EnsureHostHarness(context.Background(), m.o, m.rep(), "claude"); err != nil || len(m.installed) != 1 {
			t.Errorf("an agent's Claude: %+v %v %v", p, err, m.installed)
		} else if man, _ := m.o.load(); man.HostHarnesses["claude"] == nil || !strings.HasSuffix(man.HostHarnesses["claude"].Path, filepath.Join("claude-"+ClaudeVersion, "claude.exe")) {
			t.Errorf("an agent's Claude: %+v", man.HostHarnesses["claude"])
		}
	}
}

func TestSandboxOnUnsupportedPlatform(t *testing.T) {
	m := newMachine(t, true, nil)
	m.o.GOOS, m.o.GOARCH = "freebsd", "amd64"
	if _, err := Ensure(context.Background(), m.o, m.rep()); err == nil || !strings.Contains(err.Error(), "doesn't run on freebsd/amd64 yet") {
		t.Errorf("freebsd: %v", err)
	}
}

func TestUsePath(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("on Windows, PATH gets the folders runtime/bin's links point to (TestWindowsSetup)")
	}
	home := t.TempDir()
	t.Setenv("PATH", "/usr/bin")
	UsePath(home) // no runtime/bin yet: unchanged
	if os.Getenv("PATH") != "/usr/bin" {
		t.Errorf("PATH %q", os.Getenv("PATH"))
	}
	os.MkdirAll(BinDir(home), 0o755)
	UsePath(home)
	UsePath(home)
	if want := BinDir(home) + ":/usr/bin"; os.Getenv("PATH") != want {
		t.Errorf("PATH %q, want %q", os.Getenv("PATH"), want)
	}
}

// Added to the group already: the administrator's command would change
// nothing, and a new login does.
func TestKVMNeedsANewLogin(t *testing.T) {
	why, how, u := sandboxOf(t.Context(), Options{GOOS: "linux", GOARCH: "amd64", Username: "x", KVM: func() KVMAccess { return KVMRelogin }})
	if why != SandboxNone || u != nil || !strings.Contains(how, "log in again") {
		t.Errorf("%s, %q, %+v", why, how, u)
	}
	for _, c := range []struct {
		member []string
		has    []int
		want   bool
	}{{[]string{"1000", "993"}, []int{1000}, true}, {[]string{"1000", "993"}, []int{1000, 993}, false}, {[]string{"1000"}, []int{1000}, false}} {
		if groupPending("993", c.member, c.has) != c.want {
			t.Errorf("%+v", c)
		}
	}
}

func TestKVMDeniedShowsTheAdminStep(t *testing.T) {
	testkit.NeedSymlinks(t)
	m := newMachine(t, false, debOf(t, []entry{{name: "./usr/bin/rex", body: "#!/bin/sh\n"}}))
	m.o.KVM = func() KVMAccess { return KVMDenied }
	man, err := Ensure(context.Background(), m.o, m.rep())
	if err != nil {
		t.Fatal(err)
	}
	if man.Upgrade == nil || man.Upgrade.Command != "sudo usermod -aG kvm ada" {
		t.Fatalf("upgrade %+v", man.Upgrade)
	}
	if !m.said(progress.Info, StepSandbox, "an admin runs once: sudo usermod -aG kvm ada") || !m.said(progress.Info, StepSandbox, "never runs it itself") {
		t.Errorf("events %+v", m.events)
	}
}

// Setup on a machine with no sandbox installs no harness: an unisolated
// agent gets its own on its first start (the daemon's EnsureHostHarness),
// so a machine whose agents run pi never gets Claude Code.
func TestNoSandboxInstallsNoHarness(t *testing.T) {
	testkit.NeedSymlinks(t)
	m := newMachine(t, false, debOf(t, []entry{{name: "./usr/bin/rex", body: "#!/bin/sh\n"}}))
	man, err := Ensure(context.Background(), m.o, m.rep())
	if err != nil {
		t.Fatal(err)
	}
	if len(m.installed) != 0 || man.HostHarnesses["claude"] != nil {
		t.Errorf("setup installed a harness: %v, %+v", m.installed, man.HostHarnesses["claude"])
	}
	if _, err := os.Lstat(filepath.Join(BinDir(m.o.Home), "claude")); err == nil {
		t.Error("setup linked runtime/bin/claude")
	}
	if _, err := Check(context.Background(), m.o, m.rep()); err != nil {
		t.Errorf("a machine with no harness yet needs setup again: %v", err)
	}
	// An agent's first start installs its harness, as the user.
	p, err := EnsureHostHarness(context.Background(), m.o, m.rep(), "claude")
	if err != nil {
		t.Fatal(err)
	}
	if len(m.installed) != 1 || m.installed[0] != ClaudeVersion {
		t.Errorf("installer runs %v", m.installed)
	}
	want, _ := filepath.EvalSymlinks(filepath.Join(m.o.installs(), "claude-"+ClaudeVersion, "claude"))
	if target, _ := filepath.EvalSymlinks(p.Path); target != want {
		t.Errorf("%s -> %q, want %q", p.Path, target, want)
	}
}

// The account's own Claude Code is the one an unisolated agent uses.
func TestNoSandboxUsesTheUsersClaude(t *testing.T) {
	testkit.NeedSymlinks(t)
	m := newMachine(t, false, debOf(t, []entry{{name: "./usr/bin/rex", body: "#!/bin/sh\n"}}))
	own := filepath.Join(t.TempDir(), "claude")
	if err := os.WriteFile(own, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	m.onPath["claude"] = own
	m.version[own] = "2.1.400 (Claude Code)\n"
	if _, err := Ensure(context.Background(), m.o, m.rep()); err != nil {
		t.Fatal(err)
	}
	p, err := EnsureHostHarness(context.Background(), m.o, m.rep(), "claude")
	if err != nil {
		t.Fatal(err)
	}
	if len(m.installed) != 0 {
		t.Errorf("installed %v over the user's own", m.installed)
	}
	if man, _ := Load(m.o.Home); man.HostHarnesses["claude"] == nil || man.HostHarnesses["claude"].Version != "2.1.400" || man.HostHarnesses["claude"].Source != own {
		t.Errorf("claude %+v (%+v)", man.HostHarnesses["claude"], p)
	}
}

func TestWithKVMNoClaudeStep(t *testing.T) {
	m := newMachine(t, true, debOf(t, []entry{{name: "./usr/bin/rex", body: "#!/bin/sh\n"}}))
	m.onPath["smolvm"] = "/nowhere/smolvm"
	_, _ = Ensure(context.Background(), m.o, m.rep())
	if len(m.installed) != 0 {
		t.Errorf("a host with a sandbox installed Claude: %v", m.installed)
	}
}

// A sandboxed machine gets the user's Claude Code only when an agent sets
// isolation: none, once.
func TestEnsureHostClaudeOnASandboxedMachine(t *testing.T) {
	testkit.NeedSymlinks(t)
	m := newMachine(t, false, debOf(t, []entry{{name: "./usr/bin/rex", body: "#!/bin/sh\n"}}))
	m.o.GVisorAssets, m.o.Run = gvisorAssetsFor(t, m.o.Run)
	man, err := Ensure(context.Background(), m.o, m.rep())
	if err != nil {
		t.Fatal(err)
	}
	if man.Sandbox != SandboxGVisor || man.HostHarnesses["claude"] != nil || len(m.installed) != 0 {
		t.Fatalf("setup installed Claude on a sandboxed machine: %+v", man.HostHarnesses["claude"])
	}
	p, err := EnsureHostHarness(context.Background(), m.o, m.rep(), "claude")
	if err != nil || p.Version != ClaudeVersion || len(m.installed) != 1 {
		t.Fatalf("%+v %v, installer runs %v", p, err, m.installed)
	}
	if man, _ = Load(m.o.Home); man.HostHarnesses["claude"] == nil {
		t.Error("the manifest doesn't record it")
	}
	if _, err := EnsureHostHarness(context.Background(), m.o, m.rep(), "claude"); err != nil || len(m.installed) != 1 {
		t.Errorf("second call: %v, installer runs %v", err, m.installed)
	}
}

// installs is what the install script of the harness whose program is binary
// leaves behind: version of it, in this home's folder for that.
func (m *machine) installs(binary, version string) error {
	for _, a := range harness.All() {
		ins, _ := a.Install(harness.InstallInput{Version: version})
		if a.Info().Binary != binary || ins.Host == nil {
			continue
		}
		m.installed = append(m.installed, version)
		bin := filepath.Join(m.o.installs(), ins.Host.Local, exe(m.o.GOOS, binary))
		m.version[bin] = harness.Plain(version) + "\n"
		if r, err := filepath.EvalSymlinks(m.o.Home); err == nil { // macOS's /var is /private/var
			m.version[filepath.Join(r, strings.TrimPrefix(bin, m.o.Home))] = m.version[bin]
		}
		return errors.Join(os.MkdirAll(filepath.Dir(bin), 0o755), os.WriteFile(bin, []byte("#!/bin/sh\n"), 0o755))
	}
	return fmt.Errorf("no harness runs %s", binary)
}

// ClaudeVersion is the Claude Code an unisolated host gets when it has
// none (the version VM templates pin: its adapter's).
var ClaudeVersion = func() string {
	a, _ := harness.Get("claude")
	ins, _ := a.Install(harness.InstallInput{})
	return ins.Host.Version
}()
