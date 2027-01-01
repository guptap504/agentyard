// Package gvisorcheck tries a new gVisor on this machine before agents use
// it: everything agentyard does with one, in sandboxes made for it in a
// folder of their own, from one of this home's templates (only read). While
// a sandbox of the gVisor that works now runs beside it, the new one builds,
// runs an agent's sandbox twice and the coding agents this home has; then
// the working one goes on with what's in that sandbox's folders.
//
// A sandbox keeps the gVisor that started it (spec.GVisorEnv.BinOf), so
// versions needn't understand each other's.
package gvisorcheck

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/disk"
	"github.com/guptap504/agentyard/internal/driver/gvisor"
	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/sys"
	"github.com/guptap504/agentyard/internal/versions"
)

// Options say what to try.
type Options struct {
	New, Working string // the runscs: the one to try, and the one agents use
	Rootfs       string // a template of this home (templates/x.rootfs), only read
	Dir          string // an empty folder for all of it
	Log          func(string)
}

const (
	room   = 2 * disk.GB
	memory = 700 << 20
	stepIn = time.Minute // for one step: the slowest takes 3 seconds
)

// Hold is why nothing can be tried now ("": it can). rootfs is the template
// to try with, dir where the try's folder goes.
func Hold(rootfs, dir string) string {
	if rootfs == "" {
		return "it's tried once an agent's sandbox has been built here"
	}
	if free, err := disk.Free(dir); err == nil && free < room {
		return fmt.Sprintf("trying it needs %s of free disk space, and there's %s", disk.Human(room), disk.Human(free))
	}
	if m, ok := sys.MemoryNow(); ok && m.Free < memory {
		return "this machine is short of memory"
	}
	return ""
}

// ranFile, in the folder of a try, names the runsc that can end its
// sandboxes.
const ranFile = "gvisor.ran"

// Run tries o.New. An error means that it couldn't be tried: the gVisor that
// works now doesn't pass here either. A failure counts only if it happens
// twice, with the working one passing in between.
func Run(ctx context.Context, o Options) (versions.Result, error) {
	harness.Use(spec.GVisorTool, "") // the runscs are o's
	start := time.Now()
	if err := os.WriteFile(filepath.Join(o.Dir, ranFile), []byte(o.Working), 0o600); err != nil {
		return versions.Result{}, err
	}
	res, err := run(ctx, o, "1")
	if err == nil && res.Failed != "" {
		was := o
		was.New = o.Working
		if r, werr := run(ctx, was, "2"); werr != nil || r.Failed != "" {
			return versions.Result{}, fmt.Errorf("the check that %s fails with the gVisor in use too: %s", res.Failed, res.Why)
		}
		res, err = run(ctx, o, "3")
	}
	res.Took = time.Since(start)
	return res, err
}

// End ends the sandboxes that a try in dir left, one that was killed. dir
// may be another check's.
func End(ctx context.Context, dir string) {
	bin, err := os.ReadFile(filepath.Join(dir, ranFile))
	if err != nil {
		return
	}
	for _, sub := range []string{"1", "2", "3"} {
		end(ctx, string(bin), filepath.Join(dir, sub))
	}
}

// end ends every sandbox of a pass's folder with runsc, whichever started
// it, and returns their names.
func end(ctx context.Context, runsc, home string) []string {
	g := envOf(runsc, home)
	if _, err := os.Stat(g.Root); err != nil {
		return nil
	}
	global := spec.RunscGlobal(g, "")
	out, _ := sys.CommandContext(ctx, global[0], append(global[1:], "list", "--quiet")...).Output()
	left := strings.Fields(string(out))
	for _, id := range left {
		_ = sys.CommandContext(ctx, global[0], append(global[1:], "delete", "--force", id)...).Run()
	}
	return left
}

func envOf(runsc, home string) *spec.GVisorEnv {
	return &spec.GVisorEnv{Runsc: runsc, Root: filepath.Join(home, "runtime", "gvisor", "state"), Arch: runtime.GOARCH}
}

// check is a failed check.
type check struct{ what, why string }

func (c *check) Error() string { return c.what + ": " + c.why }

