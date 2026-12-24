package spec

import (
	"encoding/json"
	"slices"
	"strings"

	"github.com/guptap504/agentyard/internal/config"
)

// Holding a repo spec to what the user approved.
//
// A project's .agentyard.yaml is in its folder, which its own agent can
// write (and so can any agent its folder is shared into). Most of what a
// repo spec may set stays inside the agent's sandbox, but some of it
// reaches past it or past the user's say: the hosts it may reach
// (egress), ports of this machine forwarded into it, MCP servers, setup
// commands and MCP packages (run while its template is built, with the
// network open), the image, the harness (and with it the login it gets),
// a looser permission mode, and windows with host: true (commands run on
// this machine, outside every sandbox). ResolveHeld leaves out what of
// those the user hasn't approved; what it leaves out is the spec's Held.
// Taking something away (a host, a port, a server) is never held.

// ResolveHeld is Resolve with the project's repo spec held to ok: the
// repo spec as the user last approved it (nil: none of it). Anything the
// repo spec now asks for beyond ok, of the settings above, is left out,
// and said in the spec's Held. Every other key of the repo spec applies
// as it is.
func ResolveHeld(m *config.Mesh, nameOrAddr string, ok *config.Layer) (*Spec, error) {
	return resolve(m, nameOrAddr, &held{ok: ok}, false)
}

// SameRepo reports whether two repo specs are the same, as stored.
func SameRepo(a, b *config.Layer) bool {
	if a == nil || b == nil {
		return a == b
	}
	ja, err1 := json.Marshal(a)
	jb, err2 := json.Marshal(b)
	return err1 == nil && err2 == nil && string(ja) == string(jb)
}

// held is ResolveHeld's: the repo spec the user approved.
type held struct{ ok *config.Layer }

// apply holds cur, the repo spec as it is now, to h.ok. entry is the
// project's mesh.yaml entry (above the repo: what it sets, the repo
// can't change) and below the layers under the repo, highest first
// (what they give is the user's already). It returns the layer to
// resolve with and what was left out.
func (h *held) apply(cur, entry *config.Layer, below []*config.Layer) (*config.Layer, []string) {
	if cur == nil {
		return nil, nil
	}
	ok := config.Layer{}
	if h.ok != nil {
		ok = *h.ok
	}
	e := *cur
	var out []string
	granted := func(f func(*config.Layer) []string) []string {
		g := slices.Clone(f(&ok))
		for _, l := range append([]*config.Layer{entry}, below...) {
			g = append(g, f(l)...)
		}
		return g
	}

	// egress: the hosts it may reach.
	if cur.Egress.Set {
		have := granted(func(l *config.Layer) []string { return l.Egress.V })
		have = append(have, entry.EgressRemove.V...) // taken out anyway
		keep, add := split(cur.Egress.V, func(h string) bool { return slices.Contains(have, h) })
		e.Egress = config.Opt[[]string]{V: keep, Set: true}
		for _, h := range add {
			out = append(out, "egress +"+h+" (a host it may reach)")
		}
	}
	// ports: this machine's ports forwarded into it.
	if cur.Ports.Set {
		var have []config.Port
		for _, l := range append([]*config.Layer{&ok, entry}, below...) {
			have = append(have, l.Ports.V...)
		}
		keep, add := split(cur.Ports.V, func(p config.Port) bool { return slices.Contains(have, p) })
		e.Ports = config.Opt[[]config.Port]{V: keep, Set: true}
		for _, p := range add {
			out = append(out, "ports +"+p.String()+" (a port of this machine forwarded into it)")
		}
	}
	// init: setup commands, run while its template is built.
	if cur.Init.Set {
		have := granted(func(l *config.Layer) []string { return l.Init.V })
		keep, add := split(cur.Init.V, func(c string) bool { return slices.Contains(have, c) })
		e.Init = config.Opt[[]string]{V: keep, Set: true}
		for _, c := range add {
			out = append(out, "setup command `"+oneLine(c)+"` (run while its template is built, with the network open)")
		}
	}
	// mcp: its MCP servers, by name. The entry's own win anyway.
	if cur.MCP.Set {
		keep := map[string]config.MCPServer{}
		for _, name := range sortedKeys(cur.MCP.V) {
			srv := cur.MCP.V[name]
			if _, mine := entry.MCP.V[name]; mine {
				keep[name] = srv
				continue
			}
			if was, approved := ok.MCP.V[name]; approved && sameJSON(was, srv) {
				keep[name] = srv
				continue
			}
			if lower, given := lowerMCP(below, name); given && sameJSON(lower, srv) {
				keep[name] = srv
				continue
			}
			if was, approved := ok.MCP.V[name]; approved {
				keep[name] = was // as approved, until the change is
				out = append(out, "MCP server "+name+" changed to "+mcpWords(srv))
				continue
			}
			out = append(out, "MCP server "+name+" (new: "+mcpWords(srv)+")")
		}
		e.MCP = config.Opt[map[string]config.MCPServer]{V: keep, Set: true}
	}
	// One value each: the repo's applies unless the entry sets it; held
	// when it's new (or, for permissions and MCP packages, wider).
	scalar := func(key string, set func(*config.Layer) bool, same func(a, b *config.Layer) bool, narrower func(cur, base *config.Layer) bool, words func(*config.Layer) string, revert func(e, ok *config.Layer)) {
		if !set(cur) || set(entry) {
			return
		}
		base := &ok
		if !set(&ok) {
			base = nil
			for _, l := range below {
				if set(l) {
					base = l
					break
				}
			}
		}
		if base != nil && (same(cur, base) || (narrower != nil && narrower(cur, base))) {
			return
		}
		was := "(none)"
		if base != nil {
			was = words(base)
		}
		revert(&e, &ok)
		out = append(out, key+" "+was+" → "+words(cur))
	}
	scalar("image", func(l *config.Layer) bool { return l.Image.Set },
		func(a, b *config.Layer) bool { return a.Image.V == b.Image.V }, nil,
		func(l *config.Layer) string { return l.Image.V },
		func(e, ok *config.Layer) { e.Image = ok.Image })
	scalar("harness", func(l *config.Layer) bool { return l.Harness.Set },
		func(a, b *config.Layer) bool { return a.Harness.V == b.Harness.V }, nil,
		func(l *config.Layer) string { return l.Harness.V + " (it gets that harness's login)" },
		func(e, ok *config.Layer) { e.Harness = ok.Harness })
	scalar("MCP packages", func(l *config.Layer) bool { return l.MCPPackages.Set },
		func(a, b *config.Layer) bool { return slices.Equal(a.MCPPackages.V, b.MCPPackages.V) },
		func(c, b *config.Layer) bool { return subset(c.MCPPackages.V, b.MCPPackages.V) },
		func(l *config.Layer) string { return "[" + strings.Join(l.MCPPackages.V, ", ") + "]" },
		func(e, ok *config.Layer) { e.MCPPackages = ok.MCPPackages })
	scalar("permissions", func(l *config.Layer) bool { return l.Permissions.Set },
		func(a, b *config.Layer) bool { return sameJSON(a.Permissions.V, b.Permissions.V) },
		func(c, b *config.Layer) bool { return !wider(c.Permissions.V, b.Permissions.V) },
		func(l *config.Layer) string { return permWords(l.Permissions.V) },
		func(e, ok *config.Layer) { e.Permissions = ok.Permissions })
	// windows: one with host: true runs on this machine, outside the sandbox.
	if cur.Windows.Set && !entry.Windows.Set {
		var keep []config.Window
		for _, w := range cur.Windows.V {
			if !w.Host || slices.ContainsFunc(ok.Windows.V, func(o config.Window) bool { return sameWindow(o, w) }) {
				keep = append(keep, w)
				continue
			}
			cmd := "a shell"
			if len(w.Command) > 0 {
				cmd = "`" + oneLine(ShellJoin(w.Command)) + "`"
			}
			out = append(out, "window "+w.Name+" with host: true (runs "+cmd+" on this machine, outside its sandbox)")
		}
		if keep == nil {
			keep = []config.Window{}
		}
		e.Windows = config.Opt[[]config.Window]{V: keep, Set: true}
	}
	return &e, out
}

