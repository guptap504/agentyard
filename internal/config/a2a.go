package config

import (
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"
)

// A2A is mesh.yaml's a2a: section, the A2A HTTP endpoint (PLAN.md §4.3).
// No section means it's off.
//
//	a2a:
//	  listen: 127.0.0.1:7841
//	  token: file:~/.agentyard/secrets/a2a-token   # the default: generated on first enable
//	  clients:
//	    webtool: { peers: [backend] }
type A2A struct {
	Listen string // host:port; loopback unless AllowRemote
	// Token is the endpoint's bearer token. nil: the file
	// <agentyard home>/secrets/a2a-token, generated when it's missing.
	Token       *SecretRef
	AllowRemote bool
	CORS        []string     // browser origins allowed to call it (none: no CORS)
	Clients     []*A2AClient // in file order
	Limits      A2ALimits
	Line        int
}

// A2AClient is one outside caller: the principal http:<name>, whose peers
// list is its ACL, as an agent's is.
type A2AClient struct {
	Name  string
	Peers []string // addresses it may message (and discover)
	// Token is the client's own bearer token. nil: it shares the
	// endpoint's token.
	Token *SecretRef
	Line  int
}

// A2APrincipal is the audit and task-sender name of an A2A client.
func A2APrincipal(client string) string { return A2APrincipalPrefix + client }

// A2APrincipalPrefix starts every A2A client's principal.
const A2APrincipalPrefix = "http:"

// Principal is the client's name as a task sender: http:<name>.
func (c *A2AClient) Principal() string { return A2APrincipal(c.Name) }

// A2ALimits are the endpoint's per-client limits. Zero takes the default.
type A2ALimits struct {
	RequestsPerMinute int `json:"requests_per_minute"` // sustained request rate (60)
	Burst             int `json:"burst"`               // requests allowed at once above it (20)
	MaxBodyKB         int `json:"max_body_kb"`         // request body cap (256)
	MaxStreams        int `json:"max_streams"`         // concurrent SSE streams and blocking sends (4)
	MaxOpenTasks      int `json:"max_open_tasks"`      // tasks not yet finished (10)
}

// DefaultA2ALimits are small on purpose: an outside caller gets a few
// agents' worth of work, not a flood.
var DefaultA2ALimits = A2ALimits{RequestsPerMinute: 60, Burst: 20, MaxBodyKB: 256, MaxStreams: 4, MaxOpenTasks: 10}

// WithDefaults fills zero limits from DefaultA2ALimits.
func (l A2ALimits) WithDefaults() A2ALimits {
	def := func(v *int, d int) {
		if *v <= 0 {
			*v = d
		}
	}
	def(&l.RequestsPerMinute, DefaultA2ALimits.RequestsPerMinute)
	def(&l.Burst, DefaultA2ALimits.Burst)
	def(&l.MaxBodyKB, DefaultA2ALimits.MaxBodyKB)
	def(&l.MaxStreams, DefaultA2ALimits.MaxStreams)
	def(&l.MaxOpenTasks, DefaultA2ALimits.MaxOpenTasks)
	return l
}

// Client is the named client, or nil.
func (a *A2A) Client(name string) *A2AClient {
	if a == nil {
		return nil
	}
	for _, c := range a.Clients {
		if c.Name == name {
			return c
		}
	}
	return nil
}

// A2AClientOf is the client behind a principal (http:<name>), or nil.
func (m *Mesh) A2AClientOf(principal string) *A2AClient {
	name, ok := strings.CutPrefix(principal, A2APrincipalPrefix)
	if !ok || m == nil {
		return nil
	}
	return m.A2A.Client(name)
}

// CheckA2AListen checks an a2a.listen address: host:port, with a loopback
// host unless allowRemote.
func CheckA2AListen(listen string, allowRemote bool) error {
	host, port, err := net.SplitHostPort(listen)
	if err != nil {
		return fmt.Errorf("%q is not host:port (e.g. 127.0.0.1:7841)", listen)
	}
	if n, err := strconv.Atoi(port); err != nil || n < 0 || n > 65535 {
		return fmt.Errorf("%q: the port must be a number from 0 to 65535", listen)
	}
	if allowRemote {
		return nil
	}
	if !IsLoopbackHost(host) {
		shown := host
		if shown == "" {
			shown = "every interface"
		}
		return fmt.Errorf("%q listens on %s, not loopback: use 127.0.0.1, or set allow_remote: true to serve other machines (the token is still required)", listen, shown)
	}
	return nil
}

// IsLoopbackHost reports whether host (no port) is localhost or a loopback
// IP literal.
func IsLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(strings.Trim(host, "[]"))
	return ip != nil && ip.IsLoopback()
}