func run(ctx context.Context, o Options, sub string) (versions.Result, error) {
	ctx, cancel := context.WithCancel(ctx) // the relays end with it
	defer cancel()
	t := &try{Options: o, ctx: ctx, dir: filepath.Join(o.Dir, sub), clis: map[string]*gvisor.CLI{}}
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
		return versions.Result{}, context.Cause(ctx)
	case errors.As(err, &c):
		return versions.Result{Failed: c.what, Why: c.why}, nil
	}
	return versions.Result{}, err
}

type try struct {
	Options
	ctx  context.Context
	dir  string // a home of its own
	url  string // a page of this computer's
	clis map[string]*gvisor.CLI
	made []string
	ends []func()
}

func (t *try) at(p string) string { return filepath.Join(t.dir, filepath.FromSlash(p)) }

// home is the agentyard home the template is in.
func (t *try) home() string { return filepath.Dir(filepath.Dir(t.Rootfs)) }

// built is where a build would be in the template, if the sandbox wrote
// through to it. Agents use the template: it's removed.
func (t *try) built() string { return filepath.Join(t.Rootfs, "opt", "agentyard-check") }

func (t *try) setup() error {
	if err := os.RemoveAll(t.built()); err != nil {
		return err
	}
	for _, d := range []string{"ws", "state", "ro", "build", "out", "runtime/gvisor/state"} {
		if err := os.MkdirAll(t.at(d), 0o700); err != nil {
			return err
		}
	}
	if err := errors.Join(
		os.WriteFile(t.at("ro/f"), []byte("read\n"), 0o644),
		os.WriteFile(t.at("build/init.sh"), []byte(buildScript), 0o644),
		os.WriteFile(t.at("ws/from-host"), []byte("host\n"), 0o644)); err != nil {
		return err
	}
	answer := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { fmt.Fprintln(w, "answered") })
	for _, a := range [][2]string{{"unix", t.at("b.sock")}, {"tcp", "127.0.0.1:0"}} {
		l, err := net.Listen(a[0], a[1])
		if err != nil {
			return err
		}
		if a[0] == "tcp" {
			t.url = "http://" + l.Addr().String() + "/"
		}
		srv := &http.Server{Handler: answer, ReadHeaderTimeout: time.Minute}
		go srv.Serve(l)
		t.ends = append(t.ends, func() { srv.Close() })
	}
	return nil
}

// close ends the sandboxes, and removes the folder.
func (t *try) close() error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(t.ctx), stepIn)
	defer cancel()
	for _, name := range t.made {
		_ = t.cli(t.Working).Delete(ctx, name) // the relay too
	}
	left := end(ctx, t.Working, t.dir)
	for _, f := range t.ends {
		f()
	}
	err := errors.Join(os.RemoveAll(t.dir), os.RemoveAll(t.built()))
	if len(left) > 0 {
		return &check{"a sandbox can be ended", strings.Join(left, ", ") + " still ran"}
	}
	return err
}

// cli is agentyard's own driver with one of the runscs, in the try's folder.
func (t *try) cli(runsc string) *gvisor.CLI {
	if t.clis[runsc] == nil {
		t.clis[runsc] = &gvisor.CLI{Home: t.dir, Env: envOf(runsc, t.dir), Ctx: t.ctx}
	}
	return t.clis[runsc]
}

// do runs f, one step, within its time; what says the check it's part of.
func (t *try) do(what string, f func(ctx context.Context) error) error {
	ctx, cancel := context.WithTimeout(t.ctx, stepIn)
	defer cancel()
	start := time.Now()
	err := f(ctx)
	if t.Log != nil {
		t.Log(fmt.Sprintf("%s (%v)", what, time.Since(start).Round(time.Millisecond)))
	}
	if err == nil {
		return nil
	}
	why := err.Error()
	if ctx.Err() != nil {
		why = "no end after " + stepIn.String()
	}
	return &check{what, why}
}

func steps(fs ...func() error) error {
	for _, f := range fs {
		if err := f(); err != nil {
			return err
		}
	}
	return nil
}

