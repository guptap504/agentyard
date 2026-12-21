package daemon

import (
	"context"
	"encoding/json"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/broker"
	"github.com/guptap504/agentyard/internal/canvas"
	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/control"
	"github.com/guptap504/agentyard/internal/driver/fake"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/spec"
)

// The app reads and saves an agent's canvas through the control socket,
// and hears of the agent's writes as progress events.
func TestCanvasThroughTheDaemon(t *testing.T) {
	root := t.TempDir()
	os.MkdirAll(filepath.Join(root, "backend"), 0o755)
	yaml := []byte("projects:\n  backend: { path: " + root + "/backend }\n")
	m, err := config.ParseMesh("mesh.yaml", yaml, "/home/me")
	if err != nil {
		t.Fatal(err)
	}
	specs, _ := spec.ResolveAll(m)
	tpl := fake.NewTemplates()
	for _, s := range specs {
		tpl.Build(context.Background(), spec.TemplatePlan{Hash: s.TemplateHash()})
	}
	hub := &progress.Hub{}
	state := t.TempDir()
	// The control socket reloads mesh.yaml before each call.
	if err := os.WriteFile(config.MeshFile(state), yaml, 0o600); err != nil {
		t.Fatal(err)
	}
	b, err := broker.New(broker.Config{Dir: state, Mesh: m, VM: fake.NewVM(), Rex: fake.NewRex(), Templates: tpl, Harness: &fake.Harness{}, Progress: hub})
	if err != nil {
		t.Fatal(err)
	}
	if err := b.Start(); err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	d := &Daemon{Broker: b, hub: hub, o: Options{Dir: state, UserHome: "/home/me"}, quit: func() {}, started: time.Now(), log: slog.New(slog.DiscardHandler)}
	sock, err := os.MkdirTemp("", "smcv") // short: unix socket paths are capped
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(sock)
	ln, err := net.Listen("unix", control.SocketPath(sock))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go control.Serve(ctx, ln, d)
	c, err := control.Dial(ctx, sock)
	if err != nil {
		t.Fatal(err)
	}

	// A stopped agent's canvas can be opened: it's empty.
	sc, err := c.Canvas(ctx, control.CanvasParams{Action: control.CanvasLoad, Agent: "backend"})
	if err != nil || sc.Version != 0 || !strings.Contains(string(sc.Scene), `"elements":[]`) {
		t.Fatalf("load = %+v, %v", sc, err)
	}
	if _, err := c.Canvas(ctx, control.CanvasParams{Action: control.CanvasLoad, Agent: "nope"}); err == nil {
		t.Error("a canvas for no agent")
	}

	// The agent draws; the app hears of it, with what it did.
	events, stop := hub.Subscribe([]string{"backend"})
	defer stop()
	if _, err := b.Call(ctx, "backend", "canvas_write", json.RawMessage(`{"mermaid":"flowchart LR\n web[Web] --> api[API]"}`), nil); err != nil {
		t.Fatal(err)
	}
	select {
	case e := <-events:
		if e.Op != progress.OpCanvas || e.Msg != "drew 2 shapes and 1 arrow on its canvas" {
			t.Errorf("event %s %q", e.Op, e.Msg)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no canvas event")
	}

	// The app saves its copy with the user's change, and gets the merge.
	sc, err = c.Canvas(ctx, control.CanvasParams{Action: control.CanvasLoad, Agent: "backend"})
	if err != nil {
		t.Fatal(err)
	}
	app, err := canvas.Parse(sc.Scene)
	if err != nil {
		t.Fatal(err)
	}
	app.Elements = append(app.Elements, canvas.Element{"id": "mine", "type": "rectangle", "x": 0.0, "y": 400.0, "width": 50.0, "height": 50.0, "version": 1.0, "versionNonce": 7.0})
	els, _ := json.Marshal(app.Elements)
	sc, err = c.Canvas(ctx, control.CanvasParams{Action: control.CanvasSave, Agent: "backend", Elements: els,
		Files: json.RawMessage(`{"f1":{"id":"f1","mimeType":"image/svg+xml","dataURL":"data:image/svg+xml;base64,PHN2Zz4="}}`)})
	if err != nil {
		t.Fatal(err)
	}
	merged, _ := canvas.Parse(sc.Scene)
	if _, ok := merged.Get("mine"); !ok {
		t.Error("the user's shape wasn't saved")
	}
	if _, ok := merged.Get("api"); !ok {
		t.Error("the agent's shape was lost")
	}
	if len(merged.Files) != 0 {
		t.Errorf("an SVG file was saved: %v", merged.Files)
	}
	// The agent reads the user's shape.
	r, err := b.Call(ctx, "backend", "canvas_read", nil, nil)
	if err != nil || !strings.Contains(r.(broker.CanvasReadResult).Text, "rectangle mine") {
		t.Errorf("read = %v, %v", r, err)
	}

	// Whatever the guest wrote into the file itself is made safe to show.
	file := filepath.Join(state, "state", "backend", canvas.File)
	os.WriteFile(file, []byte(`{"type":"excalidraw","version":2,"elements":[{"id":"x","type":"embeddable","link":"javascript:alert(1)","version":1}]}`), 0o600)
	sc, err = c.Canvas(ctx, control.CanvasParams{Action: control.CanvasLoad, Agent: "backend"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(sc.Scene), "javascript") || strings.Contains(string(sc.Scene), "embeddable") || len(sc.Notes) == 0 {
		t.Errorf("shown: %s (notes %v)", sc.Scene, sc.Notes)
	}
}
