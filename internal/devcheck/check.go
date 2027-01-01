// Package devcheck tries a new devcontainer CLI, or a new Node.js to run it
// on, before agents' dev containers are made with it (internal/versions): in
// a folder of its own, with this machine's Docker or Podman and one of this
// home's template images, it makes the container of an agent's own plan and
// looks at whether all that the plan asks for is so. The one that works now
// makes a container first, which the new one takes over, and gets back one
// that the new one made.
//
// The engine is the user's, and so is its version: it's only used.
package devcheck

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/driver/container"
	"github.com/guptap504/agentyard/internal/setup"
	"github.com/guptap504/agentyard/internal/smolvmcheck"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/sys"
	"github.com/guptap504/agentyard/internal/versions"
)

func init() {
	const how = "with a container made for it"
	cli := versions.Tool{Name: setup.Devcontainer, Label: "devcontainer CLI", BuiltIn: setup.DevcontainerBuiltIn(), Newest: setup.NewestDevcontainer, How: how, Sure: true, End: End}
	node := versions.Tool{Name: setup.Node, Label: "Node.js for dev containers", BuiltIn: setup.NodeBuiltIn(), Min: "22.12.0", Newest: setup.NewestNode, How: how, Sure: true}
	if runtime.GOOS == "windows" { // no dev containers yet
		cli.Newest, node.Newest = nil, nil
	}
	versions.Keep(cli)
	versions.Keep(node)
}

// Tool is a devcontainer CLI and the node that runs it.
type Tool struct{ Node, Script string }

// Options say what to try, and with what. They go to the process that tries
// it as JSON.
type Options struct {
	New     Tool `json:"new,omitzero"`
	Working Tool `json:"working"` // what agents use now
	// Engine is what setup found, and Image one of this home's template
	// images, only read.
	Engine setup.Container   `json:"engine"`
	Image  string            `json:"image"`
	Env    map[string]string `json:"env,omitempty"` // EngineEnv's
	Dir    string            `json:"-"`             // an empty folder for all of it
	Log    func(string)      `json:"-"`
}

// engineEnv are the variables by which Docker and Podman find this user's
// engine and images. A process that tries a version has none of them, and
// another home folder.
var engineEnv = []string{"HOME", "DOCKER_HOST", "DOCKER_CONTEXT", "DOCKER_CONFIG", "CONTAINER_HOST", "CONTAINER_CONNECTION",
	"XDG_RUNTIME_DIR", "XDG_DATA_HOME", "XDG_CONFIG_HOME", "DBUS_SESSION_BUS_ADDRESS"}

// EngineEnv is this process's, for Options.
func EngineEnv() map[string]string {
	env := map[string]string{}
	for _, k := range engineEnv {
		if v := os.Getenv(k); v != "" {
			env[k] = v
		}
	}
	return env
}

const (
	stepIn = time.Minute
	upIn   = 4 * time.Minute // on Linux the first one builds an image, which changes agent's uid
)

