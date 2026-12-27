//go:build !windows

package devcheck

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/setup"
	"github.com/guptap504/agentyard/internal/versions"
)

func TestMain(m *testing.M) {
	var err error
	switch {
	case os.Getenv(cliEnv) != "" && len(os.Args) > 2:
		err = cli(os.Args[1], os.Args[2:])
	case engineDir() != "":
		err = engine(os.Args[1:])
	default:
		code := m.Run()
		if built != "" {
			_ = os.RemoveAll(built)
		}
		os.Exit(code)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(0)
}

// cli is a stand-in for the devcontainer CLI's up, with the fault that the
// file script names.
func cli(script string, args []string) error {
	b, err := os.ReadFile(script)
	if err != nil {
		return err
	}
	fault := strings.TrimSpace(string(b))
	fl, _ := flags(args[1:], "--workspace-folder", "--config", "--id-label", "--docker-path", "--log-format")
	engine := func(args ...string) (string, error) {
		cmd := exec.Command(fl["--docker-path"][0], args...)
		cmd.Stderr = os.Stderr
		out, err := cmd.Output()
		return strings.TrimSpace(string(out)), err
	}
	outcome := func(id string) error {
		return json.NewEncoder(os.Stdout).Encode(map[string]string{"outcome": "success", "containerId": id})
	}
	find := []string{"ps", "-q", "-a"}
	for _, l := range fl["--id-label"] {
		find = append(find, "--filter", "label="+l)
	}
	switch fault {
	case "crash":
		return errors.New("SyntaxError: Unexpected token")
	case "says error":
		fmt.Println(`{"outcome":"error","message":"no field","description":"An error occurred setting up the container."}`)
		return nil
	case "says nothing":
		return nil
	case "hang":
		time.Sleep(time.Hour)
	}
	if id, _ := engine(find...); id != "" {
		if fault != "always a new one" {
			_, err := engine("start", id)
			return errors.Join(err, outcome(id))
		}
		if _, err := engine("rm", "-f", id); err != nil {
			return err
		}
	}
	var dc struct {
		Image, WorkspaceMount, ContainerUser string
		Mounts, RunArgs                      []string
		ContainerEnv                         map[string]string
	}
	if b, err = os.ReadFile(fl["--config"][0]); err != nil || json.Unmarshal(b, &dc) != nil {
		return fmt.Errorf("%s: %v", b, err)
	}
	if fault == "no mounts" {
		dc.Mounts = nil
	}
	if fault != "no project" {
		dc.Mounts = append(dc.Mounts, dc.WorkspaceMount)
	}
	run := []string{"run", "-d"}
	for _, m := range dc.Mounts {
		if fault == "read-only ignored" {
			m = strings.ReplaceAll(m, ",readonly", "")
		}
		run = append(run, "--mount", m)
	}
	if fault != "user ignored" {
		run = append(run, "-u", dc.ContainerUser)
	} else {
		run = append(run, "-u", "root")
	}
	if fault != "environment lost" {
		for k, v := range dc.ContainerEnv {
			run = append(run, "-e", k+"="+v)
		}
	}
	for _, l := range fl["--id-label"] {
		run = append(run, "-l", l)
	}
	run = append(run, slices.DeleteFunc(dc.RunArgs, func(a string) bool {
		return fault == "network open" && strings.HasPrefix(a, "--network") || fault == "capabilities kept" && strings.HasPrefix(a, "--cap-drop") ||
			fault == "privileges" && (a == "--security-opt" || a == "no-new-privileges") ||
			fault == "labels lost" && (a == "--label" || strings.HasPrefix(a, "agentyard.create="))
	})...)
	run = append(run, dc.Image, "-c", "while sleep 1; do :; done")
	if fault == "command not overridden" {
		run[len(run)-1] = "sh"
	}
	_ = os.WriteFile(filepath.Join(os.Getenv(cliEnv), "listens"), nil, 0o600)
	if _, err := engine(run...); err != nil {
		return err
	}
	id, _ := engine(find...)
	return outcome(id)
}

// world is an engine and the stand-in CLI.
type world struct {
	dir, engine, node string
}

// withRace: these tests run with the race detector.
var withRace bool

// standIn is this test's program, which plays the CLI and the engine: a check
// starts them hundreds of times, and with the race detector in it each start
// takes a second. So those are built without.
var standIn = sync.OnceValues(func() (string, error) {
	self, err := os.Executable()
	if err != nil || !withRace {
		return self, err
	}
	dir, err := os.MkdirTemp("", "devcheck-*")
	if err != nil {
		return "", err
	}
	built = dir
	bin := filepath.Join(dir, "standin")
	if out, err := exec.Command("go", "test", "-race=false", "-c", "-o", bin, ".").CombinedOutput(); err != nil {
		return "", fmt.Errorf("building the stand-in: %w: %s", err, out)
	}
	return bin, nil
})

var built string // standIn's folder

func newWorld(t *testing.T) *world {
	self, err := standIn()
	if err != nil {
		t.Fatal(err)
	}
	w := &world{dir: t.TempDir()}
	program := func(name, env string) string {
		p := filepath.Join(w.dir, name)
		text := fmt.Sprintf("#!/bin/sh\nunset %s\n%s='%s' exec '%s' \"$@\"\n", cliEnv, env, w.dir, self)
		if err := os.WriteFile(p, []byte(text), 0o755); err != nil {
			t.Fatal(err)
		}
		return p
	}
	w.engine, w.node = program("docker", engineDirEnv), program("node", cliEnv)
	return w
}

func (w *world) cli(t *testing.T, fault string) Tool {
	p := filepath.Join(t.TempDir(), "devcontainer.js")
	if err := os.WriteFile(p, []byte(fault), 0o600); err != nil {
		t.Fatal(err)
	}
	return Tool{Node: w.node, Script: p}
}

func (w *world) options(t *testing.T, tool Tool) Options {
	return Options{New: tool, Working: w.cli(t, ""), Dir: t.TempDir(), Image: "agentyard-template:1",
		Engine: setup.Container{Engine: w.engine, Kind: "docker", InVM: true}, Log: func(s string) { t.Log(s) }}
}

// clean checks that nothing of a try is left.
func (w *world) clean(t *testing.T) {
	t.Helper()
	left, _ := filepath.Glob(filepath.Join(w.dir, "*.box"))
	images, _ := os.ReadFile(filepath.Join(w.dir, "images"))
	if len(left) > 0 || len(images) > 0 {
		t.Errorf("left %v and images %q", left, images)
	}
}

func TestOneThatWorksPasses(t *testing.T) {
	w := newWorld(t)
	res, err := Run(t.Context(), w.options(t, w.cli(t, "")))
	if err != nil || res.Failed != "" {
		t.Errorf("%+v %v", res, err)
	}
	w.clean(t)
}

// Each way a new version may break is found, and said.
func TestBrokenOnesFail(t *testing.T) {
	for fault, want := range map[string]string{
		"crash":                  "it takes over a container",
		"says error":             "it takes over a container",
		"says nothing":           "it takes over a container",
		"always a new one":       "it takes over a container",
		"user ignored":           "", // agentyard says who runs a command
		"network open":           "a container has no network of its own",
		"capabilities kept":      "a container has no capabilities",
		"privileges":             "a container can't gain privileges",
		"read-only ignored":      "a read-only folder can't be written",
		"environment lost":       "a container has its environment",
		"no mounts":              "a running container is listed, with its labels and folders",
		"no project":             "a running container is listed, with its labels and folders",
		"labels lost":            "a running container is listed, with its labels and folders",
		"command not overridden": "", // it runs from its start on: a stopped one is started
	} {
		t.Run(fault, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t)
			res, err := Run(t.Context(), w.options(t, w.cli(t, fault)))
			if err != nil {
				t.Fatal(err)
			}
			if want == "" != (res.Failed == "") || !strings.HasPrefix(res.Failed, want) {
				t.Errorf("%+v", res)
			}
			w.clean(t)
		})
	}
}

