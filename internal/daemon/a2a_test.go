package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/guptap504/agentyard/internal/a2a"
)

// The endpoint follows mesh.yaml: adding a2a: starts it (generating the
// token), status shows it, removing the section stops it.
func TestA2AFollowsMesh(t *testing.T) {
	root := t.TempDir()
	os.MkdirAll(filepath.Join(root, "backend"), 0o755)
	base := "projects:\n  backend: { path: " + root + "/backend }\n"
	d, path := fakeDaemon(t, base)
	ctx := context.Background()
	stop := d.startA2A(ctx)
	defer stop()
	if d.Info().A2A != nil {
		t.Fatal("a2a on without a section")
	}

	rewrite(t, path, base+"a2a:\n  listen: 127.0.0.1:0\n  clients:\n    webtool: { peers: [backend] }\n")
	d.ReloadConfig()
	d.syncA2A(ctx)
	info := d.Info().A2A
	if info == nil || !info.Serving || !strings.HasPrefix(info.URL, "http://127.0.0.1:") || info.Clients[0] != "http:webtool" {
		t.Fatalf("a2a info = %+v", info)
	}
	tok, err := os.ReadFile(a2a.TokenFile(d.o.Dir))
	if err != nil {
		t.Fatalf("no generated token: %v", err)
	}
	req, _ := http.NewRequest("GET", info.URL+"/.well-known/agent-card.json", nil)
	req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(string(tok)))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var card struct {
		Skills []struct{ ID string } `json:"skills"`
	}
	json.NewDecoder(resp.Body).Decode(&card)
	resp.Body.Close()
	if resp.StatusCode != 200 || len(card.Skills) != 1 || card.Skills[0].ID != "backend" {
		t.Errorf("card = %d %+v", resp.StatusCode, card)
	}

	rewrite(t, path, base)
	d.ReloadConfig()
	d.syncA2A(ctx)
	if d.Info().A2A != nil {
		t.Error("a2a still on after the section was removed")
	}
	if _, err := http.Get(info.URL + "/"); err == nil {
		t.Error("the old listener still answers")
	}
}
