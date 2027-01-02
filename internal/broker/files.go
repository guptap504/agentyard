package broker

import (
	"encoding/json"
	slash "path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/guptap504/agentyard/internal/audit"
	"github.com/guptap504/agentyard/internal/registry"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/state"
	"github.com/guptap504/agentyard/internal/wire"
)

// An agent and its subagents work in one folder. Each says which files it's
// changing (files_reserve), and the others are told when they ask for the
// same. Nothing stops one from writing a file all the same: it's an
// agreement, which their briefs tell them of.

const (
	// keptIdle is how long an agent that does nothing keeps its files.
	keptIdle = 5 * time.Minute
	// maxReserved is how many one may have: more is a folder.
	maxReserved = 100
)

// filesResult answers both tools.
type filesResult struct {
	Yours  []registry.Reserved `json:"yours"`
	Others []othersFile        `json:"others"`
	Note   string              `json:"note,omitempty"`
}

type othersFile struct {
	Agent string `json:"agent"`
	State string `json:"state"`
	registry.Reserved
}

func (b *Broker) filesCall(caller, method string, params json.RawMessage) (any, error) {
	var p wire.FilesParams
	if err := (&wire.Message{Method: method, Params: params}).DecodeParams(&p); err != nil {
		return nil, err
	}
	res, err := b.files(caller, method, p)
	b.publish()
	return res, err
}

func (b *Broker) files(caller, method string, p wire.FilesParams) (any, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	a := b.agents[caller]
	if a == nil {
		return nil, toolErr("no local agent %s", caller)
	}
	now := b.clk.Now()
	crew := b.crew(a)
	for _, o := range crew {
		b.lapse(o, now)
	}
	var paths []string
	for _, x := range p.Paths {
		f, err := b.fileOf(a, x)
		if err != nil {
			return nil, err
		}
		paths = append(paths, f)
	}
	var note string
	was := a.reserved
	if method == wire.MethodFilesRelease {
		if len(paths) == 0 {
			a.reserved = nil
		}
		for _, f := range paths {
			if !slices.ContainsFunc(a.reserved, func(r registry.Reserved) bool { return inside(r.Path, f) }) {
				return nil, toolErr("you haven't reserved %s: you have %s", f, listOr(pathsOf(was), "nothing"))
			}
			a.reserved = slices.DeleteFunc(slices.Clone(a.reserved), func(r registry.Reserved) bool { return inside(r.Path, f) })
		}
	} else if len(paths) > 0 {
		var taken []string
		for _, f := range paths {
			for _, o := range crew {
				for _, r := range o.reserved {
					if inside(f, r.Path) || inside(r.Path, f) {
						why := ""
						if r.Why != "" {
							why = ": " + r.Why
						}
						taken = append(taken, r.Path+" ("+o.addr+", "+string(b.liveOf(o, now).State)+", "+lately(now.Sub(r.Since))+why+")")
					}
				}
			}
		}
		if len(taken) > 0 {
			slices.Sort(taken)
			return nil, toolErr("nothing is reserved, as others have these: %s. Leave them alone: do something else first and ask for them again, or ask whoever has them with a2a_send_task", strings.Join(slices.Compact(taken), "; "))
		}
		for _, f := range paths {
			if slices.ContainsFunc(a.reserved, func(r registry.Reserved) bool { return inside(f, r.Path) }) {
				continue // it has it
			}
			a.reserved = slices.DeleteFunc(slices.Clone(a.reserved), func(r registry.Reserved) bool { return inside(r.Path, f) })
			a.reserved = append(a.reserved, registry.Reserved{Path: f, Why: oneLine(clean(p.Why), 120), Since: now})
		}
		if len(a.reserved) > maxReserved {
			a.reserved = was
			return nil, toolErr("that's more than %d: reserve the folder they're in", maxReserved)
		}
		if len(crew) == 0 {
			note = "Nobody else works in this folder, so you needn't reserve anything."
		}
	}
	if !slices.Equal(was, a.reserved) {
		a.rested = time.Time{}
		b.putLocked(keyAgent+a.addr, b.recordLocked(a))
		b.audit(audit.Entry{At: now, Kind: "files", Agent: caller, Detail: map[string]any{"reserved": pathsOf(a.reserved)}})
	}
	out := filesResult{Yours: slices.Clone(a.reserved), Others: []othersFile{}, Note: note}
	if out.Yours == nil {
		out.Yours = []registry.Reserved{}
	}
	for _, o := range crew {
		for _, r := range o.reserved {
			out.Others = append(out.Others, othersFile{o.addr, string(b.liveOf(o, now).State), r})
		}
	}
	return out, nil
}

