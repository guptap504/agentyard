// The build ID names the agentyard binary that's running: the first 12 hex
// digits of its executable's SHA-256. The daemon reports its own, so a
// command or the UI from a newer build can tell it talks to an older daemon
// (which may not know a newer mesh.yaml key) and say to restart it.

package update

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"sync"
)

// BuildID is this process's build ID ("" if its executable can't be read).
var BuildID = sync.OnceValue(func() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	return BuildIDOf(exe)
})

// BuildIDOf is the build ID of the binary at path ("" if it can't be read): the
// GUI asks it of the agentyard it ships with, which is what its daemon runs.
func BuildIDOf(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return ""
	}
	return hex.EncodeToString(h.Sum(nil))[:12]
}
