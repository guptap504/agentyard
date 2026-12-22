package smolvm

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/guptap504/agentyard/internal/disk"
)

func TestMachines(t *testing.T) {
	c, _ := newFake(map[string]reply{
		"machine ls": {out: `[{"name":"backend-agent","state":"stopped","labels":{"agentyard.agent":"backend"},"cpus":4,
			"shared_folders":[{"guest":"/state","host":"/h/.agentyard/state/backend","mode":"rw"}]},{"name":"x","state":"running","labels":{}}]`},
	})
	ms, err := c.Machines(context.Background())
	if err != nil || len(ms) != 2 || ms[0].Running() || !ms[1].Running() || ms[0].Folders[0].Host != "/h/.agentyard/state/backend" || ms[0].Labels["agentyard.agent"] != "backend" {
		t.Fatalf("machines = %+v, %v", ms, err)
	}
}

// A create with too little room fails before smolvm runs.
func TestCreatePreflight(t *testing.T) {
	c, f := newFake(nil)
	c.Disk = &disk.Check{Paths: []string{"/x"}, Free: func(string) (int64, error) { return 500_000_000, nil }}
	err := c.Create(context.Background(), []string{"smolvm", "machine", "create", "--name", "a-agent", "--from", "t.smolmachine"})
	var ns *disk.ErrNoSpace
	if !errors.As(err, &ns) || ns.What != "create VM a-agent" || len(f.calls) != 0 {
		t.Fatalf("create: %v, calls %v", err, f.calls)
	}
}

// The seed cache: seeds by their seed.json (or name), and the digest smolvm
// recorded for a pack, found by the pack's identity.
func TestSeeds(t *testing.T) {
	cache := t.TempDir()
	root := SeedsDir(cache)
	a, b := strings.Repeat("a", 64), strings.Repeat("b", 64)
	os.MkdirAll(filepath.Join(root, "v2-"+a+"-auto"), 0o755)
	os.WriteFile(filepath.Join(root, "v2-"+a+"-auto", "seed.json"), []byte(`{"format":2,"artifact":"`+a+`","storage_gib":20}`), 0o644)
	os.MkdirAll(filepath.Join(root, "v2-"+b+"-8"), 0o755) // being prepared: no seed.json yet
	os.MkdirAll(filepath.Join(root, ".pack-seed-123-x"), 0o755)
	os.WriteFile(filepath.Join(root, "v2-"+a+"-auto.lock"), nil, 0o644)
	seeds, err := Seeds(cache)
	if err != nil || len(seeds) != 2 || seeds[0].Artifact != a || seeds[1].Artifact != b {
		t.Fatalf("seeds = %+v, %v", seeds, err)
	}
	pack := filepath.Join(t.TempDir(), "t.smolmachine")
	os.WriteFile(pack, []byte("pack"), 0o644)
	if _, ok := SeedArtifact(cache, pack); ok {
		t.Error("an artifact for a pack smolvm never imported")
	}
	key, err := DigestKey(pack)
	if err != nil || len(key) != 64 {
		t.Fatal(key, err)
	}
	os.MkdirAll(filepath.Join(root, ".digests"), 0o755)
	os.WriteFile(filepath.Join(root, ".digests", key), []byte(a), 0o644)
	if d, ok := SeedArtifact(cache, pack); !ok || d != a {
		t.Errorf("artifact = %q %v", d, ok)
	}
	os.WriteFile(pack, []byte("changed"), 0o644) // a new identity: smolvm would hash it again
	if _, ok := SeedArtifact(cache, pack); ok {
		t.Error("artifact of a changed pack")
	}
	// As smolvm 1.41 names them (checked against a real cache dir).
	if got := filepath.ToSlash(VMDir("/c", "backend-agent")); got != "/c/vms/b01602efec2322c2" {
		t.Errorf("vm dir = %s", got)
	}
}

// With SMOLVM_DATA_DIR set, smolvm keeps its cache where a home's would be
// under it (smolvm 1.42 on macOS and Linux), not in <dir>/smolvm: disk
// checks and clean looked in a folder that never existed.
func TestCacheDirUnderDataDir(t *testing.T) {
	d := filepath.Join("x", "data")
	for goos, want := range map[string]string{
		"darwin":  filepath.Join(d, "Library", "Caches", "smolvm"),
		"linux":   filepath.Join(d, ".cache", "smolvm"),
		"windows": filepath.Join(d, "smolvm"),
	} {
		if got := dataDirCache(d, goos); got != want {
			t.Errorf("%s: %s, want %s", goos, got, want)
		}
	}
	t.Setenv("SMOLVM_DATA_DIR", d)
	if got := CacheDir(); got != dataDirCache(d, runtime.GOOS) {
		t.Errorf("CacheDir: %s", got)
	}
}
