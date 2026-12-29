package smolvm

import (
	"context"
	"errors"
	"github.com/guptap504/agentyard/internal/testkit"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

// fakeRunner answers by the first two args ("machine status", …) and
// records every call.
type fakeRunner struct {
	calls [][]string
	reply map[string]reply
}

type reply struct {
	out, err string
	code     int
}

func (f *fakeRunner) run(_ context.Context, args []string, _ []byte) ([]byte, []byte, int, error) {
	f.calls = append(f.calls, args)
	r := f.reply[args[0]+" "+args[1]]
	return []byte(r.out), []byte(r.err), r.code, nil
}

func newFake(replies map[string]reply) (*CLI, *fakeRunner) {
	f := &fakeRunner{reply: replies}
	return &CLI{Run: f.run}, f
}

func TestMachine(t *testing.T) {
	c, f := newFake(map[string]reply{
		"machine status": {out: `{"name":"a-agent","state":"running","labels":{"agentyard.template":"abc","k":"v=w"},"cpus":4}`},
	})
	m, err := c.Machine(context.Background(), "a-agent")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"machine", "status", "--error-format", "json", "--name", "a-agent", "--json"}
	if !reflect.DeepEqual(f.calls[0], want) {
		t.Errorf("argv = %q, want %q", f.calls[0], want)
	}
	if !m.Exists || !m.Running || m.Labels["agentyard.template"] != "abc" || m.Labels["k"] != "v=w" {
		t.Errorf("machine = %+v", m)
	}

	c, _ = newFake(map[string]reply{
		"machine status": {err: `{"error":{"code":"NOT_FOUND","message":"vm not found: x"}}`, code: 1},
	})
	m, err = c.Machine(context.Background(), "x")
	if err != nil || m.Exists || m.Name != "x" {
		t.Errorf("missing machine = %+v, %v; want Exists=false, no error", m, err)
	}

	c, _ = newFake(map[string]reply{
		"machine status": {err: "boom", code: 2},
	})
	if _, err := c.Machine(context.Background(), "x"); err == nil || errors.Is(err, ErrNotFound) {
		t.Errorf("err = %v, want a plain failure", err)
	}
}

func TestList(t *testing.T) {
	c, _ := newFake(map[string]reply{
		"machine ls": {out: `[{"name":"a","state":"stopped","labels":{}},{"name":"b","state":"running","labels":{"x":"1"}}]`},
	})
	ms, err := c.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(ms) != 2 || ms[0].Running || !ms[1].Running || ms[1].Labels["x"] != "1" || !ms[0].Exists {
		t.Errorf("list = %+v", ms)
	}
}

func TestErrorsMap(t *testing.T) {
	for _, tc := range []struct {
		stderr string
		is     error
	}{
		{`{"error":{"code":"CONFLICT","message":"machine already exists"}}`, ErrConflict},
		{`{"error":{"code":"NOT_FOUND","message":"mount source not found: /x"}}`, ErrNotFound},
		{"WARN something\n" + `{"error":{"code":"SMOLVM_ERROR","message":"agent operation failed: connect: machine 'x' is not running. Start it"}}`, ErrNotRunning},
	} {
		err := parseError([]string{"machine", "create"}, []byte(tc.stderr), 1)
		if !errors.Is(err, tc.is) {
			t.Errorf("%s: %v is not %v", tc.stderr, err, tc.is)
		}
	}
	err := parseError([]string{"machine", "start"}, []byte("plain text failure\n"), 3)
	var e *Error
	if !errors.As(err, &e) || e.Code != "" || e.ExitCode != 3 || !strings.Contains(err.Error(), "plain text failure") {
		t.Errorf("text error = %#v", err)
	}
}

