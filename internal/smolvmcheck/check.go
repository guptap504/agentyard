// Package smolvmcheck tries a new smolvm on this machine before agents use
// it: everything agentyard does with one, on machines made for it in a
// folder of their own (SMOLVM_DATA_DIR), so nothing of the user's is
// touched. The smolvm that works now makes a machine from one of this
// home's templates and leaves it running, the new one takes it over, and at
// the end the working one gets it back with a machine the new one made: a
// new version is used only if going back from it works too, with what's in
// the machines kept.
//
// One machine runs at a time, with 1 GB. It takes 15 to 30 seconds.
package smolvmcheck

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/guptap504/agentyard/internal/disk"
	"github.com/guptap504/agentyard/internal/driver/smolvm"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/sys"
	"github.com/guptap504/agentyard/internal/versions"
)

// Options say what to try.
type Options struct {
	New, Working string // the programs: the one to try, and the one agents use
	Template     string // a template of this home (.smolmachine), only read
	Dir          string // an empty folder for all of it, its path short: sockets are in it
	Log          func(string)
}

// Result is what trying it found.
type Result = versions.Result

const (
	room   = 4 * disk.GB // what must be free: a try needs about 1.5 GB of it for a minute
	memory = 1 << 30     // its machine's
	stepIn = time.Minute // for one step: the slowest takes 6 seconds
)

// limit is how long a step may take: on Windows a machine's start and a pack
// get stuck at times, and the driver tries them twice more, stepIn each.
var limit = limitOn(runtime.GOOS)

func limitOn(goos string) time.Duration {
	if goos == "windows" {
		return 4 * stepIn
	}
	return stepIn
}

// Hold is why nothing can be tried now ("": it can). template is the one to
// try with, home where the try's folder goes. That the machine can run
// microVMs at all is setup's to know.
func Hold(template, dir string) string {
	if template == "" {
		return "it's tried once an agent's sandbox has been built here"
	}
	if free, err := disk.Free(dir); err == nil && free < room {
		return fmt.Sprintf("trying it needs %s of free disk space, and there's %s", disk.Human(room), disk.Human(free))
	}
	if m, ok := sys.MemoryNow(); ok && m.Free < memory*3/2 || !ok && sys.MemoryShort() {
		return "this machine is short of memory"
	}
	return ""
}

// Run tries o.New. An error means that it couldn't be tried: the smolvm that
// works now doesn't pass here either (the network is away, say). A failure
// counts only if it happens twice, with the working one passing in between.
func Run(ctx context.Context, o Options) (Result, error) {
	start := time.Now()
	if err := os.WriteFile(filepath.Join(o.Dir, ranFile), []byte(o.Working), 0o600); err != nil {
		return Result{}, err
	}
	res, err := run(ctx, o, "1")
	if err == nil && res.Failed != "" {
		was := o
		was.New = o.Working
		if r, werr := run(ctx, was, "2"); werr != nil || r.Failed != "" {
			return Result{}, fmt.Errorf("the check that %s fails with the smolvm in use too: %s", res.Failed, res.Why)
		}
		res, err = run(ctx, o, "3")
	}
	res.Took = time.Since(start)
	return res, err
}

// ranFile, in the folder of a try, names the smolvm that can end its
// machines.
const ranFile = "smolvm.ran"

// End deletes the machines that a try in dir left, one that was killed. dir
// may be another check's.
func End(ctx context.Context, dir string) {
	bin, err := os.ReadFile(filepath.Join(dir, ranFile))
	if err != nil {
		return
	}
	for _, sub := range []string{"1", "2", "3"} {
		t := &try{dir: filepath.Join(dir, sub)}
		if _, err := os.Stat(t.at("d")); err != nil {
			continue
		}
		c := t.cli(string(bin))
		ms, _ := c.List(ctx)
		for _, m := range ms {
			_ = c.Delete(ctx, m.Name)
		}
	}
}

// check is a failed check.
type check struct{ what, why string }

func (c *check) Error() string { return c.what + ": " + c.why }

func run(ctx context.Context, o Options, sub string) (Result, error) {
	t := &try{Options: o, ctx: ctx, dir: filepath.Join(o.Dir, sub)}
	err := t.setup()
	if err == nil {
		err = t.all()
	}
	if cerr := t.close(); err == nil {
		err = cerr
	}
	var c *check
	switch {
	case ctx.Err() != nil:
		return Result{}, context.Cause(ctx)
	case errors.As(err, &c):
		return Result{Failed: c.what, Why: c.why}, nil
	}
	return Result{}, err
}

type try struct {
	Options
	ctx  context.Context
	dir  string
	sm   string // the program used now
	port string // this computer's, for the machine's 8080
	made []string
	ends []func()
}

