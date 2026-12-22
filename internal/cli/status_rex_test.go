package cli

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"

	"github.com/guptap504/agentyard/internal/rexhome"
)

// status says which Rex server agents run on, where its state is, and
// which agents still run on your default one.
func TestStatusRexServer(t *testing.T) {
	home := "/h/ay"
	var b bytes.Buffer
	writeRexServer(&b, &rexhome.Info{Addr: "unix:///h/ay/rex/_server.sock", Own: true, Up: true, PID: 7, Version: "1.0.1", Sessions: 2,
		StateDir: "/h/ay/rex/state", Config: "/h/ay/rex/init.lua", Elsewhere: map[string]string{"web": "unix:///d.sock", "api": "unix:///d.sock"}, DefaultServer: "unix:///d.sock"}, home)
	for _, want := range []string{
		"rex:    agentyard's own Rex server, running (pid 7, Rex 1.0.1, 2 sessions) at unix:///h/ay/rex/_server.sock\n",
		"        state " + filepath.Join("$AGENTYARD_HOME", "rex", "state") + ", config " + filepath.Join("$AGENTYARD_HOME", "rex", "init.lua") + "\n",
		"rex:    api, web still run on your default Rex server, where an older agentyard started them",
	} {
		if !strings.Contains(b.String(), want) {
			t.Errorf("no %q in:\n%s", want, b.String())
		}
	}
	b.Reset()
	writeRexServer(&b, &rexhome.Info{Addr: "unix:///x.sock", Own: true, Error: "rex server start: no rex"}, home)
	if want := "rex:    agentyard's own Rex server at unix:///x.sock is down: rex server start: no rex; the daemon starts it again\n"; b.String() != want {
		t.Errorf("down: %q", b.String())
	}
	b.Reset()
	writeRexServer(&b, &rexhome.Info{Addr: "unix:///x.sock", Up: true}, home)
	if !strings.Contains(b.String(), "the Rex server named (-S or $AGENTYARD_REX_SERVER), running (0 sessions)") {
		t.Errorf("named: %q", b.String())
	}
}