func TestCreateMakesMountDirsUnderHome(t *testing.T) {
	home := t.TempDir()
	project := filepath.Join(t.TempDir(), "proj") // not under home: never made
	c, f := newFake(nil)
	c.Home = home
	state := filepath.Join(home, "state", "a")
	guest := filepath.Join(home, "guest")
	argv := []string{"smolvm", "machine", "create", "--name", "a-agent", "-v", project + ":/workspace", "-v", state + ":/state", "-v", guest + ":/opt/agentyard:ro", "--label", "k=v"}
	if err := c.Create(context.Background(), argv); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{state, guest} {
		if fi, err := os.Stat(d); err != nil || !fi.IsDir() || (testkit.UnixModes && fi.Mode().Perm() != 0o700) {
			t.Errorf("%s: %v %v", d, fi, err)
		}
	}
	if _, err := os.Stat(project); !os.IsNotExist(err) {
		t.Errorf("made the project dir: %v", err)
	}
	want := append([]string{"machine", "create", "--error-format", "json"}, argv[3:]...)
	if !reflect.DeepEqual(f.calls[0], want) {
		t.Errorf("argv = %q\nwant %q", f.calls[0], want)
	}
	if err := c.Create(context.Background(), []string{"rex", "new"}); !errors.Is(err, ErrBadArgv) {
		t.Errorf("non-smolvm argv: %v", err)
	}
}

func TestDeleteIsIdempotent(t *testing.T) {
	c, f := newFake(map[string]reply{
		"machine delete": {err: `{"error":{"code":"NOT_FOUND","message":"vm not found: x"}}`, code: 1},
	})
	if err := c.Delete(context.Background(), "x"); err != nil {
		t.Errorf("delete missing: %v", err)
	}
	if got := strings.Join(f.calls[0], " "); got != "machine delete --error-format json --name x -f" {
		t.Errorf("argv = %s", got)
	}
}

func TestExec(t *testing.T) {
	c, f := newFake(map[string]reply{
		"machine exec": {out: "hi\n"},
	})
	out, err := c.Output(context.Background(), "a", ExecOpts{User: "root", Env: []string{"A=1"}}, []string{"echo", "hi"})
	if err != nil || string(out) != "hi\n" {
		t.Fatalf("out %q err %v", out, err)
	}
	if got := strings.Join(f.calls[0], " "); got != "machine exec --error-format json --name a -u root -e A=1 -- echo hi" {
		t.Errorf("argv = %s", got)
	}
	if err := c.Exec(context.Background(), "a", []string{"true"}); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(f.calls[1], " "); got != "machine exec --error-format json --name a -u agent -- true" {
		t.Errorf("Exec argv = %s (want -u agent)", got)
	}

	// The command failed: its own stderr, no smolvm JSON.
	c, _ = newFake(map[string]reply{"machine exec": {err: "sh: nope\n", code: 3}})
	_, err = c.Output(context.Background(), "a", ExecOpts{}, []string{"sh", "-c", "exit 3"})
	var ee *ExitError
	if !errors.As(err, &ee) || ee.ExitCode != 3 || !strings.Contains(err.Error(), "sh: nope") {
		t.Errorf("exit error = %v", err)
	}
	// smolvm failed: the machine isn't running.
	c, _ = newFake(map[string]reply{"machine exec": {err: `{"error":{"code":"SMOLVM_ERROR","message":"agent operation failed: connect: machine 'a' is not running."}}`, code: 1}})
	if _, err := c.Output(context.Background(), "a", ExecOpts{}, []string{"true"}); !errors.Is(err, ErrNotRunning) {
		t.Errorf("stopped exec = %v", err)
	}
}

