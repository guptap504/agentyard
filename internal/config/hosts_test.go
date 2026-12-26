package config

import (
	"github.com/guptap504/agentyard/internal/testkit"
	"slices"
	"strings"
	"testing"
)

func TestHostsAndSelf(t *testing.T) {
	m, err := ParseMesh("mesh.yaml", []byte(`
self: mac
hosts:
  devbox: ssh://me@devbox:2222
  gpu:
    url: ssh://me@gpu
    agentyard: ~/bin/agentyard
    home: /srv/agentyard
    ssh_args: [-i, /k/id]
    autostart: false
  laptop: {}
  tablet:
projects:
  trainer: { host: devbox }
  infer: { host: gpu, path: /srv/infer }
peers:
  trainer@devbox: [infer@gpu]
`), testkit.Abs("/home/me"))
	if err != nil {
		t.Fatal(err)
	}
	if m.SelfName() != "mac" {
		t.Errorf("self = %q", m.SelfName())
	}
	var names []string
	for _, h := range m.Hosts {
		names = append(names, h.Name)
	}
	if !slices.Equal(names, []string{"devbox", "gpu", "laptop", "tablet"}) {
		t.Fatalf("hosts %v", names)
	}
	g := m.Host("gpu")
	if g.URL != "ssh://me@gpu" || g.Agentyard != "~/bin/agentyard" || g.Home != "/srv/agentyard" || !slices.Equal(g.SSHArgs, []string{"-i", "/k/id"}) || !g.NoAutostart || !g.Dials() {
		t.Errorf("gpu %+v", g)
	}
	if m.Host("laptop").Dials() || m.Host("tablet").Dials() || !m.Host("devbox").Dials() {
		t.Error("accept-only hosts")
	}
	if p := m.ProjectAt(Address{Name: "trainer", Host: "devbox"}); p == nil {
		t.Errorf("a remote project with no path: %+v", p)
	}

	for _, bad := range []struct{ yaml, want string }{
		{"self: local\n", "reserved"},
		{"self: devbox\nhosts: { devbox: {} }\n", "link to itself"},
		{"hosts: { devbox: http://x }\n", "not an ssh:// URL"},
		{"hosts: { devbox: { url: ssh://x, agentyard: \"a'b\" } }\n", "quotes"},
		{"hosts: { devbox: { port: 22 } }\n", "port"},
		{"hosts: { local: {} }\n", "reserved"},
	} {
		if _, err := ParseMesh("mesh.yaml", []byte(bad.yaml), testkit.Abs("/home/me")); err == nil || !strings.Contains(err.Error(), bad.want) {
			t.Errorf("%q: %v, want %q", bad.yaml, err, bad.want)
		}
	}
}

func TestSelfNameDefault(t *testing.T) {
	if n := (&Mesh{}).SelfName(); ValidName(n) != nil || n == LocalHost {
		t.Errorf("default self %q", n)
	}
}
