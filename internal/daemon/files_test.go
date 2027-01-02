package daemon

import (
	"context"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/broker"
	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/control"
	"github.com/guptap504/agentyard/internal/driver/fake"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/projectfs"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/testkit"
)

// testFilesOverTheLink is TestLinkedDaemons' part for the editor's file
// calls: A reads and writes y's folder on B over the link, by host and
// name or by address, and B keeps what it's asked inside y's folder.
// repo holds x's folder (on A) and y's (on B).
func testFilesOverTheLink(t *testing.T, ctx context.Context, a, b *Daemon, repo string) {
	t.Helper()
	os.WriteFile(filepath.Join(repo, "y", "notes.md"), []byte("# y\n"), 0o640)
	os.WriteFile(filepath.Join(repo, "x", "secret"), []byte("x's\n"), 0o600)
	for _, p := range []control.FileParams{{Host: "b", Agent: "y"}, {Agent: "y@b"}} {
		l, err := a.FileList(ctx, p)
		if err != nil || !hasEntry(l, "notes.md") || hasEntry(l, ".git") {
			t.Errorf("list %+v: %+v %v", p, l, err)
		}
		p.Path = "notes.md"
		r, err := a.FileRead(ctx, p)
		if err != nil || r.Content != "# y\n" {
			t.Fatalf("read %+v: %+v %v", p, r, err)
		}
		st, err := a.FileStat(ctx, p)
		if err != nil || !st.Exists || st.Size != 4 || !st.Mtime.Equal(r.Mtime) {
			t.Errorf("stat %+v: %+v %v", p, st, err)
		}
		w, err := a.FileWrite(ctx, control.FileWriteParams{FileParams: p, Content: "# y\n\nfrom a\n", Base: &r.Stat})
		if err != nil || w.Conflict || w.Size != 12 {
			t.Errorf("write %+v: %+v %v", p, w, err)
		}
		if fi, _ := os.Stat(filepath.Join(repo, "y", "notes.md")); testkit.UnixModes && fi.Mode().Perm() != 0o640 {
			t.Errorf("notes.md's mode after the write: %v", fi.Mode())
		}
		// The same base again: the file changed since, so it's refused.
		if w, err := a.FileWrite(ctx, control.FileWriteParams{FileParams: p, Content: "stale", Base: &r.Stat}); err != nil || !w.Conflict {
			t.Errorf("a stale write %+v: %+v %v", p, w, err)
		}
		os.WriteFile(filepath.Join(repo, "y", "notes.md"), []byte("# y\n"), 0o640)
	}
	// A file that's no text, in parts, and what isn't one.
	pic := []byte("\x89PNG\x00\xff\xfe and the rest")
	os.WriteFile(filepath.Join(repo, "y", "pic.png"), pic, 0o644)
	part := control.FilePartParams{FileParams: control.FileParams{Agent: "y@b", Path: "pic.png"}, Off: 4, Max: 3}
	if r, err := a.FilePart(ctx, part); err != nil || string(r.Data) != "\x00\xff\xfe" || r.Size != int64(len(pic)) || r.Dir {
		t.Errorf("a part: %+v %v", r, err)
	}
	part.Off, part.Max = 0, 0
	if r, err := a.FilePart(ctx, part); err != nil || !slices.Equal(r.Data, pic) {
		t.Errorf("all of it: %+v %v", r, err)
	}
	part.Path = ""
	if r, err := a.FilePart(ctx, part); err != nil || !r.Dir || !r.Exists {
		t.Errorf("the folder: %+v %v", r, err)
	}
	part.Path = "gone.png"
	if r, err := a.FilePart(ctx, part); err != nil || r.Exists {
		t.Errorf("one that isn't there: %+v %v", r, err)
	}
	part.Path = "../x/secret"
	if r, err := a.FilePart(ctx, part); err == nil {
		t.Errorf("a part of x's file: %+v", r)
	}
	if l, err := a.FileNames(ctx, control.FileParams{Agent: "y@b"}); err != nil || !slices.Contains(l.Files, "notes.md") || l.More {
		t.Errorf("names: %+v %v", l, err)
	}
	// Out of y's folder, over the link: x's folder is beside it.
	for _, path := range []string{"../x/secret", filepath.Join(repo, "x", "secret")} {
		if r, err := a.FileRead(ctx, control.FileParams{Host: "b", Agent: "y", Path: path}); err == nil {
			t.Errorf("read %s on b: %+v", path, r)
		}
		if _, err := a.FileWrite(ctx, control.FileWriteParams{Host: "b", Agent: "y", Path: path, Content: "pwned"}); err == nil {
			t.Errorf("wrote %s on b", path)
		}
	}
	if b, _ := os.ReadFile(filepath.Join(repo, "x", "secret")); string(b) != "x's\n" {
		t.Errorf("x's secret: %q", b)
	}
	// Locally, by name; x is A's own.
	if r, err := a.FileRead(ctx, control.FileParams{Agent: "x", Path: "secret"}); err != nil || r.Content != "x's\n" {
		t.Errorf("x on a: %+v %v", r, err)
	}
	// Not a host mesh.yaml has, nor y's on A; and B takes no hop on from
	// the link.
	if _, err := a.FileList(ctx, control.FileParams{Host: "nowhere", Agent: "y"}); err == nil {
		t.Error("a host mesh.yaml doesn't have")
	}
	if _, err := a.FileList(ctx, control.FileParams{Agent: "y"}); err == nil {
		t.Error("y read on a, where it isn't")
	}
	if _, err := b.filesFromLink(ctx, "a", control.MethodFileList, []byte(`{"agent":"x@a"}`)); err == nil {
		t.Error("b took a hop on")
	}
	if _, err := b.filesFromLink(ctx, "a", control.MethodFileList, []byte(`{"host":"a","agent":"x"}`)); err == nil {
		t.Error("b took a host from the link")
	}
	testSearchOverTheLink(t, ctx, a, b, repo)
}

