package daemon

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ulikunitz/xz"

	"github.com/guptap504/agentyard/internal/broker"
	"github.com/guptap504/agentyard/internal/browsercheck"
	"github.com/guptap504/agentyard/internal/clean"
	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/control"
	"github.com/guptap504/agentyard/internal/driver/fake"
	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/setup"
	"github.com/guptap504/agentyard/internal/versions"
)

const browserFile = "Chromium Embedded Framework"

// checkBrowser is guest check for a version that says whether it works.
func checkBrowser(dir string) {
	b, err := os.ReadFile(filepath.Join(dir, browsercheck.Framework, browserFile))
	res := versions.Result{}
	if err != nil || string(b) != "works" {
		res.Failed, res.Why = "it shows a page", fmt.Sprintf("blank (%s, %v)", b, err)
	}
	_ = json.NewEncoder(os.Stdout).Encode(res)
}

// cef is CEF's server.
type cef struct {
	mu    sync.Mutex
	works map[string]string // by version: what its engine is
	away  bool
	got   []string // the versions downloaded

	ads, adsAre string // GitHub's newest ad blocker, and what it is
}

func (c *cef) RoundTrip(r *http.Request) (*http.Response, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if b := adBlockerZip(c.adsAre); c.ads != "" && !c.away && r.URL.Host == "api.github.com" {
		return &http.Response{StatusCode: http.StatusOK, Status: "200 OK", Body: io.NopCloser(bytes.NewReader(adBlockerPage(c.ads, b)))}, nil
	} else if c.ads != "" && !c.away && strings.Contains(r.URL.Path, "/uBOLite_"+c.ads+".") {
		return &http.Response{StatusCode: http.StatusOK, Status: "200 OK", Body: io.NopCloser(bytes.NewReader(b))}, nil
	}
	if c.away || r.URL.Host != "cef-builds.spotifycdn.com" {
		return nil, errors.New("away")
	}
	answer := func(b []byte) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Status: "200 OK", Body: io.NopCloser(bytes.NewReader(b))}, nil
	}
	name := func(v, p string) string { return "cef_binary_" + v + "+gabc_" + p + "_minimal.tar.xz" }
	if r.URL.Path == "/index.json" {
		index := map[string]any{}
		for _, p := range []string{"macosarm64", "macosx64", "windows64", "linux64", "linuxarm64"} {
			var vs []any
			for v := range c.works {
				vs = append(vs, map[string]any{"cef_version": v + "+gabc", "channel": "stable", "files": []any{map[string]string{"type": "minimal", "name": name(v, p)}}})
			}
			index[p] = map[string]any{"versions": vs}
		}
		b, _ := json.Marshal(index)
		return answer(b)
	}
	for v, body := range c.works {
		if !strings.HasPrefix(r.URL.Path, "/cef_binary_"+v+"+") {
			continue
		}
		var out bytes.Buffer
		w, _ := xz.NewWriter(&out)
		tw := tar.NewWriter(w)
		top := "top/Release/"
		if runtime.GOOS == "darwin" {
			top += browsercheck.Framework + "/"
		}
		_ = tw.WriteHeader(&tar.Header{Name: top + browserFile, Mode: 0o755, Size: int64(len(body)), Typeflag: tar.TypeReg})
		_, _ = tw.Write([]byte(body))
		_ = errors.Join(tw.Close(), w.Close())
		if strings.HasSuffix(r.URL.Path, ".sha256") {
			return answer(fmt.Appendf(nil, "%x", sha256.Sum256(out.Bytes())))
		}
		c.got = append(c.got, v)
		return answer(out.Bytes())
	}
	return nil, errors.New("no " + r.URL.Path)
}

func (c *cef) set(f func()) { c.mu.Lock(); f(); c.mu.Unlock() }

// downloads are those since the last call.
func (c *cef) downloads() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	s := strings.Join(c.got, " ")
	c.got = nil
	return s
}