// split keeps the entries ok says yes to, in order, and returns the rest.
func split[T any](list []T, ok func(T) bool) (keep, rest []T) {
	keep = []T{}
	for _, v := range list {
		if ok(v) {
			keep = append(keep, v)
		} else {
			rest = append(rest, v)
		}
	}
	return keep, rest
}

func subset(a, b []string) bool {
	return !slices.ContainsFunc(a, func(x string) bool { return !slices.Contains(b, x) })
}

func sameJSON(a, b any) bool {
	ja, err1 := json.Marshal(a)
	jb, err2 := json.Marshal(b)
	return err1 == nil && err2 == nil && string(ja) == string(jb)
}

func sameWindow(a, b config.Window) bool {
	return a.Name == b.Name && a.Host == b.Host && slices.Equal(a.Command, b.Command)
}

func lowerMCP(below []*config.Layer, name string) (config.MCPServer, bool) {
	for _, l := range below {
		if srv, ok := l.MCP.V[name]; ok {
			return srv, true
		}
	}
	return config.MCPServer{}, false
}

func sortedKeys[V any](m map[string]V) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// permRank orders the permission modes from the one that asks most.
var permRank = map[string]int{config.PermDefault: 0, config.PermAllow: 1, config.PermSkip: 2}

// wider reports whether a lets the harness do more without asking than b:
// a mode further from default, or allow with rules b lacks.
func wider(a, b config.Permissions) bool {
	ra, rb := permRank[a.Mode], permRank[b.Mode]
	if ra != rb {
		return ra > rb
	}
	return a.Mode == config.PermAllow && !subset(a.Allow, b.Allow)
}

func permWords(p config.Permissions) string {
	if p.Mode == config.PermAllow {
		return "allow [" + strings.Join(p.Allow, ", ") + "]"
	}
	return or(p.Mode, config.PermSkip)
}

func mcpWords(m config.MCPServer) string {
	if m.URL != "" {
		return m.URL
	}
	return "runs `" + oneLine(ShellJoin(m.Command)) + "`"
}

func oneLine(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > 120 {
		s = string(r[:119]) + "…"
	}
	return s
}

func or(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// RepoAsks is what repo, a folder's repo spec, asks for of the settings
// ResolveHeld holds, beyond what the mesh's defaults give: what approving
// it, with nothing of it approved before, lets in.
func RepoAsks(m *config.Mesh, repo *config.Layer) []string {
	builtin := Builtin()
	_, out := (&held{}).apply(repo, &config.Layer{}, []*config.Layer{&m.Defaults, &builtin})
	return out
}
