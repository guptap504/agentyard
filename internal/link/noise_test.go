//go:build !windows

package link

import (
	"context"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/config"
)

// A machine that answers with something else than a link says that, in a
// line, whatever it sends.
func TestNoiseInsteadOfALink(t *testing.T) {
	for script, want := range map[string]string{
		"while :; do echo Welcome; done 2>/dev/null": "not as agentyard does",
		"echo Welcome": "not as agentyard does",
		"i=0; while [ $i -lt 9000 ]; do printf y; i=$((i+1)); done >&2; exit 255": "ssh to b failed: yyy",
		`printf 'no \033]0;x\007entry' >&2; exit 255`:                             "ssh to b failed: no ]0;xentry",
	} {
		h := config.Host{Name: "b", URL: "ssh://b"}
		st, err := OpenStore(openDB(t))
		if err != nil {
			t.Fatal(err)
		}
		m, err := New(Options{Self: func() string { return "a" }, Store: st, Bus: newBus(t, ""), Local: newFakeLocal("a"), HelloTimeout: 5 * time.Second,
			Hosts: func() []config.Host { return []config.Host{h} },
			Dial: func(_ context.Context, h config.Host) (Conn, error) {
				return dialExec(exec.Command("sh", "-c", script), h)
			}})
		if err != nil {
			t.Fatal(err)
		}
		ctx, stop := context.WithCancel(t.Context())
		go m.Run(ctx)
		var e string
		waitUntil(t, 10*time.Second, "an error", func() bool {
			if st := m.Status(); len(st) == 1 {
				e = st[0].LastError
			}
			return e != ""
		})
		stop()
		if !strings.Contains(e, want) || len(e) > 500 || strings.ContainsAny(e, "\x1b\x07") {
			t.Errorf("%s: %q", script, e)
		}
	}
}