// The browser is on a machine once its user asks for it, and from then on
// kept as the rest is: newer ones that work, and the user's choice.
func TestInstallBrowser(t *testing.T) {
	if !setup.BrowserSupported() {
		if err := (&Daemon{}).InstallBrowser(t.Context(), nil); !errors.Is(err, setup.ErrNoBrowser) {
			t.Error(err)
		}
		return // there's none here yet
	}
	server := &cef{works: map[string]string{"997.0.1": "works", "998.0.1": "broken"}}
	was := http.DefaultClient.Transport
	http.DefaultClient.Transport = server
	t.Setenv(browsercheck.EnvProgram, "")
	defer func() {
		http.DefaultClient.Transport = was
		harness.Use(setup.Browser, "")
		harness.Avoid(setup.Browser, "")
		harness.Keep(setup.Browser, false)
	}()
	home := t.TempDir()
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	m, err := config.ParseMesh("mesh.yaml", []byte("projects: {}\n"), "/home/me")
	if err != nil {
		t.Fatal(err)
	}
	b, err := broker.New(broker.Config{Dir: home, Mesh: m, VM: fake.NewVM(), Rex: fake.NewRex(), Templates: fake.NewTemplates(), Harness: &fake.Harness{}})
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	log := &syncBuffer{}
	defer func() {
		if t.Failed() {
			t.Log(log.String())
		}
	}()
	d := &Daemon{Broker: b, o: Options{Dir: home, UserHome: "/home/me"}, ctx: ctx, log: slog.New(slog.NewTextHandler(log, nil))}
	if err := d.InstallBrowser(ctx, nil); err == nil || !strings.Contains(err.Error(), "isn't set up") {
		t.Errorf("before setup: %v", err)
	}
	d.versions = d.newVersions(func() clean.Inputs { return clean.Inputs{} }, nil)
	installed := func(want string) {
		t.Helper()
		dir, v, ok := setup.BrowserInstalled(home)
		if v != want || ok != (want != "") {
			t.Errorf("installed %q (%s), want %q", v, dir, want)
		}
	}
	status := func() (got string) {
		for _, s := range d.HarnessStatus() {
			if s.Harness == setup.Browser {
				got = s.Label + " " + s.Version + " " + s.State
			}
		}
		return got
	}
	var steps []string
	sink := progress.SinkFunc(func(e progress.Event) { steps = append(steps, e.Msg) })

	if err := d.InstallVersion(ctx, control.VersionsParams{Harness: setup.AdBlocker}); err == nil {
		t.Error("an ad blocker without a browser")
	}
	if status() != "" {
		t.Error("it's said to be here: " + status())
	}
	if err := d.InstallBrowser(ctx, sink); err == nil || !strings.Contains(err.Error(), "agentyard-browser") || server.downloads() != "" {
		t.Errorf("without its program: %v", err)
	}
	program := "/x/agentyard-browser"
	if runtime.GOOS == "linux" { // it's asked whether it can run here
		program = "/bin/true"
	}
	t.Setenv(browsercheck.EnvProgram, program)
	// Nothing works: nothing is kept (the built-in version can't be had).
	server.set(func() { server.works["997.0.1"] = "broken" })
	if err := d.InstallBrowser(ctx, sink); err == nil || server.downloads() != "998.0.1" {
		t.Errorf("one that doesn't work: %v", err)
	}
	if left, _ := filepath.Glob(filepath.Join(home, "runtime", "browser", "*")); len(left) != 0 {
		t.Errorf("left %q", left)
	}
	installed("")

	server.set(func() { server.works = map[string]string{"997.0.1": "works"} })
	steps = nil
	if err := d.InstallBrowser(ctx, sink); err != nil {
		t.Fatal(err)
	}
	installed("997.0.1")
	if said := strings.Join(steps, "\n"); !strings.Contains(said, "downloading the browser") || !strings.Contains(said, "checking that") {
		t.Errorf("said %s", said)
	}
	if err := d.InstallBrowser(ctx, sink); err != nil || server.downloads() != "997.0.1" {
		t.Errorf("again: %v", err)
	}
	if got := status(); got != "Browser (Chromium) 997.0.1 current" {
		t.Error(got)
	}

	// Newer ones by themselves, and one that's chosen though it's gone.
	ran := make(chan struct{})
	go func() { d.versions.Run(ctx); close(ran) }()
	defer func() {
		cancel()
		<-ran
		d.browser.Lock()   // keepBrowser, which Run doesn't wait for, is done too
		d.browser.Unlock() //nolint:staticcheck // that's all
	}()
	newest := func(v string) {
		t.Helper()
		server.set(func() { server.works[v] = "works" })
		if err := d.CheckVersions(ctx, control.VersionsParams{Harness: setup.Browser}); err != nil {
			t.Fatal(err)
		}
		waitUntil(t, v, 20*time.Second, func() bool { _, have, _ := setup.BrowserInstalled(home); return have == v })
	}
	newest("998.0.1")
	newest("999.0.1")
	newest("1000.0.1")
	waitUntil(t, "the oldest to go", 20*time.Second, func() bool {
		_, err := os.Stat(filepath.Join(home, "runtime", "browser", "998.0.1"))
		return os.IsNotExist(err)
	})
	server.downloads()
	if err := d.UseVersion(ctx, control.VersionsParams{Harness: setup.Browser, Version: "998.0.1"}); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "the chosen one", 20*time.Second, func() bool { _, v, _ := setup.BrowserInstalled(home); return v == "998.0.1" })
	if got := server.downloads(); got != "998.0.1" {
		t.Errorf("downloaded %s for it", got)
	}

	// In the list of what's here, to remove; then of what can be had, to
	// install before a page is opened.
	find := func(all []versions.Status) *versions.Status {
		if i := slices.IndexFunc(all, func(s versions.Status) bool { return s.Harness == setup.Browser }); i >= 0 {
			return &all[i]
		}
		return nil
	}
	if s := find(d.HarnessStatus()); s == nil || !s.Removable || find(d.available()) != nil {
		t.Errorf("one that's here: %+v; to be had: %+v", s, find(d.available()))
	}
	theirs := notTheirs(control.MachineInfo{Versions: d.HarnessStatus()})
	if s := find(theirs.Versions); s == nil || s.Removable {
		t.Errorf("another host sees %+v", s)
	}
	waitUntil(t, "it to be removed", 20*time.Second, func() bool { // the chosen one may still be on its way through
		return d.RemoveVersion(ctx, control.VersionsParams{Harness: setup.Browser}) == nil
	})
	installed("")
	if s := find(d.available()); s == nil || s.State != versions.Absent || find(d.HarnessStatus()) != nil {
		t.Errorf("one that was removed: %+v; here: %+v", s, find(d.HarnessStatus()))
	}
	if find(notTheirs(control.MachineInfo{Available: d.available()}).Available) != nil {
		t.Error("another host can have it")
	}
	server.downloads()
	if err := d.InstallVersion(ctx, control.VersionsParams{Harness: setup.Browser}); err != nil {
		t.Fatal(err)
	}
	if _, v, ok := setup.BrowserInstalled(home); !ok || server.downloads() == "" {
		t.Errorf("installed ahead: %s, %v", v, ok)
	}
	adBlocker(t, ctx, d, server, home)
}