// Where the one in use doesn't pass either, a new one isn't failed.
func TestNotTriedIsNoFailure(t *testing.T) {
	w := newWorld(t)
	o := w.options(t, w.cli(t, "crash"))
	o.Working = w.cli(t, "crash")
	if res, err := Run(t.Context(), o); err == nil || res.Failed != "" {
		t.Errorf("%+v %v", res, err)
	}
	w.clean(t)

	// The engine stops in the middle.
	o = w.options(t, w.cli(t, ""))
	n := 0
	o.Log = func(string) {
		if n++; n == 12 {
			_ = os.WriteFile(filepath.Join(w.dir, "down"), nil, 0o600)
		}
	}
	if res, err := Run(t.Context(), o); err == nil || res.Failed != "" {
		t.Errorf("without its engine: %+v %v", res, err)
	}

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if res, err := Run(ctx, w.options(t, w.cli(t, ""))); err == nil || res.Failed != "" {
		t.Errorf("stopped: %+v %v", res, err)
	}
}

func TestHold(t *testing.T) {
	w := newWorld(t)
	if why := Hold(t.Context(), w.engine, "agentyard-template:1"); why != "" {
		t.Errorf("held: %s", why)
	}
	if why := Hold(t.Context(), w.engine, ""); !strings.Contains(why, "has been built") {
		t.Errorf("no image: %q", why)
	}
	_ = os.WriteFile(filepath.Join(w.dir, "down"), nil, 0o600)
	if why := Hold(t.Context(), w.engine, "agentyard-template:1"); why != "it's tried once docker runs" {
		t.Errorf("no engine: %q", why)
	}
}