// Hold is why nothing can be tried now ("": it can): there's no engine that
// answers, or no image yet.
func Hold(ctx context.Context, engine, image string) string {
	if engine == "" {
		return "it's tried once there's a Docker or Podman here"
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if err := sys.CommandContext(ctx, engine, "info").Run(); err != nil {
		return "it's tried once " + filepath.Base(engine) + " runs"
	}
	if image == "" {
		return "it's tried once an agent's dev container has been built here"
	}
	return ""
}

// Run tries o.New. An error means that it couldn't be tried: what works now
// doesn't pass here either (the engine stopped, say). A failure counts only
// if it happens twice, with the working one passing in between.
func Run(ctx context.Context, o Options) (versions.Result, error) {
	start := time.Now()
	if err := os.WriteFile(filepath.Join(o.Dir, ranFile), []byte(o.Engine.Engine), 0o600); err != nil {
		return versions.Result{}, err
	}
	res, err := run(ctx, o, "1")
	if err == nil && res.Failed != "" {
		was := o
		was.New = o.Working
		if r, werr := run(ctx, was, "2"); werr != nil || r.Failed != "" {
			return versions.Result{}, fmt.Errorf("the check that %s fails with the one in use too: %s", res.Failed, res.Why)
		}
		res, err = run(ctx, o, "3")
	}
	res.Took = time.Since(start)
	return res, err
}

// ranFile, in the folder of a try, names the engine that has its containers.
const ranFile = "engine.ran"

// End removes the containers, and the images, that a try in dir left, one
// that was killed. dir may be another check's.
func End(ctx context.Context, dir string) {
	engine, err := os.ReadFile(filepath.Join(dir, ranFile))
	if err != nil {
		return
	}
	for _, sub := range []string{"1", "2", "3"} {
		if _, err := os.Stat(filepath.Join(dir, sub)); err == nil {
			_ = clear(ctx, string(engine), filepath.Join(dir, sub))
		}
	}
}

// clear removes the containers of the home at dir, giving back what they
// wrote, and the image the CLI made for one.
func clear(ctx context.Context, engine, dir string) error {
	c := &container.CLI{Home: home(dir), Engine: engine}
	ms, err := c.ForClean().List(ctx)
	if err != nil {
		return err
	}
	for _, m := range ms {
		if err := c.Delete(ctx, m.Name); err != nil {
			return err
		}
	}
	out, err := c.Command(ctx, []string{engine, "images", "--format", "{{.Repository}}:{{.Tag}}"})
	for tag := range strings.FieldsSeq(string(out)) {
		if strings.Contains(tag, "vsc-"+filepath.Base(workspace(dir))+"-") {
			err = errors.Join(err, c.RemoveImage(ctx, tag))
		}
	}
	return err
}

func home(dir string) string { return filepath.Join(dir, "home") }

// workspace is the project folder of a try in dir. The CLI names its image
// after it, so its name is this try's own.
func workspace(dir string) string {
	return filepath.Join(dir, "aycheck-"+spec.HomeID(home(dir))[:8])
}

// check is a failed check.
type check struct{ what, why string }

func (c *check) Error() string { return c.what + ": " + c.why }

func run(ctx context.Context, o Options, sub string) (versions.Result, error) {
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
		return versions.Result{}, context.Cause(ctx)
	case errors.As(err, &c):
		return versions.Result{Failed: c.what, Why: c.why}, nil
	}
	return versions.Result{}, err
}

type try struct {
	Options
	ctx  context.Context
	dir  string
	plan *spec.Plan
	name string // the container's
	argv []string
	c    *container.CLI
	with string // what's used now, for the log
}

const agent = "check"

// setup plans an agent's dev container, as any agent's is planned, but for
// the image, which is one that's here.
func (t *try) setup() error {
	h := home(t.dir)
	if err := os.MkdirAll(h, 0o755); err != nil { // first: its id needs it there
		return err
	}
	ws := workspace(t.dir)
	for _, d := range []string{ws, filepath.Join(h, "guest"), filepath.Join(h, "layers"), spec.ContainerTrustDir(h)} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return err
		}
	}
	text, err := json.Marshal(map[string]any{"projects": map[string]any{agent: map[string]any{
		"path": ws, "isolation": spec.IsolationContainer, "memory": 512, "cpus": 1}}})
	if err != nil {
		return err
	}
	mesh, err := config.ParseMesh("mesh.yaml", text, t.dir)
	if err != nil {
		return err
	}
	s, err := spec.Resolve(mesh, agent)
	if err != nil {
		return err
	}
	s.VMPrefix = "aycheck-" + spec.HomeID(h)[:8] + "-"
	engine := t.Engine
	engine.Node, engine.CLI = t.Working.Node, t.Working.Script
	env := container.EnvOf(&engine)
	if t.plan, err = spec.PlanSpawn(s, spec.Env{Dir: h, TZ: "UTC", UserHome: t.dir, Container: env}); err != nil {
		return err
	}
	if t.plan.Container == nil || len(t.plan.Container.Files) == 0 {
		return errors.New("an agent's plan has no devcontainer.json")
	}
	t.name = t.plan.Instance.Name
	for _, c := range t.plan.Instance.Recreate {
		if c.Argv[0] == "devcontainer" {
			t.argv = c.Argv
		}
	}
	dc, err := t.plan.ContainerConfig()
	if err != nil {
		return err
	}
	dc["image"] = t.Image
	b, err := json.Marshal(dc)
	if err != nil {
		return err
	}
	t.plan.Container.Files[0].Content = string(b)
	for _, f := range t.plan.Container.Files {
		if err := errors.Join(os.MkdirAll(filepath.Dir(f.Path), 0o755), os.WriteFile(f.Path, []byte(f.Content), 0o600)); err != nil {
			return err
		}
	}
	t.c = &container.CLI{Home: h, Engine: t.Engine.Engine}
	return errors.Join(os.MkdirAll(s.StateDir(h), 0o700), os.WriteFile(filepath.Join(ws, "from-host"), []byte("host\n"), 0o644))
}

