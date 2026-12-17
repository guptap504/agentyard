package gitguard

import (
	"fmt"
	"sort"
	"strings"
)

// Change is one difference between two snapshots.
type Change struct {
	Kind string `json:"kind"` // layout, config or hook
	// Name is the layout item (.git, .git/commondir), the config key, or
	// the hook's path.
	Name string `json:"name"`
	Op   string `json:"op"`             // added, removed or changed
	File string `json:"file,omitempty"` // config: the file the key is in
	// Old and New are the values: a config key's values one per line, a
	// hook's "mode sha256", a layout item's contents. Diff gives them in
	// full; Truncated cuts them for logs and status.
	Old string `json:"old,omitempty"`
	New string `json:"new,omitempty"`
	// What is the change in words, without values: "set", "added",
	// "made executable".
	What string `json:"what"`
}

// Diff says what changed from old (the accepted snapshot) to new, in a
// stable order: layout first, then config keys, then hooks. A nil old is
// the empty snapshot.
func Diff(old, new *State) []Change {
	if old == nil {
		old = &State{}
	}
	if new == nil {
		new = &State{}
	}
	var out []Change
	layout := func(name, a, b, added, removed, changed string) {
		switch {
		case a == b:
		case a == "":
			out = append(out, Change{Kind: "layout", Name: name, Op: "added", New: b, What: added})
		case b == "":
			out = append(out, Change{Kind: "layout", Name: name, Op: "removed", Old: a, What: removed})
		default:
			out = append(out, Change{Kind: "layout", Name: name, Op: "changed", Old: a, New: b, What: changed})
		}
	}
	layout(".git", old.GitDir, new.GitDir, "created", "removed", "now points elsewhere")
	layout(".git file", old.GitFile, new.GitFile, "replaced the .git folder", "is a folder again", "changed")
	layout(".git/commondir", old.CommonDir, new.CommonDir, "set: git now reads config and hooks from there", "removed", "changed")

	type key struct{ file, key string }
	group := func(es []Entry) (map[key][]string, []key) {
		m := map[key][]string{}
		var order []key
		for _, e := range es {
			k := key{e.File, e.Key}
			if _, ok := m[k]; !ok {
				order = append(order, k)
			}
			m[k] = append(m[k], e.Value)
		}
		return m, order
	}
	om, oorder := group(old.Config)
	nm, norder := group(new.Config)
	keys := append([]key{}, oorder...)
	for _, k := range norder {
		if _, ok := om[k]; !ok {
			keys = append(keys, k)
		}
	}
	sort.SliceStable(keys, func(i, j int) bool {
		if keys[i].file != keys[j].file {
			return fileRank(keys[i].file) < fileRank(keys[j].file) || (fileRank(keys[i].file) == fileRank(keys[j].file) && keys[i].file < keys[j].file)
		}
		return keys[i].key < keys[j].key
	})
	for _, k := range keys {
		a, b := strings.Join(om[k], "\n"), strings.Join(nm[k], "\n")
		_, had := om[k]
		_, has := nm[k]
		c := Change{Kind: "config", Name: k.key, File: k.file, Old: a, New: b}
		switch {
		case had && has && a == b:
			continue
		case !had:
			c.Op, c.What = "added", "set"
		case !has:
			c.Op, c.What = "removed", "unset"
		default:
			c.Op, c.What = "changed", "changed"
		}
		if k.key == "(unreadable)" {
			c.What = map[string]string{"added": "git can't read it", "removed": "readable again", "changed": "still unreadable"}[c.Op]
		}
		out = append(out, c)
	}

	oh := map[string]Hook{}
	for _, h := range old.Hooks {
		oh[h.Path] = h
	}
	nh := map[string]Hook{}
	for _, h := range new.Hooks {
		nh[h.Path] = h
	}
	var paths []string
	for p := range oh {
		paths = append(paths, p)
	}
	for p := range nh {
		if _, ok := oh[p]; !ok {
			paths = append(paths, p)
		}
	}
	sort.Strings(paths)
	for _, p := range paths {
		a, had := oh[p]
		b, has := nh[p]
		c := Change{Kind: "hook", Name: p}
		if had {
			c.Old = hookValue(a)
		}
		if has {
			c.New = hookValue(b)
		}
		switch {
		case had && has && a == b:
			continue
		case !had:
			c.Op, c.What = "added", "added"
			switch {
			case !b.Exec:
				c.What = "added (not executable: git doesn't run it)"
			case !b.Runs():
				c.What = "added (not a hook name: git doesn't run it)"
			}
		case !has:
			c.Op, c.What = "removed", "removed"
		default:
			c.Op = "changed"
			switch {
			case a.Kind != b.Kind:
				c.What = "is now a " + b.Kind
			case a.SHA256 == b.SHA256 && a.Target == b.Target && !a.Exec && b.Exec:
				c.What = "made executable"
			case a.SHA256 == b.SHA256 && a.Target == b.Target && a.Exec && !b.Exec:
				c.What = "no longer executable"
			case a.SHA256 == b.SHA256 && a.Target == b.Target:
				c.What = "mode changed"
			case a.Exec != b.Exec && b.Exec:
				c.What = "changed and made executable"
			default:
				c.What = "changed"
			}
		}
		out = append(out, c)
	}
	return out
}

// fileRank puts the repo's own config first, then its config.worktree,
// then included files, then submodules.
func fileRank(f string) int {
	switch {
	case f == ".git/config":
		return 0
	case f == ".git/config.worktree":
		return 1
	case strings.HasPrefix(f, ".git/modules/"):
		return 3
	}
	return 2
}

func hookValue(h Hook) string {
	v := h.Kind + " " + h.Mode
	if h.Target != "" {
		v += " → " + h.Target
	}
	if h.SHA256 != "" {
		v += fmt.Sprintf(" sha256:%s (%d bytes)", h.SHA256[:12], h.Size)
	}
	return v
}

// Short is the change without values, for a status line: "core.fsmonitor
// set", "hooks/pre-commit added", "filter.x.clean set in .gitconfig.local".
func (c Change) Short() string {
	s := Printable(c.Name) + " " + c.What
	if c.Kind == "config" && c.File != "" && c.File != ".git/config" {
		s += " in " + Printable(c.File)
	}
	return s
}

// Printable is s with control characters shown as \xNN: key and file
// names come from the repo, and a terminal must not act on them.
func Printable(s string) string {
	if !strings.ContainsFunc(s, isControl) {
		return s
	}
	var b strings.Builder
	for _, r := range s {
		if isControl(r) {
			fmt.Fprintf(&b, "\\x%02x", r)
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

func isControl(r rune) bool { return r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0) }

// Truncated is the change with its values cut to n runes each, for the
// audit log and status: never the values in full.
func (c Change) Truncated(n int) Change {
	c.Old, c.New = Truncate(c.Old, n), Truncate(c.New, n)
	return c
}

// Summary is up to max changes' Short forms, joined by "; ", and how many
// more there are.
func Summary(cs []Change, max int) string {
	var parts []string
	for i, c := range cs {
		if max > 0 && i == max {
			parts = append(parts, fmt.Sprintf("and %d more", len(cs)-max))
			break
		}
		parts = append(parts, c.Short())
	}
	return strings.Join(parts, "; ")
}

// Names is each change's name, for the audit log.
func Names(cs []Change) []string {
	out := make([]string, 0, len(cs))
	for _, c := range cs {
		out = append(out, c.Name)
	}
	return out
}
