package config

import (
	"github.com/guptap504/agentyard/internal/testpath"
	"strings"
	"testing"
)

const a2aBase = "version: 1\nprojects:\n  backend: { path: /tmp/backend }\n  frontend: { path: /tmp/frontend }\n"

func TestA2AParse(t *testing.T) {
	m, err := ParseMesh("mesh.yaml", []byte(a2aBase+`a2a:
  listen: 127.0.0.1:7841
  token: file:~/secrets/a2a
  cors: [http://localhost:3000/]
  limits: { requests_per_minute: 30, max_streams: 2 }
  clients:
    webtool: { peers: [backend] }
    ci: { peers: [backend, frontend], token: env:CI_A2A }
`), testpath.Abs("/home/me"))
	if err != nil {
		t.Fatal(err)
	}
	a := m.A2A
	if a == nil || a.Listen != "127.0.0.1:7841" || a.Token.String() != "file:"+testpath.Abs("/home/me/secrets/a2a") || a.CORS[0] != "http://localhost:3000" {
		t.Fatalf("a2a = %+v", a)
	}
	if l := a.Limits.WithDefaults(); l.RequestsPerMinute != 30 || l.MaxStreams != 2 || l.Burst != 20 || l.MaxBodyKB != 256 {
		t.Errorf("limits = %+v", l)
	}
	if c := m.A2AClientOf("http:ci"); c == nil || c.Token.String() != "env:CI_A2A" || strings.Join(c.Peers, ",") != "backend,frontend" {
		t.Errorf("ci = %+v", c)
	}
	if m.A2AClientOf("ci") != nil || m.A2AClientOf("http:nobody") != nil {
		t.Error("a non-principal matched")
	}

	if m, err := ParseMesh("mesh.yaml", []byte(a2aBase), testpath.Abs("/home/me")); err != nil || m.A2A != nil {
		t.Errorf("no a2a section: %v %v", m.A2A, err)
	}
}

func TestA2AParseErrors(t *testing.T) {
	for _, tc := range []struct{ yaml, want string }{
		{"a2a:\n  clients: {}\n", "a2a.listen is required"},
		{"a2a:\n", "a2a.listen is required"},
		{"a2a:\n  listen: 0.0.0.0:7841\n", "allow_remote"},
		{"a2a:\n  listen: :7841\n", "every interface"},
		{"a2a:\n  listen: 127.0.0.1\n", "host:port"},
		{"a2a:\n  listen: 127.0.0.1:7841\n  token: sk-abcdefghijklmnop\n", "not a secret reference"},
		{"a2a:\n  listen: 127.0.0.1:7841\n  cors: ['*']\n", "list each origin"},
		{"a2a:\n  listen: 127.0.0.1:7841\n  cors: [localhost:3000]\n", "not an origin"},
		{"a2a:\n  listen: 127.0.0.1:7841\n  clients:\n    web: { peers: [nope] }\n", "a2a.clients.web.peers[0]"},
		{"a2a:\n  listen: 127.0.0.1:7841\n  clients:\n    Web: { peers: [backend] }\n", "not a valid name"},
		{"a2a:\n  listen: 127.0.0.1:7841\n  clients:\n    web: { peer: [backend] }\n", `unknown key "peer"`},
		{"a2a:\n  listen: 127.0.0.1:7841\n  limits: { burst: 0 }\n", "at least 1"},
		{"a2a:\n  listen: 127.0.0.1:7841\n  listn: x\n", `did you mean "listen"`},
	} {
		_, err := ParseMesh("mesh.yaml", []byte(a2aBase+tc.yaml), testpath.Abs("/home/me"))
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%q: %v, want %q", tc.yaml, err, tc.want)
		}
	}
	// allow_remote opens it up.
	m, err := ParseMesh("mesh.yaml", []byte(a2aBase+"a2a:\n  listen: 0.0.0.0:7841\n  allow_remote: true\n"), testpath.Abs("/home/me"))
	if err != nil || !m.A2A.AllowRemote {
		t.Errorf("allow_remote: %v", err)
	}
}