// parseA2A parses the a2a: section. It runs after projects and
// orchestrators, so clients' peers can be checked.
func (m *Mesh) parseA2A(d *decoder, n *yaml.Node) {
	if n == nil {
		return
	}
	a := &A2A{Line: resolve(n).Line}
	keys := []string{"listen", "token", "allow_remote", "cors", "clients", "limits"}
	var listenNode *yaml.Node
	d.mapping(n, "a2a", func(key string, k, v *yaml.Node) {
		what := "a2a." + key
		switch key {
		case "listen":
			if s, ok := d.str(v, what); ok {
				a.Listen, listenNode = s, v
			}
		case "token":
			a.Token = m.parseA2AToken(d, v, what)
		case "allow_remote":
			a.AllowRemote, _ = d.bool(v, what)
		case "cors":
			list, ok := d.strList(v, what)
			if !ok {
				return
			}
			for i, o := range list {
				if err := checkOrigin(o); err != nil {
					d.errorf(resolve(v).Content[i], "%s[%d]: %v", what, i, err)
					continue
				}
				a.CORS = append(a.CORS, strings.TrimSuffix(o, "/"))
			}
		case "clients":
			m.parseA2AClients(d, v, a)
		case "limits":
			parseA2ALimits(d, v, &a.Limits)
		default:
			d.unknownKey(k, "a2a", keys, "")
		}
	})
	if a.Listen == "" {
		if listenNode == nil {
			d.errorf(n, "a2a.listen is required to turn the endpoint on (e.g. listen: 127.0.0.1:7841); remove the a2a: section to keep it off")
		}
		return
	}
	if err := CheckA2AListen(a.Listen, a.AllowRemote); err != nil {
		d.errorf(listenNode, "a2a.listen: %v", err)
		return
	}
	m.A2A = a
}

func (m *Mesh) parseA2AToken(d *decoder, v *yaml.Node, what string) *SecretRef {
	s, ok := d.str(v, what)
	if !ok {
		return nil
	}
	ref, err := parseSecretRef(s)
	if err != nil {
		d.errorf(v, "%s: %v", what, err)
		return nil
	}
	if ref.Scheme == "file" {
		p, err := ExpandPath(ref.Name, m.Home)
		if err != nil {
			d.errorf(v, "%s: %v", what, err)
			return nil
		}
		ref.Name = p
	}
	return &ref
}

func (m *Mesh) parseA2AClients(d *decoder, n *yaml.Node, a *A2A) {
	d.mapping(n, "a2a.clients", func(name string, k, v *yaml.Node) {
		what := "a2a.clients." + name
		if err := ValidName(name); err != nil {
			d.errorf(k, "%s: %v", what, err)
			return
		}
		c := &A2AClient{Name: name, Peers: []string{}, Line: k.Line}
		d.mapping(v, what, func(key string, kk, vv *yaml.Node) {
			switch key {
			case "peers":
				list, ok := d.strList(vv, what+".peers")
				if !ok {
					return
				}
				for i, to := range list {
					item := resolve(vv).Content[i]
					b, err := m.lookupAddress(to)
					switch {
					case err != nil:
						d.errorf(item, "%s.peers[%d]: %v", what, i, err)
					case contains(c.Peers, b.String()):
						d.errorf(item, "%s.peers[%d]: %q is listed twice", what, i, to)
					default:
						c.Peers = append(c.Peers, b.String())
					}
				}
			case "token":
				c.Token = m.parseA2AToken(d, vv, what+".token")
			default:
				d.unknownKey(kk, what, []string{"peers", "token"}, "")
			}
		})
		a.Clients = append(a.Clients, c)
	})
}

func parseA2ALimits(d *decoder, n *yaml.Node, l *A2ALimits) {
	keys := []string{"requests_per_minute", "burst", "max_body_kb", "max_streams", "max_open_tasks"}
	d.mapping(n, "a2a.limits", func(key string, k, v *yaml.Node) {
		what := "a2a.limits." + key
		var dst *int
		switch key {
		case "requests_per_minute":
			dst = &l.RequestsPerMinute
		case "burst":
			dst = &l.Burst
		case "max_body_kb":
			dst = &l.MaxBodyKB
		case "max_streams":
			dst = &l.MaxStreams
		case "max_open_tasks":
			dst = &l.MaxOpenTasks
		default:
			d.unknownKey(k, "a2a.limits", keys, "")
			return
		}
		if v, ok := d.int(v, what, 1); ok {
			*dst = v
		}
	})
}

// checkOrigin accepts a browser origin: scheme://host[:port], no path.
func checkOrigin(o string) error {
	if o == "*" {
		return fmt.Errorf("\"*\" isn't allowed: list each origin that may call the endpoint (e.g. http://localhost:3000)")
	}
	u, err := url.Parse(o)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.User != nil {
		return fmt.Errorf("%q is not an origin like http://localhost:3000", o)
	}
	return nil
}