// What a try that was killed left is removed, and nothing else.
func TestEnd(t *testing.T) {
	w := newWorld(t)
	o := w.options(t, w.cli(t, ""))
	if err := os.WriteFile(filepath.Join(o.Dir, ranFile), []byte(w.engine), 0o600); err != nil {
		t.Fatal(err)
	}
	try := func(dir string) *try {
		tr := &try{Options: o, ctx: t.Context(), dir: dir}
		if err := tr.setup(); err != nil {
			t.Fatal(err)
		}
		if err := steps(tr.use("working", o.Working), tr.make); err != nil {
			t.Fatal(err)
		}
		return tr
	}
	try(filepath.Join(o.Dir, "2"))
	other := try(filepath.Join(t.TempDir(), "1"))
	End(t.Context(), o.Dir)
	End(t.Context(), t.TempDir()) // another check's
	if left, _ := filepath.Glob(filepath.Join(w.dir, "*.box")); len(left) != 1 {
		t.Errorf("left %v", left)
	}
	if err := other.close(); err != nil {
		t.Error(err)
	}
	w.clean(t)
}

// Both are looked after, on every system that has dev containers.
func TestKept(t *testing.T) {
	got := versions.Read(t.TempDir(), map[string][]string{setup.Devcontainer: nil, setup.Node: nil})
	if len(got) != 2 || got[0].Version != setup.DevcontainerCLIVersion || got[1].Version != setup.NodeVersion {
		t.Errorf("%+v", got)
	}
}

// TestITCheck tries the real devcontainer CLIs and Node.js of this
// environment, beside each other: go test -run IT -v ./internal/devcheck with
// AGENTYARD_IT=1, AGENTYARD_IT_DEVC and AGENTYARD_IT_DEVC_NEW (each a
// devcontainer.js), AGENTYARD_IT_NODE and AGENTYARD_IT_NODE_NEW. With
// AGENTYARD_IT_ENGINE (docker or podman) and AGENTYARD_IT_IMAGE (one with an
// agent user, uid 1000) it's on that engine, else on the stand-in.
func TestITCheck(t *testing.T) {
	if os.Getenv("AGENTYARD_IT") != "1" { // it needs no smolvm, as others do
		t.Skip("set AGENTYARD_IT=1 to run it")
	}
	was := Tool{Node: os.Getenv("AGENTYARD_IT_NODE"), Script: os.Getenv("AGENTYARD_IT_DEVC")}
	if was.Node == "" || was.Script == "" {
		t.Skip("AGENTYARD_IT_NODE and AGENTYARD_IT_DEVC name no devcontainer CLI")
	}
	is := Tool{Node: was.Node, Script: was.Script}
	if n := os.Getenv("AGENTYARD_IT_NODE_NEW"); n != "" {
		is.Node = n
	}
	if s := os.Getenv("AGENTYARD_IT_DEVC_NEW"); s != "" {
		is.Script = s
	}
	w := newWorld(t)
	o := w.options(t, is)
	o.Working = was
	if e := os.Getenv("AGENTYARD_IT_ENGINE"); e != "" {
		p, err := exec.LookPath(e)
		if err != nil {
			t.Skip(err)
		}
		so := setup.Options{Home: t.TempDir(), User: os.Getenv("HOME"), LookPath: func(string) (string, error) { return "", exec.ErrNotFound }}
		o.Engine, o.Image = *setup.DetectContainer(t.Context(), so), os.Getenv("AGENTYARD_IT_IMAGE")
		if kind := filepath.Base(p); o.Engine.Kind != kind { // a machine with both, where setup prefers the rootless one
			o.Engine = setup.Container{Engine: p, Kind: kind, InVM: runtime.GOOS == "darwin"}
		}
		o.Engine.Why = "" // its CLI is the test's, not setup's
		if o.Image == "" {
			t.Skip("no AGENTYARD_IT_IMAGE")
		}
	}
	res, err := Run(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("%+v", res)
	if want := os.Getenv("AGENTYARD_IT_FAILS"); (res.Failed != "") != (want != "") {
		t.Fatalf("it found %+v", res)
	}
	w.clean(t)
}
