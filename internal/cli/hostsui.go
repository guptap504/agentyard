package cli

import (
	"bufio"
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/ui"
)

// The app's Machines: the hosts in mesh.yaml, adding one (host add), and
// taking one out.

func (b *uiBackend) Hosts() ([]ui.Host, error) {
	m, err := config.LoadMesh(config.MeshFile(b.env.dir()), b.env.UserHome)
	if err != nil {
		return nil, err
	}
	out := []ui.Host{}
	for _, h := range m.Hosts {
		uh := ui.Host{Name: h.Name, Target: strings.TrimPrefix(h.URL, "ssh://"), SSHArgs: h.SSHArgs, ForwardLogin: h.ForwardLogin, Agents: []string{}}
		for _, p := range m.Projects {
			if p.Host == h.Name {
				uh.Agents = append(uh.Agents, p.Address().String())
			}
		}
		out = append(out, uh)
	}
	return out, nil
}

func (b *uiBackend) AddHost(ctx context.Context, req ui.HostRequest, step func(progress.Event)) (ui.Machine, error) {
	// Updating a host keeps its forwarding. A new one starts with it, so that
	// an agent there needs no login step; the app says so, with the way to
	// turn it off.
	forward := true
	if m, err := config.LoadMesh(config.MeshFile(b.env.dir()), b.env.UserHome); err == nil {
		if h := m.Host(req.Name); h != nil {
			forward = h.ForwardLogin
		}
	}
	if step == nil {
		step = func(progress.Event) {}
	}
	rep := progress.NewReporter(progress.SinkFunc(step), req.Name, progress.OpSetup, nil)
	res, err := addHost(ctx, b.env, hostAddRequest{Name: req.Name, Target: strings.TrimSpace(req.Target), SSHArgs: req.SSHArgs,
		Forward: func(hostAddResult) bool { return forward }}, rep)
	if err != nil {
		return ui.Machine{}, err
	}
	return remoteMachineOf(req.Name, b.selfName(), res.OS, res.Arch, res.Manifest, res.ClaudeLogin, res.Forward, b.selfCanForward(ctx)), nil
}

func (b *uiBackend) RemoveHost(name string) ([]string, error) {
	return config.RemoveHost(config.MeshFile(b.env.dir()), b.env.UserHome, name)
}

func (b *uiBackend) SSHTargets() []ui.SSHTarget {
	out := sshTargets(filepath.Join(b.env.UserHome, ".ssh"))
	if m, err := config.LoadMesh(config.MeshFile(b.env.dir()), b.env.UserHome); err == nil {
		for i := range out {
			for _, h := range m.Hosts {
				if t := strings.TrimPrefix(h.URL, "ssh://"); t == out[i].Alias || strings.HasSuffix(t, "@"+out[i].Alias) {
					out[i].Host = h.Name
				}
			}
		}
	}
	return out
}

// sshTargets reads the Host aliases of ~/.ssh/config (dir is ~/.ssh) and
// the files it includes, in order: the ones without wildcards, with the
// HostName, User and Port each sets first.
func sshTargets(dir string) []ui.SSHTarget {
	var out []ui.SSHTarget
	at := map[string]int{}
	var read func(path string, depth int)
	read = func(path string, depth int) {
		f, err := os.Open(path)
		if err != nil || depth > 4 {
			return
		}
		defer f.Close()
		var cur []string // the aliases the lines apply to
		sc := bufio.NewScanner(f)
		for sc.Scan() {
			key, val := sshLine(sc.Text())
			switch key {
			case "":
			case "host":
				cur = cur[:0]
				for a := range strings.FieldsSeq(val) {
					if strings.ContainsAny(a, "*?!") {
						continue
					}
					if _, ok := at[a]; !ok {
						at[a] = len(out)
						out = append(out, ui.SSHTarget{Alias: a})
					}
					cur = append(cur, a)
				}
			case "match":
				cur = cur[:0]
			case "include":
				for pat := range strings.FieldsSeq(val) {
					if strings.HasPrefix(pat, "~/") {
						pat = filepath.Join(filepath.Dir(dir), pat[2:])
					} else if !filepath.IsAbs(pat) {
						pat = filepath.Join(dir, pat)
					}
					files, _ := filepath.Glob(pat)
					slices.Sort(files)
					for _, p := range files {
						read(p, depth+1)
					}
				}
			case "hostname", "user", "port":
				for _, a := range cur {
					t := &out[at[a]]
					switch {
					case key == "hostname" && t.HostName == "":
						t.HostName = val
					case key == "user" && t.User == "":
						t.User = val
					case key == "port" && t.Port == "":
						t.Port = val
					}
				}
			}
		}
	}
	read(filepath.Join(dir, "config"), 0)
	// A git host's entry (User git, or github.com and the like) is for
	// pushing, not a machine to run agents on.
	out = slices.DeleteFunc(out, gitHost)
	if out == nil {
		out = []ui.SSHTarget{}
	}
	return out
}

// gitHost reports whether t is a git forge's ssh entry.
func gitHost(t ui.SSHTarget) bool {
	if t.User == "git" {
		return true
	}
	for _, n := range []string{t.Alias, t.HostName} {
		n = strings.ToLower(n)
		for _, forge := range []string{"github.com", "gitlab.com", "bitbucket.org", "codeberg.org", "ssh.dev.azure.com", "vs-ssh.visualstudio.com", "git.sr.ht"} {
			if n == forge || strings.HasSuffix(n, "."+forge) {
				return true
			}
		}
	}
	return false
}

// sshLine is one ssh_config line's keyword (lower case) and value: "key
// value" or "key=value", "" for a blank line or a comment.
func sshLine(line string) (string, string) {
	line = strings.TrimSpace(line)
	if line == "" || line[0] == '#' {
		return "", ""
	}
	i := strings.IndexAny(line, " \t=")
	if i < 0 {
		return strings.ToLower(line), ""
	}
	val := strings.TrimSpace(line[i:])
	val = strings.TrimSpace(strings.TrimPrefix(val, "="))
	return strings.ToLower(line[:i]), strings.Trim(val, `"`)
}