// sameReserved leaves out since when: it's read anew from each card of another
// machine.
func sameReserved(a, b registry.Reserved) bool { return a.Path == b.Path && a.Why == b.Why }

func pathsOf(rs []registry.Reserved) (out []string) {
	for _, r := range rs {
		out = append(out, r.Path)
	}
	return out
}

// lately is how long it has had a file, for the agent that asked for it.
func lately(d time.Duration) string {
	if d < time.Minute {
		return "since just now"
	}
	return "for " + idleText(d.Truncate(time.Minute))
}

// fileOf is the file or folder an agent names, in its project's folder if
// it's there: its crew sees that at the same place. Callers hold mu.
func (b *Broker) fileOf(a *agent, name string) (string, error) {
	root, host := "/workspace", b.unisolated(a.spec)
	f := strings.TrimSpace(name)
	abs := slash.IsAbs(f)
	if host {
		root, abs = filepath.ToSlash(a.spec.Path), abs || filepath.IsAbs(f)
		f = filepath.ToSlash(f)
	}
	f = strings.TrimSuffix(strings.TrimSuffix(f, "/**"), "/*")
	switch {
	case f == "":
		return "", toolErr("an empty path: name a file or a folder (. is the whole project)")
	case strings.Contains(f, "*"):
		return "", toolErr("%s: name files and folders, not patterns. A folder is everything in it", name)
	case len(f) > 1000 || strings.ContainsFunc(f, func(r rune) bool { return r < ' ' }):
		return "", toolErr("that's no path")
	case a.spec.Kind != spec.KindProject && !abs:
		return "", toolErr("%s: you have no project, so give the full path", name)
	case !abs:
		f = root + "/" + f
	}
	f = slash.Clean(f)
	if a.spec.Kind == spec.KindProject && inside(f, root) {
		if f = strings.TrimPrefix(f[len(slash.Clean(root)):], "/"); f == "" {
			f = "."
		}
	}
	return f, nil
}

// inside reports whether f is dir or in it. Big and small letters are the
// same, as they are on a Mac and on Windows.
func inside(f, dir string) bool {
	if dir == "." {
		return !slash.IsAbs(f) && !filepath.IsAbs(f)
	}
	f, dir = strings.ToLower(f), strings.ToLower(slash.Clean(dir))
	return f == dir || strings.HasPrefix(f, strings.TrimSuffix(dir, "/")+"/")
}

// lapse takes the files back from an agent that does nothing: one that
// stopped, or has been idle for keptIdle. Callers hold mu.
func (b *Broker) lapse(a *agent, now time.Time) {
	if len(a.reserved) == 0 {
		return
	}
	switch b.liveOf(a, now).State {
	case state.Stopped:
		if a.relaunch || a.spawning || a.waiting {
			return
		}
	case state.Idle, state.Error, state.Unknown:
		if a.rested.IsZero() {
			a.rested = now
		}
		if now.Sub(a.rested) < keptIdle {
			return
		}
	default:
		a.rested = time.Time{}
		return
	}
	a.reserved, a.rested = nil, time.Time{}
	b.putLocked(keyAgent+a.addr, b.recordLocked(a))
}