// smolvm on Windows splits a socket flag at its first colon: the host path
// goes without its drive, and smolvm runs in that drive's root.
func TestSocketArgsOnWindows(t *testing.T) {
	args := []string{"machine", "create", "-v", `C:\p:/workspace`,
		"--mount-socket", `C:\h\agents\a.sock:/run/agentyard.sock`,
		"--expose-socket", `/run/rex.sock:C:\h\rex\a.sock`}
	got, dir := socketArgs("windows", args)
	want := []string{"machine", "create", "-v", `C:\p:/workspace`,
		"--mount-socket", `\h\agents\a.sock:/run/agentyard.sock`,
		"--expose-socket", `/run/rex.sock:\h\rex\a.sock`}
	if dir != `C:\` || !slices.Equal(got, want) {
		t.Errorf("got %q in %q", got, dir)
	}
	if args[5] != `C:\h\agents\a.sock:/run/agentyard.sock` {
		t.Error("changed the caller's args")
	}
	if got, dir := socketArgs("linux", args); dir != "" || !slices.Equal(got, args) {
		t.Errorf("linux: %q %q", got, dir)
	}
}

// Before an agent's first start in a microVM there's no smolvm: then no
// machine exists either. A lookup finds none, a list is empty and a delete
// has nothing to do; a create fails saying smolvm isn't installed.
func TestNoSmolvmNoMachines(t *testing.T) {
	ctx := context.Background()
	for _, bin := range []string{filepath.Join(t.TempDir(), "smolvm"), "agentyard-no-such-smolvm"} {
		c := &CLI{Bin: bin, Home: t.TempDir()}
		if m, err := c.Machine(ctx, "ay-x-agent"); err != nil || m.Exists {
			t.Errorf("%s: Machine: %+v %v", bin, m, err)
		}
		if ms, err := c.List(ctx); err != nil || len(ms) != 0 {
			t.Errorf("%s: List: %v %v", bin, ms, err)
		}
		if ms, err := c.Machines(ctx); err != nil || len(ms) != 0 {
			t.Errorf("%s: Machines: %v %v", bin, ms, err)
		}
		if err := c.Delete(ctx, "ay-x-agent"); err != nil {
			t.Errorf("%s: Delete: %v", bin, err)
		}
		if err := c.PrunePack(ctx, "x"); err != nil {
			t.Errorf("%s: PrunePack: %v", bin, err)
		}
		err := c.Create(ctx, []string{"smolvm", "machine", "create", "--name", "ay-x-agent", "--from", "t.smolmachine"})
		if !errors.Is(err, ErrNoSmolvm) || !strings.Contains(err.Error(), "smolvm isn't installed") {
			t.Errorf("%s: Create: %v", bin, err)
		}
	}
}

// A smolvm that hangs is an error, and one that was cancelled stays that.
func TestSmolvmHangs(t *testing.T) {
	was := askTimeout
	askTimeout = 50 * time.Millisecond
	defer func() { askTimeout = was }()
	c := &CLI{Run: func(ctx context.Context, _ []string, _ []byte) ([]byte, []byte, int, error) {
		<-ctx.Done()
		return nil, nil, -1, ctx.Err()
	}}
	if _, err := c.Machine(context.Background(), "x"); err == nil || !strings.Contains(err.Error(), "didn't answer") {
		t.Errorf("status: %v", err)
	}
	if _, err := c.List(context.Background()); err == nil || !strings.Contains(err.Error(), "didn't answer") {
		t.Errorf("ls: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := c.Machine(ctx, "x"); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled: %v", err)
	}
}

// A start that never ends fails, with what smolvm said last, and leaves the
// machine stopped; one that was cancelled, or failed, stays that.
func TestStartHangs(t *testing.T) {
	defer func(was tries) { startTries = was }(startTries)
	startTries = tries{50 * time.Millisecond}
	var ran []string
	stopFails := false
	c := &CLI{Run: func(ctx context.Context, args []string, _ []byte) ([]byte, []byte, int, error) {
		ran = append(ran, args[1])
		if args[1] == "stop" {
			if stopFails {
				return nil, []byte(`{"error":{"code":"X","message":"no stopping it"}}`), 1, nil
			}
			return nil, nil, 0, nil
		}
		<-ctx.Done()
		return []byte("out\n"), []byte("Starting...\n\x1b[2mpreparing the workload\x1b[0m\r\n"), -1, ctx.Err()
	}}
	err := c.Start(context.Background(), "x")
	if err == nil || !strings.Contains(err.Error(), "timed out starting the microVM x") || !strings.HasSuffix(err.Error(), "the last it said: preparing the workload") {
		t.Errorf("a start that hangs: %v", err)
	}
	if !slices.Equal(ran, []string{"start", "stop"}) {
		t.Errorf("ran %q", ran)
	}
	stopFails = true
	if err := c.Start(context.Background(), "x"); err == nil || !strings.Contains(err.Error(), "no stopping it") {
		t.Errorf("one that can't be stopped either: %v", err)
	}
	ran = nil
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := c.Start(ctx, "x"); !errors.Is(err, context.Canceled) || len(ran) != 1 {
		t.Errorf("cancelled: %v, ran %q", err, ran)
	}
	c.Run = func(context.Context, []string, []byte) ([]byte, []byte, int, error) {
		return nil, []byte(`{"error":{"code":"NOT_FOUND","message":"no such machine"}}`), 1, nil
	}
	if err := c.Start(context.Background(), "x"); !errors.Is(err, ErrNotFound) {
		t.Errorf("a missing one: %v", err)
	}
}
