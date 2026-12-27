//go:build !windows

package devcheck

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"text/template"
	"time"

	"golang.org/x/term"
)

// A stand-in for Docker, which is this test's program: it keeps containers
// as files, as `docker run` was asked for them, and answers what runs in one
// from that. The real devcontainer CLI works with it (TestITCheck), so what
// is tested is what the CLI asks of the engine; that an engine does what
// it's asked isn't.

const (
	engineDirEnv = "AGENTYARD_TEST_ENGINE" // the stand-in's folder: this process is an engine
	cliEnv       = "AGENTYARD_TEST_CLI"    // the engine's folder: this process is a CLI
)

type mount struct {
	Type, Source, Destination string
	RW                        bool
}

type box struct {
	ID, Name, Created string `json:",omitempty"`
	State             struct {
		Status, StartedAt, FinishedAt string
		Running                       bool
	}
	Config struct {
		Image, User, WorkingDir string
		Env                     []string
		Labels                  map[string]string
	}
	Mounts          []mount
	NetworkSettings struct{ Ports map[string]any }
	HostConfig      struct {
		NetworkMode          string
		CapDrop, SecurityOpt []string
	}
	Kept string // the file on its own disk
}

func engineDir() string { return os.Getenv(engineDirEnv) }

func (b *box) save() error {
	text, err := json.Marshal(b)
	if err != nil {
		return err
	}
	f := filepath.Join(engineDir(), b.ID)
	return errors.Join(os.WriteFile(f+".new", text, 0o600), os.Rename(f+".new", f+".box"))
}

func boxes() (out []*box) {
	fs, _ := filepath.Glob(filepath.Join(engineDir(), "*.box"))
	for _, f := range fs {
		b := &box{}
		if text, err := os.ReadFile(f); err == nil && json.Unmarshal(text, b) == nil {
			out = append(out, b)
		}
	}
	return out
}

func find(name string) *box {
	for _, b := range boxes() {
		if b.Name == "/"+name || name != "" && strings.HasPrefix(b.ID, name) {
			return b
		}
	}
	return nil
}

func show(format string, v any) error {
	t, err := template.New("").Funcs(template.FuncMap{"json": func(v any) string { b, _ := json.Marshal(v); return string(b) }}).Parse(format)
	if err != nil {
		return err
	}
	if err := t.Execute(os.Stdout, v); err != nil {
		return err
	}
	fmt.Println()
	return nil
}

// flags are args' (with, for "-e K=V" and "--name=x": those that take a
// value), and what comes after them.
func flags(args []string, with ...string) (fl map[string][]string, rest []string) {
	fl = map[string][]string{}
	for i := 0; i < len(args); i++ {
		a := args[i]
		if !strings.HasPrefix(a, "-") {
			return fl, args[i:]
		}
		k, v, ok := strings.Cut(a, "=")
		if !ok && slices.Contains(with, k) && i+1 < len(args) {
			i++
			v = args[i]
		}
		fl[k] = append(fl[k], v)
	}
	return fl, nil
}

func now() string { return time.Now().UTC().Format(time.RFC3339Nano) }

func (b *box) start() error {
	b.State.Running, b.State.Status, b.State.StartedAt = true, "running", now()
	return errors.Join(b.save(), os.WriteFile(filepath.Join(engineDir(), "started"), []byte(b.ID), 0o600))
}

