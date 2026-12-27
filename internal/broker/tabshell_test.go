package broker

import (
	"context"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/guptap504/agentyard/internal/driver/fake"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/wire"
)

// An agent's tab runs its command in the sandbox's login shell, printed
// first, and keeps what it printed when it ends (Rex's --keep-open); with
// no command it's the login shell itself. The same in a VM, a dev
// container, gVisor and on the host.
func TestOpenTabRunsInTheLoginShell(t *testing.T) {
	cmd := []string{"sh", "-c", `echo "it's $HOME"; ls *.go | wc -l`}
	cases := []struct {
		name  string
		opts  func() []option
		build bool   // the template is built first (a container's or gVisor's)
		head  string // what the window's command starts with
	}{
		{"vm", func() []option { return nil }, false, sandboxWindow + "smolvm machine exec -it -u agent"},
		{"container", func() []option {
			return []option{withContainers(fake.NewVM(), fake.NewTemplates(), &fake.Harness{}),
				withMesh(strings.Replace(testMesh, "backend:  { path: $ROOT/backend", "backend:  { isolation: devcontainer, path: $ROOT/backend", 1))}
		}, true, sandboxWindow + "/usr/bin/docker exec -it -u agent"},
		{"gvisor", func() []option { return []option{withGVisor(fake.NewVM(), fake.NewTemplates(), &fake.Harness{}, true)} }, true, sandboxWindow + "/opt/runsc --root /opt/state --rootless --ignore-cgroups exec"},
		{"host", func() []option { return []option{withHost()} }, false, "sh -c"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h := newHarness(t, c.opts()...)
			if c.build {
				s := h.b.specOf("backend")
				tpl := h.b.templatesOf(&spec.Plan{Isolation: h.b.isolationOf(s)}).(*fake.Templates)
				tpl.Build(context.Background(), spec.TemplatePlan{Hash: s.TemplateHash()})
			}
			h.up("backend")
			ctx := context.Background()

			run, err := h.b.OpenTab(ctx, wire.TabParams{Agent: "backend", Label: "count", Command: cmd, By: "backend"})
			if err != nil {
				t.Fatal(err)
			}
			full, inner := h.blockArgvOf(t, run.ID)
			if !slices.Contains(full[:slices.Index(full, "--")], "--keep-open") {
				t.Errorf("an agent's command tab isn't kept when it ends: %q", full)
			}
			want := spec.LoginCommand(cmd)
			if c.name == "host" {
				want = spec.HostTab(filepath.Join(h.root, "backend"), cmd)
				if !slices.Equal(inner, want) {
					t.Errorf("host tab = %q, want %q", inner, want)
				}
			} else if j := strings.Join(inner, " "); !strings.HasPrefix(j, c.head) || !slices.Equal(inner[len(inner)-len(want):], want) {
				t.Errorf("tab = %q, want it to end in %q", inner, want)
			}
			// On Windows a host tab runs argv as it is, through agentyard
			// guest launch, which prints the line first (spec.HostTab).
			winHost := c.name == "host" && runtime.GOOS == "windows"
			if winHost {
				if i := slices.Index(inner, "--echo"); i < 0 || inner[i+1] != spec.ShownLine(cmd) || !slices.Equal(inner[len(inner)-len(cmd):], cmd) {
					t.Errorf("the line printed and the argv run: %q", inner)
				}
			} else if inner[len(inner)-2] != spec.CommandLine(cmd) || inner[len(inner)-1] != spec.ShownLine(cmd) {
				t.Errorf("the line run and printed: %q", inner[len(inner)-2:])
			}

			sh, err := h.b.OpenTab(ctx, wire.TabParams{Agent: "backend", By: "backend"})
			if err != nil {
				t.Fatal(err)
			}
			full, inner = h.blockArgvOf(t, sh.ID)
			if slices.Contains(full, "--keep-open") {
				t.Errorf("a shell tab is kept after its shell exits: %q", full)
			}
			if winHost {
				if want := spec.HostTab(filepath.Join(h.root, "backend"), nil); !slices.Equal(inner, want) {
					t.Errorf("shell tab = %q, want %q", inner, want)
				}
			} else if !slices.Equal(inner[len(inner)-len(spec.LoginShell):], spec.LoginShell) {
				t.Errorf("shell tab = %q", inner)
			}

			// A person's command (agentyard shell, windows:) runs the same
			// way, and goes when it ends, as before.
			o, err := h.b.OpenWindow("backend", WindowSpec{Label: "dev", Command: []string{"npm", "run", "dev"}})
			if err != nil {
				t.Fatal(err)
			}
			full, _ = h.rex.BlockArgv(o.Block.ID)
			shown := full[len(full)-1] == "npm run dev"
			if winHost {
				i := slices.Index(full, "--echo")
				shown = i >= 0 && full[i+1] == "npm run dev" && slices.Equal(full[len(full)-3:], []string{"npm", "run", "dev"})
			}
			if slices.Contains(full, "--keep-open") || !shown {
				t.Errorf("a person's command tab: %q", full)
			}
		})
	}
}

// blockArgvOf is the rex argv of the tab's block, and its command after --.
func (h *harness) blockArgvOf(t *testing.T, tab string) (full, cmd []string) {
	t.Helper()
	sid, _, err := h.rex.FindSession(context.Background(), "backend")
	if err != nil {
		t.Fatal(err)
	}
	wins, err := h.rex.Layout(context.Background(), sid)
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range wins {
		if w.ID == tab && len(w.Blocks) == 1 {
			full, _ = h.rex.BlockArgv(w.Blocks[0])
			return full, cmdAfterDashes(t, h.rex, w.Blocks[0])
		}
	}
	t.Fatalf("no tab %s", tab)
	return nil, nil
}

// agentyard's own command (a reopened tab's note shell) runs as it is.
func TestRawWindowRunsAsItIs(t *testing.T) {
	h := newHarness(t)
	h.up("backend")
	raw := []string{"/bin/sh", "-c", "printf hi; exec /bin/bash -l"}
	o, err := h.b.OpenWindow("backend", WindowSpec{Label: "x", Command: raw, Raw: true, By: "backend"})
	if err != nil {
		t.Fatal(err)
	}
	full, _ := h.rex.BlockArgv(o.Block.ID)
	if !slices.Equal(full[len(full)-len(raw):], raw) || slices.Contains(full, "--keep-open") {
		t.Errorf("raw window = %q", full)
	}
}
