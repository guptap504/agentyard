package gvisor

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/spec"
)

// A rebuilt rootfs takes the old one's place, which stays beside it as long
// as a sandbox started from it runs.
func TestRebuiltRootfs(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("gVisor runs on Linux; the fake runsc is a shell script")
	}
	home := t.TempDir()
	write := func(path, s string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(s), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	status := filepath.Join(home, "status")
	runsc := filepath.Join(home, "runsc")
	write(runsc, "#!/bin/sh\ncase \"$*\" in *' state '*) cat "+status+" ;; esac\n")
	write(status, `{"status":"running"}`)
	dir := spec.GVisorDir(home, "a-agent")
	write(filepath.Join(dir, madeFile), "")
	write(filepath.Join(dir, "config.json"), `{"annotations":{"`+spec.LabelTemplate+`":"abc"}}`)
	c := &CLI{Home: home, Env: &spec.GVisorEnv{Runsc: runsc, Root: filepath.Join(home, "runtime", "gvisor", "state")}}
	rootfs := spec.GVisorRootfs(home, "abc")
	plan := spec.TemplatePlan{Hash: "abc", Image: rootfs}
	commit := func(what string) {
		t.Helper()
		write(filepath.Join(rootfs+".new", "etc", "v"), what)
		if _, err := c.Command(t.Context(), []string{"gvisor", "commit", rootfs + ".new", rootfs, rootfs + ".base"}); err != nil {
			t.Fatal(err)
		}
	}
	is := func(path, want string) {
		t.Helper()
		b, _ := os.ReadFile(filepath.Join(path, "etc", "v"))
		if string(b) != want {
			t.Fatalf("%s has %q, not %q", path, b, want)
		}
	}
	held := func(want bool) {
		t.Helper()
		if got, err := c.DropOld(t.Context(), plan); err != nil || got != want {
			t.Fatalf("held %v %v, not %v", got, err, want)
		}
	}
	started := func(at time.Time) {
		t.Helper()
		if err := c.Env.Started("a-agent", runsc, 1); err != nil {
			t.Fatal(err)
		}
		f := filepath.Join(home, "runtime", "gvisor", "started", "a-agent")
		if err := os.Chtimes(f, at, at); err != nil {
			t.Fatal(err)
		}
	}

	commit("1")
	held(false)
	if _, err := os.Stat(rootfs + oldSuffix); err == nil {
		t.Fatal("a first build left an old one")
	}
	commit("2")
	is(rootfs, "2")
	is(rootfs+oldSuffix, "1")
	held(true) // a start may just be opening it
	at := time.Now().Add(-time.Hour)
	os.Chtimes(rootfs+oldSuffix, at, at)
	held(true) // when the running one started isn't known
	started(at.Add(-24 * time.Hour))
	held(true)
	is(rootfs+oldSuffix, "1")
	started(at.Add(30 * time.Minute)) // it started again since, from the new one
	run := filepath.Join(home, "runtime", "gvisor", "run", "agentyard-run-1")
	os.MkdirAll(run, 0o755)
	os.Chtimes(run, at, at)
	held(true) // a tool layer is being filled from the old one
	os.Remove(run)
	held(false)
	if _, err := os.Stat(rootfs + oldSuffix); err == nil {
		t.Fatal("the old one stays")
	}
	is(rootfs, "2")

	commit("3")
	at = time.Now().Add(-time.Hour)
	os.Chtimes(rootfs+oldSuffix, at, at)
	started(at.Add(-24 * time.Hour))
	write(status, `{"status":"stopped"}`)
	held(false) // it doesn't run
	is(rootfs, "3")
}