func engine(args []string) error {
	if len(args) == 0 {
		return errors.New("no command")
	}
	if _, err := os.Stat(filepath.Join(engineDir(), "down")); err == nil {
		return errors.New("Cannot connect to the Docker daemon")
	}
	switch args[0] {
	case "-v", "version", "info":
		fmt.Println("29.0.0")
		return nil
	case "buildx":
		fmt.Println("github.com/docker/buildx v0.29.0 0")
		return nil
	case "events": // until the next start
		_ = os.Remove(filepath.Join(engineDir(), "started"))
		_ = os.WriteFile(filepath.Join(engineDir(), "listens"), nil, 0o600)
		for range 500 {
			if id, err := os.ReadFile(filepath.Join(engineDir(), "started")); err == nil && len(id) > 0 {
				fmt.Printf(`{"status":"start","id":%q,"Type":"container","Action":"start"}`+"\n", id)
				time.Sleep(200 * time.Millisecond)
				return nil
			}
			time.Sleep(20 * time.Millisecond)
		}
		return errors.New("nothing started")
	case "ps":
		fl, _ := flags(args[1:], "--filter", "--format")
		for _, b := range boxes() {
			ok := b.State.Running || fl["-a"] != nil
			for _, f := range fl["--filter"] {
				k, v, has := strings.Cut(strings.TrimPrefix(f, "label="), "=")
				got, there := b.Config.Labels[k]
				ok = ok && there && (!has || got == v)
			}
			switch {
			case !ok:
			case fl["-q"] != nil:
				fmt.Println(b.ID)
			default:
				fmt.Println(strings.TrimPrefix(b.Name, "/"))
			}
		}
		return nil
	case "inspect", "image":
		image := args[0] == "image"
		if image {
			args = args[1:]
		}
		fl, names := flags(args[1:], "--type", "--format")
		var found []any
		for _, n := range names {
			if image || slices.Contains(fl["--type"], "image") {
				img := map[string]any{"Id": "sha256:1", "Architecture": "arm64", "Os": "linux", "Config": map[string]any{
					"User": "agent", "Env": []string{"PATH=/usr/bin:/bin"}, "Labels": map[string]string{}, "Cmd": []string{"sh"}}}
				found = append(found, img)
			} else if b := find(n); b != nil {
				var v map[string]any
				text, _ := json.Marshal(b)
				_ = json.Unmarshal(text, &v)
				v["Id"] = b.ID
				found = append(found, v)
			} else {
				return fmt.Errorf("Error response from daemon: No such container: %s", n)
			}
		}
		if f := fl["--format"]; f != nil {
			for _, v := range found {
				if err := show(f[0], v); err != nil {
					return err
				}
			}
			return nil
		}
		return json.NewEncoder(os.Stdout).Encode(found)
	case "images":
		b, _ := os.ReadFile(filepath.Join(engineDir(), "images"))
		os.Stdout.Write(b)
		return nil
	case "rmi":
		b, _ := os.ReadFile(filepath.Join(engineDir(), "images"))
		return os.WriteFile(filepath.Join(engineDir(), "images"), []byte(strings.ReplaceAll(string(b), args[1]+"\n", "")), 0o600)
	case "build": // agent's uid changed, on Linux
		fl, _ := flags(args[1:], "-t", "-f", "--build-arg", "--platform", "--label")
		f, err := os.OpenFile(filepath.Join(engineDir(), "images"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
		if err != nil {
			return err
		}
		defer f.Close()
		_, err = fmt.Fprintln(f, fl["-t"][0]+":latest")
		return err
	case "run":
		return runBox(args[1:])
	case "start", "stop", "rm":
		_, names := flags(args[1:], "-t")
		b := find(names[0])
		if b == nil {
			return fmt.Errorf("Error response from daemon: No such container: %s", names[0])
		}
		switch args[0] {
		case "start":
			if b.State.Running {
				return nil
			}
			return b.start()
		case "stop":
			b.State.Running, b.State.Status, b.State.FinishedAt = false, "exited", now()
			return b.save()
		}
		return os.Remove(filepath.Join(engineDir(), b.ID+".box"))
	case "exec":
		return execIn(args[1:])
	}
	return fmt.Errorf("the stand-in has no %q", args[0])
}

func runBox(args []string) error {
	for range 200 { // until the CLI hears of it
		if _, err := os.Stat(filepath.Join(engineDir(), "listens")); err == nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	fl, rest := flags(args, "-a", "--mount", "-l", "--label", "-u", "--name", "--hostname", "--network", "--cap-drop", "--security-opt",
		"-e", "-w", "--cpus", "--memory", "--entrypoint")
	b := &box{ID: fmt.Sprintf("%016x", time.Now().UnixNano()), Name: "/" + fl["--name"][0], Created: now()}
	if find(fl["--name"][0]) != nil {
		return errors.New("Conflict. The container name is already in use")
	}
	b.Config.Labels, b.NetworkSettings.Ports = map[string]string{}, map[string]any{}
	for _, l := range append(fl["-l"], fl["--label"]...) {
		k, v, _ := strings.Cut(l, "=")
		b.Config.Labels[k] = v
	}
	for _, m := range fl["--mount"] {
		mt := mount{Type: "bind", RW: true}
		for f := range strings.SplitSeq(m, ",") {
			switch k, v, _ := strings.Cut(f, "="); k {
			case "source", "src":
				mt.Source = v
			case "target", "dst", "destination":
				mt.Destination = v
			case "readonly", "ro":
				mt.RW = v == "false"
			}
		}
		if _, err := os.Stat(mt.Source); err != nil {
			return err
		}
		b.Mounts = append(b.Mounts, mt)
	}
	if u := fl["-u"]; u != nil {
		b.Config.User = u[len(u)-1]
	}
	b.Config.Env = append([]string{"PATH=/usr/bin:/bin"}, fl["-e"]...)
	b.Config.Image, b.Config.WorkingDir = rest[0], "/workspace" // the template image's WORKDIR
	b.State.FinishedAt = "0001-01-01T00:00:00Z"
	if n := fl["--network"]; n != nil {
		b.HostConfig.NetworkMode = n[0]
	}
	b.HostConfig.CapDrop, b.HostConfig.SecurityOpt = fl["--cap-drop"], fl["--security-opt"]
	if err := b.start(); err != nil {
		return err
	}
	fmt.Println("Container started")
	if !strings.Contains(strings.Join(rest, " "), "while sleep") { // nothing keeps it
		b.State.Running, b.State.Status = false, "exited"
		return b.save()
	}
	if fl["-d"] == nil {
		time.Sleep(time.Second) // it stays while the container runs: the real CLI takes its end for the container's
	}
	return nil
}

func (b *box) at(guest string) (host string, rw bool) {
	for _, m := range b.Mounts {
		if m.Destination == guest {
			return m.Source, m.RW
		}
	}
	return "", false
}

func (b *box) env(k string) string {
	for _, e := range b.Config.Env {
		if v, ok := strings.CutPrefix(e, k+"="); ok {
			return v
		}
	}
	return ""
}

func execIn(args []string) error {
	fl, rest := flags(args, "-u", "-w", "-e")
	b := find(rest[0])
	if b == nil || !b.State.Running {
		return fmt.Errorf("container %s is not running", rest[0])
	}
	user := b.Config.User
	if u := fl["-u"]; u != nil {
		user = u[0]
	}
	switch cmd := rest[1:]; {
	case fl["-it"] != nil:
		if !term.IsTerminal(int(os.Stdin.Fd())) {
			return errors.New("the input device is not a TTY")
		}
		fmt.Println("on /dev/pts/0")
	case len(cmd) == 1 && cmd[0] == "cat":
		_, _ = io.Copy(os.Stdout, os.Stdin)
	case len(cmd) == 1 && cmd[0] == "/bin/sh":
		return shell(os.Stdin)
	case len(cmd) == 3 && strings.Contains(cmd[2], "/proc/self/environ"):
		mark := strings.TrimSuffix(strings.Fields(cmd[2])[2], ";")
		fmt.Print(mark + strings.Join(append(b.Config.Env, "PATH=/usr/bin:/bin", "HOME=/home/agent"), "\x00") + "\x00" + mark)
	case len(cmd) == 3 && cmd[2] == keepScript:
		b.Kept += "kept\n"
		return b.save()
	case len(cmd) == 3 && cmd[2] == keptScript:
		fmt.Print(b.Kept)
	case len(cmd) == 3 && cmd[2] == lookScript:
		b.look(user)
	default:
		return fmt.Errorf("the stand-in can't run %q", cmd)
	}
	return nil
}

// look answers lookScript.
func (b *box) look(user string) {
	ws, _ := b.at("/workspace")
	state, rw := b.at("/state")
	host, _ := os.ReadFile(filepath.Join(ws, "from-host"))
	fmt.Println("user=" + user)
	fmt.Println("dir=" + b.Config.WorkingDir)
	fmt.Println("host=" + strings.TrimSpace(string(host)))
	fmt.Println(map[bool]string{true: "net=lo", false: "net=eth0 lo"}[b.HostConfig.NetworkMode == "none"])
	fmt.Println(map[bool]string{true: "caps=", false: "caps=a80425fb"}[slices.Contains(b.HostConfig.CapDrop, "ALL")])
	fmt.Println(map[bool]string{true: "privs=1", false: "privs=0"}[slices.Contains(b.HostConfig.SecurityOpt, "no-new-privileges")])
	fmt.Println("env=" + b.env("AGENTYARD_AGENT") + " " + b.env("HTTPS_PROXY"))
	_, w := b.at("/opt/agentyard-trust")
	fmt.Println(map[bool]string{true: "ro=no", false: "ro=yes"}[w])
	if state != "" && rw && os.WriteFile(filepath.Join(state, "from-box"), nil, 0o600) == nil {
		fmt.Println("state=yes")
	}
	if ws != "" {
		_ = os.WriteFile(filepath.Join(ws, "from-box"), []byte("in\n"), 0o600)
	}
}

// shell is a container's /bin/sh as far as the CLI uses it: a command a
// line, each between marks.
func shell(in io.Reader) error {
	const eot = "\u2404"
	for sc := bufio.NewScanner(in); sc.Scan(); {
		_, cmd, ok := strings.Cut(sc.Text(), "echo -n "+eot+"; ( ")
		if !ok {
			continue
		}
		out, code := "", 0
		switch {
		case strings.HasPrefix(cmd, "uname -m"):
			out = "aarch64\n"
		case strings.Contains(cmd, "/etc/os-release"):
			out = "ID=debian\n"
		case strings.Contains(cmd, "/etc/passwd"):
			out = "agent:x:1000:1000::/home/agent:/bin/sh\n"
		case strings.HasPrefix(cmd, "test "):
			code = 1
		}
		fmt.Printf("%s%s%s%d%s", eot, out, eot, code, eot)
		fmt.Fprint(os.Stderr, eot)
	}
	return nil
}