// keyPage is the page the key check asks for, with its own ETag for a key:
// 304 comes back only if the real one was put in. A file of a release never
// changes, so neither does its ETag. Nothing of the user's is sent.
const (
	keyHost = "raw.githubusercontent.com"
	keyPage = "https://" + keyHost + "/smol-machines/smolvm/v1.45.1/LICENSE"
)

func (t *try) setup() error {
	for _, d := range []string{"ws", "ro", "d"} {
		if err := os.MkdirAll(filepath.Join(t.dir, d), 0o700); err != nil {
			return err
		}
	}
	req, err := http.NewRequestWithContext(t.ctx, http.MethodHead, keyPage, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept-Encoding", "identity") // a compressed page's tag is another one
	resp, err := (&http.Client{Timeout: 20 * time.Second}).Do(req)
	if err != nil {
		return err
	}
	resp.Body.Close()
	tag := resp.Header.Get("ETag")
	if tag == "" {
		return fmt.Errorf("%s has no ETag now", req.URL.Host)
	}
	if err := errors.Join(
		os.WriteFile(t.at("key"), []byte(tag+"\n"), 0o600),
		os.WriteFile(t.at("ro/f"), []byte("read\n"), 0o644),
		os.WriteFile(t.at("ws/from-host"), []byte("host\n"), 0o644)); err != nil {
		return err
	}
	l, err := net.Listen("unix", t.at("b.sock"))
	if err != nil {
		return err
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { fmt.Fprintln(w, "answered") }), ReadHeaderTimeout: time.Minute}
	go srv.Serve(l)
	t.ends = append(t.ends, func() { srv.Close() })
	p, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	_, t.port, _ = net.SplitHostPort(p.Addr().String())
	return p.Close()
}

func (t *try) at(p string) string { return filepath.Join(t.dir, filepath.FromSlash(p)) }

// close deletes the machines, with either program, and the folder.
func (t *try) close() error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(t.ctx), stepIn)
	defer cancel()
	var left []string
	for _, name := range t.made {
		if t.cli(t.New).Delete(ctx, name) != nil && t.cli(t.Working).Delete(ctx, name) != nil {
			left = append(left, name)
		}
	}
	for _, f := range t.ends {
		f()
	}
	if len(left) > 0 {
		return &check{"a machine can be deleted", strings.Join(left, ", ") + " couldn't be"}
	}
	return os.RemoveAll(t.dir)
}

func (t *try) env() []string {
	env := slices.DeleteFunc(os.Environ(), func(kv string) bool {
		k, _, _ := strings.Cut(kv, "=")
		return strings.HasPrefix(strings.ToUpper(k), "SMOLVM_")
	})
	return append(env, "SMOLVM_DATA_DIR="+t.at("d"))
}

// cli is agentyard's own driver on one of the programs, in the try's folder.
func (t *try) cli(bin string) *smolvm.CLI {
	return &smolvm.CLI{Bin: bin, Home: t.dir, Env: t.env(), Try: stepIn}
}

// do runs f, one step, within its time; what says the check it's part of.
func (t *try) do(what string, f func(ctx context.Context) error) error {
	ctx, cancel := context.WithTimeout(t.ctx, limit)
	defer cancel()
	start := time.Now()
	err := f(ctx)
	if t.Log != nil {
		t.Log(fmt.Sprintf("%s: %s (%v)", filepath.Base(filepath.Dir(t.sm)), what, time.Since(start).Round(time.Millisecond)))
	}
	if err == nil {
		return nil
	}
	why := err.Error()
	if ctx.Err() != nil {
		why = "no end after " + limit.String()
	}
	return &check{what, why}
}

// says checks that a command in machine m prints want.
func (t *try) says(what, m, want string, o smolvm.ExecOpts, argv ...string) error {
	return t.do(what, func(ctx context.Context) error {
		out, err := t.cli(t.sm).Output(ctx, m, o, argv)
		if got := strings.Join(strings.Fields(string(out)), " "); err != nil && got == "" {
			return err
		} else if got != want {
			return fmt.Errorf("it said %q, not %q", got, want)
		}
		return nil
	})
}

func (t *try) sh(what, m, want, script string) error {
	return t.says(what, m, want, smolvm.ExecOpts{}, "sh", "-c", script)
}

func steps(fs ...func() error) error {
	for _, f := range fs {
		if err := f(); err != nil {
			return err
		}
	}
	return nil
}

func (t *try) with(bin string) func() error {
	return func() error { t.sm = bin; return nil }
}

