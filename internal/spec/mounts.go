package spec

import (
	"errors"
	"fmt"
	"strings"
)

// MaxVMMounts is how many folders a smolvm microVM can share and still
// boot: smolvm 1.42 starts one with 11, and one with 12 exits during boot
// ("boot process exited (code 0) before the agent was ready").
const MaxVMMounts = 11

// OrchestratorWorkdir is an orchestrator's working directory: the agent
// user's home, since it has no project folder.
const OrchestratorWorkdir = "/home/agent"

// ErrTooManyFolders: the VM would share more folders than smolvm boots
// with. Retrying can't help; fewer folders can.
var ErrTooManyFolders = errors.New("too many shared folders for a microVM")

// checkMounts refuses a create argv with more than MaxVMMounts -v flags,
// saying where they come from and what to drop. Only reads: adds folders
// beyond the agent's own.
func checkMounts(s *Spec, argv []string) error {
	n := 0
	for _, a := range argv {
		if a == "-v" {
			n++
		}
	}
	if n <= MaxVMMounts {
		return nil
	}
	var reads []string
	for _, r := range s.Reads {
		if _, ok := s.ReadPaths[r]; ok {
			reads = append(reads, r)
		}
	}
	own := n - len(reads)
	return fmt.Errorf("%w: %s needs %d shared folders and a microVM starts with at most %d: it reads %d other projects (%s), each shared read-only, plus %d it always has. To start it, read at most %d other projects (reads: in mesh.yaml); it can still ask a peer about its project",
		ErrTooManyFolders, s.Address(), n, MaxVMMounts, len(reads), strings.Join(reads, ", "), own, MaxVMMounts-own)
}