// exec is a command in sandbox name, as the driver and an agent's window run
// one.
func (t *try) exec(ctx context.Context, runsc, name string, argv ...string) ([]byte, error) {
	g := spec.RunscGlobal(t.cli(runsc).Env, name)
	cmd := sys.CommandContext(ctx, g[0], append(append(g[1:], "exec", "--cwd", "/workspace", name), argv...)...)
	var errb bytes.Buffer
	cmd.Stderr = &errb
	out, err := cmd.Output()
	if err != nil && errb.Len() > 0 {
		err = fmt.Errorf("%w: %.300s", err, strings.TrimSpace(errb.String()))
	}
	return out, err
}

// says checks what a script in sandbox name prints.
func (t *try) says(what, runsc, name, want, script string) error {
	return t.do(what, func(ctx context.Context) error {
		out, err := t.exec(ctx, runsc, name, "sh", "-c", script)
		if got := strings.Join(strings.Fields(string(out)), " "); err != nil && got == "" {
			return err
		} else if got != want {
			return fmt.Errorf("it said %.300q, not %q (%v)", got, want, err)
		}
		return nil
	})
}

// create makes an agent's sandbox, with all that agents' have.
func (t *try) create(name string) func() error {
	return func() error {
		t.made = append(t.made, name)
		return t.do("an agent's sandbox can be made", func(ctx context.Context) error {
			dir := spec.GVisorDir(t.dir, name)
			cfg, err := spec.Bundle{Rootfs: t.Rootfs, Args: []string{"sleep", "infinity"}, Cwd: "/workspace", Hostname: name,
				Env: map[string]string{"PATH": "/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin", "HOME": "/root", "IS_SANDBOX": "1"},
				Binds: [][3]string{{t.at("ws"), "/workspace", ""}, {t.at("state"), "/state", ""}, {filepath.Join(t.home(), "guest"), spec.GuestMount, "ro"},
					{filepath.Join(t.home(), "layers"), "/opt/layers", "ro"}, {t.at("ro"), "/opt/check", "ro"}},
				Annotations: map[string]string{"agentyard.check": "1"}}.JSON()
			if err != nil {
				return err
			}
			relay, err := json.Marshal(spec.Relay{Container: name, Socket: t.at("b.sock"), Ports: []config.Port{}, ProxyPort: spec.ContainerProxyPort})
			if err != nil {
				return err
			}
			if err := errors.Join(os.MkdirAll(dir, 0o700), os.MkdirAll(filepath.Join(t.home(), "layers"), 0o755),
				os.WriteFile(filepath.Join(dir, "config.json"), []byte(cfg), 0o600), os.WriteFile(filepath.Join(dir, "relay.json"), relay, 0o600)); err != nil {
				return err
			}
			return t.cli(t.New).Create(ctx, []string{"gvisor", "create", dir})
		})
	}
}

func (t *try) start(runsc, name string) func() error {
	return func() error {
		return t.do("a sandbox starts", func(ctx context.Context) error {
			if err := t.cli(runsc).Start(ctx, name); err != nil {
				return err
			}
			if got := t.cli(runsc).Env.BinOf(name); filepath.Dir(got) != filepath.Dir(real(runsc)) {
				return fmt.Errorf("it runs under %s", got)
			}
			return nil
		})
	}
}

func real(p string) string {
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	return p
}

func (t *try) stop(runsc, name string) func() error {
	return func() error {
		return t.do("a sandbox stops", func(ctx context.Context) error {
			if err := t.cli(runsc).Stop(ctx, name); err != nil {
				return err
			}
			if m, err := t.cli(runsc).Machine(ctx, name); err != nil {
				return err
			} else if m.Running {
				return errors.New("it still runs after that")
			}
			return nil
		})
	}
}

// write adds word to a file in each of name's folders, and kept checks that
// it's still there with all that was.
func (t *try) write(runsc, name, word string) func() error {
	return func() error {
		return t.says("a command runs in a sandbox", runsc, name, "", "for d in /workspace /state; do echo "+word+" >> $d/kept; done; sync")
	}
}

func (t *try) kept(runsc, name, words string) func() error {
	return func() error {
		return t.says("a sandbox's folders keep their files", runsc, name, words+" "+words, "cat /workspace/kept /state/kept")
	}
}

// has is a script that prints want where the template lacks a program.
func has(program, want, script string) string {
	return "command -v " + program + " >/dev/null || { echo " + want + "; exit; }; " + script
}

