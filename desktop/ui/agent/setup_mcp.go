package agent

import (
	"maps"
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/core"
	"github.com/guptap504/agentyard/desktop/ui/icon"
	"github.com/guptap504/agentyard/desktop/ui/kit"
)

// server is one of an agent's own MCP servers as it's edited: a name, then a
// command it runs or a URL it reaches, and its environment.
type server struct {
	name, kind, command, url *ui.Signal[string] // kind: command or url
	env                      *ui.Signal[[]*variable]
}

type variable struct{ name, value *ui.Signal[string] }

func newServer(m core.MCPServer) *server {
	kind := "command"
	if m.URL != "" {
		kind = "url"
	}
	x := &server{ui.NewSignal(m.Name), ui.NewSignal(kind), ui.NewSignal(joinArgs(m.Command)), ui.NewSignal(m.URL), slice[*variable](nil)}
	var env []*variable
	for _, k := range slices.Sorted(maps.Keys(m.Env)) {
		env = append(env, &variable{ui.NewSignal(k), ui.NewSignal(m.Env[k])})
	}
	x.env.Set(env)
	return x
}

func (x *server) get() core.MCPServer {
	m := core.MCPServer{Name: strings.TrimSpace(x.name.Get())}
	if x.kind.Get() == "url" {
		m.URL = strings.TrimSpace(x.url.Get())
	} else {
		m.Command = splitArgs(x.command.Get())
	}
	for _, e := range x.env.Get() {
		if k := strings.TrimSpace(e.name.Get()); k != "" {
			if m.Env == nil {
				m.Env = map[string]string{}
			}
			m.Env[k] = e.value.Get()
		}
	}
	return m
}

type servers struct{ rows *ui.Signal[[]*server] }

func newServers(all []core.MCPServer) servers {
	x := servers{slice[*server](nil)}
	var rows []*server
	for _, m := range all {
		rows = append(rows, newServer(m))
	}
	x.rows.Set(rows)
	return x
}

func (x servers) get() []core.MCPServer {
	var out []core.MCPServer
	for _, r := range x.rows.Get() {
		out = append(out, r.get())
	}
	return out
}

func without[T comparable](all []T, x T) []T {
	return slices.DeleteFunc(slices.Clone(all), func(y T) bool { return x == y })
}

// edit shows them; where is where a command runs ("in the VM").
func (x servers) edit(where func() string) {
	ui.Show(func() bool { return len(x.rows.Get()) == 0 }, func() {
		emptyBox(icon.Plug, "No servers of its own yet: the repo's .mcp.json and agentyard's own still apply.")
	})
	ui.For(x.rows, func(r *server) *server { return r }, func(r *server) {
		ui.Column().Role(ui.RoleGroup).Label("An MCP server").Style(kit.Wide, s.Gap(10), s.Padding(12), s.Radius(10), s.BorderWidth(1), s.BorderColor(s.Palette.Border)).Children(func() {
			ui.Row().Style(kit.Row, kit.Wide, s.Gap(8)).Children(func() {
				ui.Icon(icon.Plug).Style(kit.I16, kit.Muted)
				kit.TextField(r.name, "Server name", "name, e.g. github").Style(kit.Grow)
				kit.Segments(r.kind, "Command or URL", []kit.Option{{Value: "command", Label: "Command", Icon: icon.SquareTerminal}, {Value: "url", Label: "URL", Icon: icon.Globe}})
				kit.IconButton(kit.SM, icon.Trash2, "Remove this server", "", func() { x.rows.Set(without(x.rows.Peek(), r)) })
			})
			ui.DynamicOn(r.kind.Get, func(kind string) {
				if kind == "url" {
					kit.TextField(r.url, "URL", "https://mcp.example.com/mcp").Style(kit.Mono, s.FontSize(12))
				} else {
					kit.TextField(r.command, "Command", "npx -y @modelcontextprotocol/server-github").Style(kit.Mono, s.FontSize(12))
				}
			})
			ui.Column().Style(kit.Wide, s.Gap(6)).Children(func() {
				ui.For(r.env, func(e *variable) *variable { return e }, func(e *variable) {
					ui.Row().Style(kit.Row, kit.Wide, s.Gap(6)).Children(func() {
						kit.TextField(e.name, "Variable name", "NAME").Style(kit.Mono, s.FontSize(12), s.Width(160), s.NoShrink(true))
						ui.Text("=").Style(kit.Muted)
						kit.TextField(e.value, "Value", "value").Style(kit.Mono, s.FontSize(12), kit.Grow)
						kit.IconButton(kit.XS, icon.X, "Remove this variable", "", func() { r.env.Set(without(r.env.Peek(), e)) })
					})
				})
				ui.Row().Style(kit.Row, kit.Wide, s.Gap(8)).Children(func() {
					kit.Button(kit.Ghost, kit.XS, icon.Plus, "Environment variable", func() {
						r.env.Set(append(slices.Clone(r.env.Peek()), &variable{ui.NewSignal(""), ui.NewSignal("")}))
					})
					ui.Text(func() string {
						if len(r.env.Get()) == 0 {
							return ""
						}
						return "As the server sees them, " + where() + "."
					}).Style(kit.Small, kit.Grow)
				})
			})
		})
	})
	kit.Button(kit.Outline, kit.SM, icon.Plus, "Add a server", func() { x.rows.Set(append(slices.Clone(x.rows.Peek()), newServer(core.MCPServer{}))) }).Style(s.AlignSelf(s.Start))
}

// splitArgs splits a command line on spaces, keeping 'quoted' words and
// "quoted" ones whole; in the latter \" and \\ are a quote and a backslash.
func splitArgs(line string) []string {
	var out []string
	var cur strings.Builder
	quote, word := rune(0), false
	rs := []rune(line)
	for i := 0; i < len(rs); i++ {
		r := rs[i]
		switch {
		case quote == '"' && r == '\\' && i+1 < len(rs) && (rs[i+1] == '"' || rs[i+1] == '\\'):
			i++
			cur.WriteRune(rs[i])
		case quote != 0 && r == quote:
			quote = 0
		case quote != 0:
			cur.WriteRune(r)
		case r == '"' || r == '\'':
			quote, word = r, true
		case r == ' ' || r == '\t' || r == '\n':
			if word {
				out = append(out, cur.String())
				cur.Reset()
				word = false
			}
		default:
			cur.WriteRune(r)
			word = true
		}
	}
	if word {
		out = append(out, cur.String())
	}
	return out
}

// joinArgs writes words as a line that splitArgs splits into them.
func joinArgs(args []string) string {
	out := make([]string, len(args))
	for i, a := range args {
		switch {
		case a != "" && !strings.ContainsAny(a, " \t\n\"'"):
			out[i] = a
		case !strings.Contains(a, "'"):
			out[i] = "'" + a + "'"
		default:
			out[i] = `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(a) + `"`
		}
	}
	return strings.Join(out, " ")
}