// create makes an agent's machine, with all that agents' machines have.
func (t *try) create(m string) func() error {
	return func() error {
		t.made = append(t.made, m)
		return t.do("an agent's machine can be made", func(ctx context.Context) error {
			return t.cli(t.sm).Create(ctx, []string{"smolvm", "machine", "create", "--name", m, "--from", t.Template,
				"-u", "agent", "-w", "/workspace", "--mem", "1024", "-v", t.at("ws") + ":/workspace" + spec.AgentOwns, "-v", t.at("ro") + ":/opt/check:ro",
				"-e", "USER=agent", "--allow-host", keyHost, "-p", t.port + ":8080",
				"--mount-socket", t.at("b.sock") + ":/run/agentyard.sock", "--expose-socket", "/tmp/check.sock:" + t.at(m+".sock"),
				"--secret-file", "CHECK_KEY=" + t.at("key"), "--credential", "check=CHECK_KEY@" + keyHost, "--label", "agentyard.check=1"})
		})
	}
}

func (t *try) start(m string) func() error {
	return func() error {
		return t.do("a machine starts", func(ctx context.Context) error { return t.cli(t.sm).Start(ctx, m) })
	}
}

func (t *try) stop(m string) func() error {
	return func() error {
		return t.do("a machine stops", func(ctx context.Context) error { return t.cli(t.sm).Stop(ctx, m) })
	}
}

// write adds word to a file in m's own disk, and keeps checks that it's
// still there with all that was.
func (t *try) write(m, word string) func() error {
	return func() error {
		return t.sh("a command runs in a machine", m, "", "echo "+word+" >> /home/agent/kept && sync")
	}
}

func (t *try) kept(m, words string) func() error {
	return func() error { return t.sh("a machine keeps its files", m, words, "cat /home/agent/kept") }
}

const kickOff = `rm -f /tmp/check.sock
perl -MIO::Socket::UNIX -e '$s=IO::Socket::UNIX->new(Local=>"/tmp/check.sock",Listen=>5);alarm 20;while($c=$s->accept){print $c "in\n";close $c}' >/dev/null 2>&1 &
perl -MIO::Socket::INET -e '$s=IO::Socket::INET->new(LocalPort=>8080,Listen=>5,ReuseAddr=>1);alarm 20;while($c=$s->accept){print $c "in\n";close $c}' >/dev/null 2>&1 &
sleep 0.3`

// use is what an agent and the daemon do with a running machine.
func (t *try) use(m string) func() error {
	return func() error {
		word := fmt.Sprint(time.Now().UnixNano())
		return steps(
			func() error {
				return t.do("a running machine is listed", func(ctx context.Context) error {
					ms, err := t.cli(t.sm).List(ctx)
					if err != nil {
						return err
					}
					for _, x := range ms {
						if x.Name == m && x.Running && x.Labels["agentyard.check"] == "1" {
							return nil
						}
					}
					return fmt.Errorf("it lists %+v", ms)
				})
			},
			func() error {
				return t.sh("a command runs as the agent, in its folder", m, "agent /workspace", `echo $(id -un) $PWD`)
			},
			func() error { return t.terminal(m) },
			func() error {
				return t.sh("a machine reads the project's folder", m, "host", "cat from-host; echo "+word+" > new && mv new from-vm")
			},
			func() error {
				return t.do("a machine writes the project's folder", func(context.Context) error {
					if b, err := os.ReadFile(t.at("ws/from-vm")); err != nil || strings.TrimSpace(string(b)) != word {
						return fmt.Errorf("it wrote %q (%v), not %q", b, err, word)
					}
					return nil
				})
			},
			func() error {
				return t.sh("a read-only folder can't be written", m, "read no", "cat /opt/check/f; echo x 2>/dev/null > /opt/check/f || echo no")
			},
			func() error {
				return t.sh("a machine reaches agentyard's socket", m, "answered", "curl -s -m 9 --unix-socket /run/agentyard.sock http://a/")
			},
			func() error {
				return t.sh("a key is put in outside the machine", m, "304 200", `for k in "$CHECK_KEY" none; do curl -s -m 20 -o /dev/null -w '%{http_code}\n' -H "If-None-Match: $k" `+keyPage+`; done`)
			},
			func() error {
				b, err := os.ReadFile(t.at("key"))
				if err != nil {
					return err
				}
				return t.says("a key isn't in the machine", m, "0", smolvm.ExecOpts{User: "root"}, "sh", "-c",
					`cat /proc/[0-9]*/environ 2>/dev/null | tr '\0' '\n' | grep -cF "`+strings.Trim(strings.TrimPrefix(strings.TrimSpace(string(b)), "W/"), `"`)+`"; true`)
			},
			func() error {
				return t.sh("a machine reaches only the hosts it may", m, "000 000", `for u in https://example.org https://1.1.1.1; do curl -s -m 4 -o /dev/null -w '%{http_code}\n' $u; done`)
			},
			func() error { return t.sh("a command runs in a machine", m, "", kickOff) },
			func() error {
				return t.answers("a socket in a machine is reached from here", "unix", t.at(m+".sock"))
			},
			func() error {
				return t.answers("a port of a machine is reached from here", "tcp", "127.0.0.1:"+t.port)
			},
		)
	}
}