// buildScript is what a template's build and a tool layer's fill do: files
// of other users, on the overlay, with this computer's network.
const buildScript = `set -e
mkdir -p /opt/agentyard-check && echo built > /opt/agentyard-check/f && chown 1234:1234 /opt/agentyard-check/f && ln -s f /opt/agentyard-check/l
cp -a --no-preserve=ownership /opt/agentyard-check /out/
! echo x 2>/dev/null > /agentyard-build/init.sh
stat -c %u /opt/agentyard-check/f
`

func (t *try) build() error {
	return t.do("a template can be built", func(ctx context.Context) error {
		page := has("curl", "answered", "curl -sf -m 9 "+t.url)
		out, err := t.cli(t.New).Command(ctx, []string{"gvisor", "run", "--net", "host", "-v", t.at("build") + ":/agentyard-build:ro", "-v", t.at("out") + ":/out",
			t.Rootfs, "--", "sh", "-c", "sh /agentyard-build/init.sh && (" + page + ")"})
		if err != nil {
			return err
		}
		if _, err := os.Lstat(t.built()); err == nil {
			return errors.New("it wrote into the template it was built from")
		}
		if got := strings.Join(strings.Fields(string(out)), " "); got != "1234 answered" {
			return fmt.Errorf("it said %.300q", got)
		}
		if b, err := os.ReadFile(t.at("out/agentyard-check/l")); err != nil || string(b) != "built\n" {
			return fmt.Errorf("it left %q (%v)", b, err)
		}
		return nil
	})
}

const listener = `perl -MIO::Socket::INET -e '$s=IO::Socket::INET->new(LocalAddr=>"127.0.0.1",LocalPort=>8080,Listen=>5,ReuseAddr=>1);alarm 20;while($c=$s->accept){print $c "in\n";close $c}' >/dev/null 2>&1 &
sleep 0.3; echo on`

