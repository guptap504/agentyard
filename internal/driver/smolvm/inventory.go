package smolvm

import (
	"github.com/guptap504/agentyard/internal/flock"

	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// What agentyard knows about smolvm's own files, for disk accounting and
// `agentyard clean` (smolvm 1.41, read from its source; the same in 1.42):
//
//   - A machine's data (its disks) is <cache>/vms/<first 8 bytes of
//     SHA-256(name), hex>.
//   - On macOS, `machine create --from X.smolmachine` prepares a storage
//     seed once per pack, in <cache>/vms/_pack-storage-seeds/
//     v<format>-<artifact>-<size>/, where artifact is the SHA-256 of the
//     .smolmachine file. seed.json repeats it. .digests/<key> caches that
//     digest, keyed by the SHA-256 of the file's identity (dev, inode,
//     size, mtime, ctime) printed as a Rust array. Machines are APFS clones
//     of a seed, so removing one doesn't affect them.

// Folder is one host folder shared into a machine.
type Folder struct {
	Host  string `json:"host"`
	Guest string `json:"guest"`
	Mode  string `json:"mode"`
}

// MachineInfo is `machine ls --json` with the fields disk accounting needs.
type MachineInfo struct {
	Name    string            `json:"name"`
	State   string            `json:"state"`
	Labels  map[string]string `json:"labels"`
	Folders []Folder          `json:"shared_folders"`
}

// Running reports whether the machine runs.
func (m MachineInfo) Running() bool { return m.State == "running" }

// Machines lists every machine smolvm knows, with its labels and shared
// folders.
func (c *CLI) Machines(ctx context.Context) ([]MachineInfo, error) {
	out, err := c.run(ctx, 2, []string{"machine", "ls", "--json"}, nil)
	if errors.Is(err, ErrNoSmolvm) {
		return nil, nil // never installed: no machines
	}
	if err != nil {
		return nil, err
	}
	var ms []MachineInfo
	if err := json.Unmarshal(out, &ms); err != nil {
		return nil, fmt.Errorf("smolvm machine ls: %w", err)
	}
	return ms, nil
}

// CacheDir is smolvm's cache dir (…/smolvm), where machine disks and
// storage seeds live: the user cache dir (~/Library/Caches on macOS,
// $XDG_CACHE_HOME or ~/.cache on Linux, %LOCALAPPDATA% on Windows) plus
// smolvm, or under $SMOLVM_DATA_DIR when that moves smolvm's state.
func CacheDir() string {
	if d := os.Getenv("SMOLVM_DATA_DIR"); d != "" {
		return dataDirCache(d, runtime.GOOS)
	}
	d, err := os.UserCacheDir()
	if err != nil {
		return ""
	}
	return filepath.Join(d, "smolvm")
}

// dataDirCache is smolvm's cache dir when $SMOLVM_DATA_DIR is d: smolvm
// takes d as the home its user dirs are under (seen with 1.42), so its
// cache is d/Library/Caches/smolvm on macOS and d/.cache/smolvm on Linux.
// Windows' layout isn't checked yet: d/smolvm, as before.
func dataDirCache(d, goos string) string {
	switch goos {
	case "darwin":
		return filepath.Join(d, "Library", "Caches", "smolvm")
	case "linux":
		return filepath.Join(d, ".cache", "smolvm")
	}
	return filepath.Join(d, "smolvm")
}

// VMDir is where smolvm keeps the named machine's disks.
func VMDir(cache, name string) string {
	sum := sha256.Sum256([]byte(name))
	return filepath.Join(cache, "vms", hex.EncodeToString(sum[:8]))
}

// SeedsDir is smolvm's macOS storage-seed cache.
func SeedsDir(cache string) string { return filepath.Join(cache, "vms", "_pack-storage-seeds") }

// Seed is one storage seed.
type Seed struct {
	Dir      string // its directory
	Artifact string // SHA-256 of the .smolmachine it was made from
}

// Seeds lists the storage seeds in cache. No seed dir (Linux, or no pack
// imported yet) is no seeds.
func Seeds(cache string) ([]Seed, error) {
	root := SeedsDir(cache)
	ents, err := os.ReadDir(root)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []Seed
	for _, e := range ents {
		if !e.IsDir() || !strings.HasPrefix(e.Name(), "v") {
			continue
		}
		dir := filepath.Join(root, e.Name())
		var meta struct {
			Artifact string `json:"artifact"`
		}
		b, err := os.ReadFile(filepath.Join(dir, "seed.json"))
		if err == nil && json.Unmarshal(b, &meta) == nil && meta.Artifact != "" {
			out = append(out, Seed{Dir: dir, Artifact: meta.Artifact})
			continue
		}
		// No seed.json yet (being prepared) or unreadable: the name still
		// carries the artifact.
		if parts := strings.SplitN(e.Name(), "-", 3); len(parts) == 3 && len(parts[1]) == 64 {
			out = append(out, Seed{Dir: dir, Artifact: parts[1]})
		}
	}
	return out, nil
}

// SeedArtifact is the artifact digest smolvm recorded for the pack at
// path, from .digests, without reading the pack. ok is false if smolvm
// hasn't imported this file (as it is now) on this Mac.
func SeedArtifact(cache, path string) (digest string, ok bool) {
	key, err := DigestKey(path)
	if err != nil {
		return "", false
	}
	b, err := os.ReadFile(filepath.Join(SeedsDir(cache), ".digests", key))
	if err != nil {
		return "", false
	}
	d := strings.TrimSpace(string(b))
	if len(d) != 64 {
		return "", false
	}
	return d, true
}

// LockSeeds takes smolvm's seed-cache lock exclusively, as its own prune
// does, so no create is preparing or cloning a seed meanwhile. ok is false
// if smolvm holds it now.
func LockSeeds(cache string) (unlock func(), ok bool, err error) {
	f, err := os.OpenFile(filepath.Join(SeedsDir(cache), ".cache.lock"), os.O_RDWR|os.O_CREATE, 0o644)
	if err != nil {
		return nil, false, err
	}
	if err := flock.TryLock(f); err != nil {
		f.Close()
		if errors.Is(err, flock.ErrBusy) {
			return nil, false, nil
		}
		return nil, false, err
	}
	return func() { flock.Unlock(f); f.Close() }, true, nil
}

// DigestKey is the name of the file in .digests where smolvm caches the
// digest of the pack at path: the SHA-256 of its identity (dev, inode,
// size, mtime, ctime), printed as a Rust [u64; 7].
func DigestKey(path string) (string, error) {
	id, err := packIdentity(path)
	if err != nil {
		return "", err
	}
	key := sha256.Sum256([]byte(id))
	return hex.EncodeToString(key[:]), nil
}

// PrunePack drops a pack's unpacked copy from smolvm's cache (on Linux,
// vms/_shared/<id>; artifact is that id or the .smolmachine's path).
func (c *CLI) PrunePack(ctx context.Context, artifact string) error {
	_, err := c.run(ctx, 2, []string{"pack", "prune", "--artifact", artifact}, nil)
	if errors.Is(err, ErrNoSmolvm) {
		return nil // no smolvm, no cache of its packs
	}
	return err
}