func (t *try) answers(what, network, addr string) error {
	return t.do(what, func(ctx context.Context) error {
		c, err := (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, network, addr)
		if err != nil {
			return err
		}
		defer c.Close()
		c.SetDeadline(time.Now().Add(5 * time.Second))
		b := make([]byte, 16)
		n, err := c.Read(b)
		if got := strings.TrimSpace(string(b[:n])); got != "in" {
			return fmt.Errorf("it said %q (%v)", got, err)
		}
		return nil
	})
}

// terminal runs a command on a terminal, as an agent's window does.
func (t *try) terminal(m string) error {
	return t.do("a command gets a terminal", func(ctx context.Context) error {
		cmd := sys.CommandContext(ctx, t.sm, "machine", "exec", "-it", "--name", m, "--", "sh", "-c", `test -t 0 && test -t 1 && echo "on $(tty)"`)
		cmd.Env, cmd.Dir = t.env(), t.dir
		out, err := OnTerminal(cmd)
		if errors.Is(err, errors.ErrUnsupported) {
			return nil
		}
		if !bytes.Contains(out, []byte("on /dev/")) {
			return fmt.Errorf("it said %q (%v)", out, err)
		}
		return nil
	})
}

// template builds one from a machine, as agentyard does, and makes a machine
// from it.
func (t *try) template() error {
	cmd := func(what string, args ...string) func() error {
		return func() error {
			return t.do(what, func(ctx context.Context) error {
				_, err := t.cli(t.sm).Command(ctx, append([]string{"smolvm"}, args...))
				return err
			})
		}
	}
	del := func(m string) func() error {
		return func() error {
			return t.do("a machine can be deleted", func(ctx context.Context) error { return t.cli(t.sm).Delete(ctx, m) })
		}
	}
	const build, from = "ck-build", "ck-from"
	t.made = append(t.made, build, from)
	return steps(
		cmd("a template can be built", "machine", "create", "--name", build, "--from", t.Template, "-u", "root", "--mem", "1024"), t.start(build),
		t.write(build, "built"), t.stop(build),
		cmd("a machine's network can be closed", "machine", "update", "--name", build, "--no-net"),
		cmd("a template can be packed", "pack", "create", "--from-vm", build, "-o", t.at("t")), t.packed, del(build),
		cmd("a machine can be made from a new template", "machine", "create", "--name", from, "--from", t.at("t.smolmachine"), "--mem", "1024"), t.start(from),
		t.kept(from, "built"),
		func() error {
			return t.sh("a template's network is closed", from, "000", "curl -s -m 4 -o /dev/null -w '%{http_code}' "+keyPage)
		},
		del(from),
	)
}

// packed gives the pack the name it has elsewhere: on Windows smolvm writes
// t.exe and t.exe.smolmachine.
func (t *try) packed() error {
	if err := os.Rename(t.at("t.exe.smolmachine"), t.at("t.smolmachine")); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

func (t *try) all() error {
	const a, b = "ck-a", "ck-b"
	return steps(
		t.with(t.Working), t.create(a), t.start(a), t.write(a, "one"),
		// The new one gets a machine that runs, as after a switch.
		t.with(t.New), t.use(a), t.write(a, "two"), t.stop(a), t.start(a), t.kept(a, "one two"), t.use(a), t.write(a, "three"), t.stop(a),
		func() error {
			return t.do("a missing machine is told from an error", func(ctx context.Context) error {
				if m, err := t.cli(t.sm).Machine(ctx, "ck-none"); err != nil || m.Exists {
					return fmt.Errorf("it said %+v (%v)", m, err)
				}
				return nil
			})
		},
		t.template,
		t.create(b), t.start(b), t.write(b, "one"), t.use(b),
		// And back: the working one gets both.
		func() error {
			if err := steps(t.with(t.Working), t.kept(b, "one"), t.stop(b), t.start(b), t.kept(b, "one"), t.use(b), t.stop(b),
				t.start(a), t.kept(a, "one two three"), t.stop(a)); err != nil {
				if c, ok := errors.AsType[*check](err); ok {
					return &check{"the smolvm before it can take over again", c.what + ": " + c.why}
				}
				return err
			}
			return nil
		},
	)
}
