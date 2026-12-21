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
// saying where they come from and what to drop. Only reads: and mounts: add folders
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
	var reads, mounts []string
	for _, r := range s.Reads {
		if _, ok := s.ReadPaths[r]; ok {
			reads = append(reads, r)
		}
	}
	for _, mt := range s.Mounts {
		mounts = append(mounts, mt.At)
	}
	own := n - len(reads) - len(mounts)
	var extra []string
	if len(reads) > 0 {
		extra = append(extra, fmt.Sprintf("it reads %d other projects (%s)", len(reads), strings.Join(reads, ", ")))
	}
	if len(mounts) > 0 {
		extra = append(extra, fmt.Sprintf("it has %d folders of yours (%s)", len(mounts), strings.Join(mounts, ", ")))
	}
	return fmt.Errorf("%w: %s needs %d shared folders and a microVM starts with at most %d: %s, plus %d it always has. To start it, share at most %d in all (reads: and mounts: in mesh.yaml, or Access in its settings); it can still ask a peer about its project",
		ErrTooManyFolders, s.Address(), n, MaxVMMounts, strings.Join(extra, " and "), own, MaxVMMounts-own)
}

// SplitVolume reads a -v HOST:GUEST[:ro][:uid=N,gid=N] value. A Windows
// host path keeps its drive letter (C:\code\x:/workspace), as smolvm
// reads it.
func SplitVolume(v string) (host, guest string, ro, ok bool) {
	drive := ""
	if len(v) > 2 && v[1] == ':' && (v[2] == '\\' || v[2] == '/') && ('a' <= v[0]|0x20 && v[0]|0x20 <= 'z') {
		drive, v = v[:2], v[2:]
	}
	host, rest, ok := strings.Cut(v, ":")
	if !ok {
		return "", "", false, false
	}
	guest, opts, _ := strings.Cut(rest, ":")
	for o := range strings.SplitSeq(opts, ":") {
		ro = ro || o == "ro"
	}
	return drive + host, guest, ro, true
}