func (t *try) close() error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(t.ctx), 2*stepIn)
	defer cancel()
	if t.c != nil {
		if err := clear(ctx, t.Engine.Engine, t.dir); err != nil {
			return &check{"a container can be removed", err.Error()}
		}
	}
	return os.RemoveAll(t.dir)
}

// do runs f, one step, within its time; what says the check it's part of.
func (t *try) do(what string, in time.Duration, f func(ctx context.Context) error) error {
	ctx, cancel := context.WithTimeout(t.ctx, in)
	defer cancel()
	start := time.Now()
	err := f(ctx)
	if t.Log != nil {
		t.Log(fmt.Sprintf("%s: %s (%v)", t.with, what, time.Since(start).Round(time.Millisecond)))
	}
	if err == nil {
		return nil
	}
	why := err.Error()
	if ctx.Err() != nil {
		why = "no end after " + in.String()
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

func (t *try) use(name string, tool Tool) func() error {
	return func() error { t.with = name; t.c.Use(tool.Node, tool.Script); return nil }
}

// make has the CLI make the agent's container, in place of any it had.
func (t *try) make() error {
	return steps(t.remove, func() error {
		return t.do("an agent's container can be made", upIn, func(ctx context.Context) error { return t.c.Create(ctx, t.argv) })
	}, t.start)
}

// takeOver has the CLI bring up a container that's there: it's the same one
// afterwards.
func (t *try) takeOver() error {
	return t.do("it takes over a container that the other one made", upIn, func(ctx context.Context) error {
		id := func() string {
			out, _ := t.engine(ctx, "inspect", "--type", "container", "--format", "{{.Id}}", t.name)
			return strings.TrimSpace(string(out))
		}
		was := id()
		if err := t.c.Create(ctx, t.argv); err != nil {
			return err
		}
		if is := id(); was == "" || is != was {
			return fmt.Errorf("it was %.12s, and is %.12s", was, is)
		}
		return nil
	})
}

func (t *try) engine(ctx context.Context, args ...string) ([]byte, error) {
	return t.c.Command(ctx, append([]string{t.Engine.Engine}, args...))
}

func (t *try) start() error {
	return t.do("a container starts", stepIn, func(ctx context.Context) error { _, err := t.c.StartAlone(ctx, t.name); return err })
}

func (t *try) stop() error {
	return t.do("a container stops", stepIn, func(ctx context.Context) error { return t.c.Stop(ctx, t.name) })
}

func (t *try) remove() error {
	return t.do("a container can be removed", stepIn, func(ctx context.Context) error { return t.c.Delete(ctx, t.name) })
}

func (t *try) sh(ctx context.Context, script string) (string, error) {
	out, err := t.engine(ctx, "exec", "-u", "agent", t.name, "sh", "-c", script)
	return strings.TrimSpace(string(out)), err
}

// keepScript and keptScript write and read a file on the container's own
// disk.
const (
	keepScript = "echo kept >> $HOME/check-kept"
	keptScript = "cat $HOME/check-kept"
)

func (t *try) keep() error {
	return t.do("a command runs in a container", stepIn, func(ctx context.Context) error { _, err := t.sh(ctx, keepScript); return err })
}

func (t *try) kept() error {
	return t.do("a container keeps its files", stepIn, func(ctx context.Context) error {
		if out, err := t.sh(ctx, keptScript); err != nil || out != "kept" {
			return fmt.Errorf("it said %q (%v)", out, err)
		}
		return nil
	})
}

// lookScript says how a container is from the inside, a line a fact.
const lookScript = `echo user=$(id -un)
echo dir=$PWD
echo host=$(cat /workspace/from-host)
echo net=$(ls /sys/class/net)
echo caps=$(sed -n 's/^CapBnd:[^0-9a-f]*0*//p' /proc/self/status)
echo privs=$(sed -n 's/^NoNewPrivs:[^0-9]*//p' /proc/self/status)
echo env=$AGENTYARD_AGENT $HTTPS_PROXY
echo x 2>/dev/null > ` + spec.ContainerTrust + `/x && echo ro=no || echo ro=yes
echo in > /state/from-box && echo state=yes
rm -f /workspace/from-box; echo in > /workspace/from-box
true`

// look looks at a running container, from here and from the inside.
func (t *try) look() error {
	said := map[string]string{}
	facts := []struct{ what, key, want string }{
		{"a command runs as the agent", "user", "agent"},
		{"a command starts in the project's folder", "dir", "/workspace"},
		{"a container reads the project's folder", "host", "host"},
		{"a container has no network of its own", "net", "lo"},
		{"a container has no capabilities", "caps", ""},
		{"a container can't gain privileges", "privs", "1"},
		{"a container has its environment", "env", agent + " " + fmt.Sprintf("http://127.0.0.1:%d", spec.ContainerProxyPort)},
		{"a read-only folder can't be written", "ro", "yes"},
		{"a container writes the agent's state folder", "state", "yes"},
	}
	return steps(
		func() error {
			return t.do("a running container is listed, with its labels and folders", stepIn, func(ctx context.Context) error {
				m, err := t.c.Machine(ctx, t.name)
				if err != nil {
					return err
				}
				if !m.Exists || !m.Running {
					return fmt.Errorf("it's %+v", m)
				}
				for k, v := range t.plan.Instance.Labels {
					if m.Labels[k] != v {
						return fmt.Errorf("its label %s is %q, not %q", k, m.Labels[k], v)
					}
				}
				at := map[string]bool{}
				for _, mt := range m.Mounts {
					at[mt.Guest] = true
				}
				for _, mt := range t.plan.Container.Mounts {
					if p := strings.Split(strings.TrimSuffix(mt, ":ro"), ":"); !at[p[len(p)-1]] {
						return fmt.Errorf("%s isn't mounted", p[len(p)-1])
					}
				}
				return nil
			})
		},
		func() error {
			return t.do("a command runs in a container", stepIn, func(ctx context.Context) error {
				out, err := t.sh(ctx, lookScript)
				for l := range strings.Lines(out) {
					if k, v, ok := strings.Cut(strings.TrimSpace(l), "="); ok {
						said[k] = v
					}
				}
				return err
			})
		},
		func() error {
			for _, f := range facts {
				if got, ok := said[f.key]; !ok || got != f.want {
					return &check{f.what, fmt.Sprintf("it said %q, not %q", got, f.want)}
				}
			}
			return nil
		},
		func() error {
			return t.do("a container writes the project's folder, as you", stepIn, func(context.Context) error {
				p := filepath.Join(workspace(t.dir), "from-box")
				if b, err := os.ReadFile(p); err != nil || strings.TrimSpace(string(b)) != "in" {
					return fmt.Errorf("it wrote %q (%v)", b, err)
				}
				// Under rootless Docker it's the agent's until it stops.
				if uid, ok := ownerOf(p); ok && runtime.GOOS == "linux" && t.plan.Container.Shared == nil && uid != os.Getuid() {
					return fmt.Errorf("its file is uid %d's, not %d's", uid, os.Getuid())
				}
				return nil
			})
		},
		func() error {
			return t.do("a command gets a terminal", stepIn, func(ctx context.Context) error {
				out, err := smolvmcheck.OnTerminal(sys.CommandContext(ctx, t.Engine.Engine, "exec", "-it", "-u", "agent", t.name,
					"sh", "-c", `test -t 0 && test -t 1 && echo "on $(tty)"`))
				if errors.Is(err, errors.ErrUnsupported) {
					return nil
				}
				if !bytes.Contains(out, []byte("on /dev/")) {
					return fmt.Errorf("it said %q (%v)", out, err)
				}
				return nil
			})
		},
		func() error {
			return t.do("a container's relay can be reached", stepIn, func(ctx context.Context) error {
				cmd := sys.CommandContext(ctx, t.Engine.Engine, "exec", "-i", "-u", "root", t.name, "cat")
				cmd.Stdin = strings.NewReader("in\n")
				if out, err := cmd.Output(); err != nil || string(out) != "in\n" {
					return fmt.Errorf("it said %q (%v)", out, err)
				}
				return nil
			})
		},
	)
}

func (t *try) all() error {
	return steps(
		t.use("working", t.Working), t.make, t.keep,
		// The new one gets a container that's there, as after a switch.
		t.use("new", t.New), t.takeOver, t.kept, t.look, t.stop, t.start, t.kept,
		t.make, t.look, t.keep, t.stop, t.start, t.kept, t.look,
		// And back.
		t.use("working", t.Working), func() error {
			err := steps(t.takeOver, t.kept, t.look, t.stop)
			if c, ok := errors.AsType[*check](err); ok {
				return &check{"the one before it can take over again", c.what + ": " + c.why}
			}
			return err
		},
	)
}