func hasEntry(l control.FileList, name string) bool {
	for _, e := range l.Entries {
		if e.Name == name {
			return true
		}
	}
	return false
}

// The app reaches a stopped project's files through the control socket;
// an orchestrator has no folder.
func TestFilesThroughTheControlSocket(t *testing.T) {
	root := t.TempDir()
	os.MkdirAll(filepath.Join(root, "backend"), 0o755)
	os.WriteFile(filepath.Join(root, "backend", "main.go"), []byte("package main\n"), 0o644)
	yaml := []byte("projects:\n  backend: { path: " + filepath.ToSlash(root) + "/backend }\norchestrator:\n  lead: { coordinates: [backend] }\n")
	m, err := config.ParseMesh("mesh.yaml", yaml, "/home/me")
	if err != nil {
		t.Fatal(err)
	}
	specs, _ := spec.ResolveAll(m)
	tpl := fake.NewTemplates()
	for _, s := range specs {
		tpl.Build(context.Background(), spec.TemplatePlan{Hash: s.TemplateHash()})
	}
	state := t.TempDir()
	if err := os.WriteFile(config.MeshFile(state), yaml, 0o600); err != nil {
		t.Fatal(err)
	}
	vm := fake.NewVM()
	b, err := broker.New(broker.Config{Dir: state, Mesh: m, VM: vm, Rex: fake.NewRex(), Templates: tpl, Harness: &fake.Harness{}, Progress: &progress.Hub{}})
	if err != nil {
		t.Fatal(err)
	}
	if err := b.Start(); err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	d := &Daemon{Broker: b, hub: &progress.Hub{}, o: Options{Dir: state, UserHome: "/home/me"}, quit: func() {}, started: time.Now(), log: slog.New(slog.DiscardHandler)}
	sock := testkit.ShortDir(t)
	ln, err := net.Listen("unix", control.SocketPath(sock))
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	go control.Serve(ctx, ln, d)
	c, err := control.Dial(ctx, sock)
	if err != nil {
		t.Fatal(err)
	}
	p := control.FileParams{Agent: "backend", Path: "main.go"}
	r, err := c.FileRead(ctx, p)
	if err != nil || r.Content != "package main\n" {
		t.Fatalf("read: %+v %v", r, err)
	}
	w, err := c.FileWrite(ctx, control.FileWriteParams{FileParams: p, Content: "package main // saved\n", Base: &r.Stat})
	if err != nil || w.Conflict {
		t.Fatalf("write: %+v %v", w, err)
	}
	if st, err := c.FileStat(ctx, p); err != nil || st.Size != w.Size || !st.Mtime.Equal(w.Mtime) {
		t.Errorf("stat: %+v %v", st, err)
	}
	// Too large to send: refused with a reason, before it's sent (the
	// connection stays fine), by the client and by the daemon.
	huge := control.FileWriteParams{FileParams: p, Content: strings.Repeat("&", projectfs.MaxEncoded/6+1)}
	if _, err := c.FileWrite(ctx, huge); err == nil || !strings.Contains(err.Error(), "isn't saved: it's too large for the editor") {
		t.Errorf("a save too large to send: %v", err)
	}
	if _, err := d.FileWrite(ctx, huge); err == nil || !strings.Contains(err.Error(), "isn't saved") {
		t.Errorf("the daemon took a save too large to send: %v", err)
	}
	if r, err := c.FileRead(ctx, p); err != nil || r.Content != "package main // saved\n" {
		t.Errorf("after the refused save: %q %v", r.Content, err)
	}
	if l, err := c.FileList(ctx, control.FileParams{Agent: "backend"}); err != nil || !hasEntry(l, "main.go") {
		t.Errorf("list: %+v %v", l, err)
	}
	if _, err := c.FileList(ctx, control.FileParams{Agent: "lead"}); err == nil || !strings.Contains(err.Error(), "no project folder") {
		t.Errorf("an orchestrator's folder: %v", err)
	}
	testNoAgentHasTheAppsCalls(t, ctx, d, "backend")
	if _, err := c.FileRead(ctx, control.FileParams{Agent: "backend", Path: "../../etc/passwd"}); err == nil {
		t.Error("read out of the folder")
	}
	if _, err := c.FileList(ctx, control.FileParams{Agent: "nope"}); err == nil {
		t.Error("no such agent")
	}
	testSearchThroughTheControlSocket(t, ctx, c, filepath.Join(root, "backend"))
	// None of it started the agent.
	if live, _ := b.Live(ctx); live["backend"].State != "stopped" {
		t.Errorf("backend is %s", live["backend"].State)
	}
}