// use is what an agent and the daemon do with a running sandbox.
func (t *try) use(m string) func() error {
	return func() error {
		word := fmt.Sprint(time.Now().UnixNano())
		says := func(what, want, script string) func() error {
			return func() error { return t.says(what, t.New, m, want, script) }
		}
		return steps(
			func() error {
				return t.do("a running sandbox is listed", func(ctx context.Context) error {
					ms, err := t.cli(t.New).List(ctx)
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
			says("a command runs in the project's folder", "0 /workspace 1", "echo $(id -u) $PWD $IS_SANDBOX"),
			func() error { return t.terminal(m) },
			says("a sandbox reads and writes the project's folder", "host", "cat from-host; echo "+word+" > new && mv new from-sandbox && chmod 600 from-sandbox"),
			func() error {
				return t.do("a sandbox reads and writes the project's folder", func(context.Context) error {
					if b, err := os.ReadFile(t.at("ws/from-sandbox")); err != nil || strings.TrimSpace(string(b)) != word {
						return fmt.Errorf("it wrote %q (%v), not %q", b, err, word)
					}
					return os.WriteFile(t.at("ws/from-host-later"), []byte(word), 0o644)
				})
			},
			says("a sandbox sees what changes in the project's folder", word, "cat from-host-later"),
			says("git works in the project's folder", "ok", has("git", "ok", `rm -rf g; git init -q g && cd g && git config user.email a@b.c && git config user.name a && for i in 1 2 3; do seq 9999 > f$i; git add -A; git commit -qm $i || exit; done; git fsck --strict >/dev/null 2>&1 && git status --porcelain && echo ok`)),
			says("a read-only folder can't be written", "read no", "cat /opt/check/f; echo x 2>/dev/null > /opt/check/f || echo no"),
			says("what a command prints comes whole", "3000000", "head -c 3000000 /dev/zero | cat | wc -c"),
			func() error {
				return t.do("what a command prints comes whole", func(ctx context.Context) error {
					out, err := t.exec(ctx, t.New, m, "head", "-c", "3000000", "/dev/zero")
					if len(out) != 3000000 {
						return fmt.Errorf("%d bytes of 3000000 (%v)", len(out), err)
					}
					return nil
				})
			},
			says("a sandbox reaches agentyard's socket", "answered", has("curl", "answered", "curl -s -m 9 --unix-socket /run/agentyard.sock http://a/")),
			says("a sandbox has no network of its own", "no", has("curl", "no", "for u in "+t.url+" https://1.1.1.1; do curl -s -m 4 -o /dev/null $u && echo $u; done; echo no")),
			func() error { return t.port(m) },
			func() error { return t.agents(m) },
		)
	}
}

func (t *try) port(m string) error {
	return t.do("a port of a sandbox is reached from here", func(ctx context.Context) error {
		if out, _ := t.exec(ctx, t.New, m, "sh", "-c", has("perl", "none", listener)); strings.TrimSpace(string(out)) != "on" {
			return nil // the template has nothing to listen with
		}
		c, err := t.cli(t.New).DialPort(ctx, m, 8080)
		if err != nil {
			return err
		}
		defer c.Close()
		_ = c.SetDeadline(time.Now().Add(5 * time.Second))
		b := make([]byte, 16)
		n, err := c.Read(b)
		if got := strings.TrimSpace(string(b[:n])); got != "in" {
			return fmt.Errorf("it said %q (%v)", got, err)
		}
		return nil
	})
}

// agents runs the coding agents this home has: each says its version.
func (t *try) agents(m string) error {
	for _, a := range harness.All() {
		in := a.Info()
		found, _ := filepath.Glob(filepath.Join(t.home(), "layers", in.Name+"-"+harness.VersionOf(a)+"-*", "bin", in.Binary))
		if len(found) == 0 {
			continue
		}
		rel, err := filepath.Rel(filepath.Join(t.home(), "layers"), found[0])
		if err != nil {
			return err
		}
		if err := t.do(in.Label+" runs in a sandbox", func(ctx context.Context) error {
			out, err := t.exec(ctx, t.New, m, "env", "HOME=/state", "/opt/layers/"+filepath.ToSlash(rel), "--version")
			if err != nil || !bytes.ContainsAny(out, "0123456789") {
				return fmt.Errorf("it said %.300q (%v)", out, err)
			}
			return nil
		}); err != nil {
			return err
		}
	}
	return nil
}

// terminal runs a command on a terminal, as an agent's window does: its
// size, what's typed, and Ctrl+C.
func (t *try) terminal(m string) error {
	return t.do("a command gets a terminal", func(ctx context.Context) error {
		g := spec.RunscGlobal(t.cli(t.New).Env, m)
		cmd := sys.CommandContext(ctx, g[0], append(g[1:], "exec", "--cwd", "/workspace", m, "sh", "-c",
			`test -t 0 && test -t 1 && echo "on $(tty) $(stty size)"; read x; echo "got $x"; trap 'echo stopped; exit 0' INT; while :; do sleep 0.1; done`)...)
		return onTerminal(cmd, 33, 97, []string{"on /dev/", "33 97"}, [][2]string{{"hello\r", "got hello"}, {"\x03", "stopped"}})
	})
}

func (t *try) all() error {
	// A name is one sandbox's on the whole machine, whatever its folder.
	id := filepath.Base(t.Options.Dir) + "-" + filepath.Base(t.dir)
	beside, a := id+"-beside", id+"-a"
	return steps(
		t.create(beside), t.start(t.Working, beside),
		t.build,
		t.create(a), t.start(t.New, a), t.write(t.New, a, "one"), t.use(a), t.stop(t.New, a),
		t.start(t.New, a), t.kept(t.New, a, "one"), t.use(a), t.write(t.New, a, "two"),
		// The daemon, with the new one in use, still has the other's sandbox.
		func() error {
			return t.says("a sandbox of the gVisor before it goes on", t.New, beside, "on", "echo on")
		},
		t.stop(t.New, beside), t.stop(t.New, a),
		// And back: the working one gets the folders.
		func() error {
			if err := steps(t.start(t.Working, a), t.kept(t.Working, a, "one two"), t.stop(t.Working, a)); err != nil {
				if c, ok := errors.AsType[*check](err); ok {
					return &check{"the gVisor before it can take over again", c.what + ": " + c.why}
				}
				return err
			}
			return nil
		},
	)
}
