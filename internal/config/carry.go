package config

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"
)

// A mesh.yaml that leaves this computer in a backup (internal/backup), and
// comes in again, here or on another one.
//
// It leaves without secrets. mesh.yaml says where an API key is kept, never
// the key, but it has other places that take any text, and an MCP server's
// env is where its key goes. So every value of an env is left out that isn't
// plainly none (true, 8080), what's behind an MCP server's ? too, and
// anywhere else whatever looks like a key. What was left out is listed, so
// that the user can be told what to give again.
//
// Its paths under the home folder are written with ~, so that they follow a
// user's new name.

// removedMark stands where a secret was in a longer text.
const removedMark = "REMOVED"

// LeftOut is where in mesh.yaml something was left out: the keys that lead to
// it, a list's by number.
type LeftOut []string

func (l LeftOut) key() string { return strings.Join(l, "\x00") }

func (l LeftOut) String() string {
	if len(l) > 2 && (l[0] == "projects" || l[0] == "orchestrator" || l[0] == "scratch") {
		return l[1] + ": " + strings.Join(l[2:], ".")
	}
	return strings.Join(l, ".")
}

// CarryOut is data, the text of this computer's mesh.yaml, without its
// secrets and with ~ for home. file is what messages call it.
func CarryOut(file string, data []byte, home string) (out []byte, left []LeftOut, err error) {
	if _, err := ParseMesh(file, data, home); err != nil {
		return nil, nil, err
	}
	out, err = editTree(data, func(root *yaml.Node) (changed bool) {
		remote := remoteEntries(root)
		cleaned(root, func(at LeftOut, n *yaml.Node, clean string) {
			switch {
			case clean != n.Value:
				setText(n, clean)
				left, changed = append(left, slices.Clone(at)), true
			case at.isPath(remote, n.Value):
				if v := swapHome(n.Value, home, true); v != n.Value {
					n.Value, changed = v, true
				}
			}
		})
		return comments(root) || changed
	})
	if err == nil {
		_, err = ParseMesh(file, out, home)
	}
	if err != nil {
		return nil, nil, fmt.Errorf("a copy of %s without its keys isn't valid: %w", file, err)
	}
	return out, left, nil
}

// Moved is a path in mesh.yaml that can't be one on this computer (another
// system's), and what it's now.
type Moved struct {
	At       LeftOut
	Was, Now string
}

// CarryIn is data, a mesh.yaml that CarryOut made, for this computer. now is
// the one that's here (nil: none): what was left out comes from it where it
// has the same thing. still is what remains left out. second: the computer
// data is from goes on being used, so what machines know that one by isn't
// this one's.
func CarryIn(file string, data, now []byte, left []LeftOut, home string, second bool) (out []byte, still []LeftOut, moved []Moved, err error) {
	if root, err := parseDoc(file, data); err != nil {
		return nil, nil, nil, err
	} else if root != nil && root.Kind != yaml.MappingNode {
		return nil, nil, nil, fmt.Errorf("%s: expected a mapping, got %s", file, kindName(root))
	}
	type text struct{ is, clean string }
	have := map[string]text{}
	here, err := parseDoc(file, now)
	if err != nil {
		here = nil // it's broken, and replaced
	}
	cleaned(here, func(at LeftOut, n *yaml.Node, clean string) { have[at.key()] = text{n.Value, clean} })
	gone := map[string]bool{}
	for _, l := range left {
		gone[l.key()] = true
	}
	out, err = editTree(data, func(root *yaml.Node) (changed bool) {
		remote := remoteEntries(root)
		visit(root, nil, func(at LeftOut, n *yaml.Node) {
			if gone[at.key()] {
				if v := have[at.key()]; v.is != v.clean && v.clean == n.Value {
					setText(n, v.is)
					changed = true
				} else {
					still = append(still, slices.Clone(at))
				}
			}
			if !at.isPath(remote, n.Value) {
				return
			}
			v := n.Value
			if at[0] == "hosts" { // ssh expands ~ in some of its arguments only
				v = swapHome(v, home, false)
			} else if p, isFile := strings.CutPrefix(v, "file:"); p != "" {
				if _, err := ExpandPath(p, home); err != nil {
					v = "~/" + p[strings.LastIndexAny(p, `/\`)+1:]
					if isFile {
						v = "file:" + v
					}
					moved = append(moved, Moved{slices.Clone(at), n.Value, v})
				}
			}
			if v != n.Value {
				n.Value, changed = v, true
			}
		})
		if second {
			changed = asSecond(root, here) || changed
		}
		return changed
	})
	return out, still, moved, err
}

// asSecond takes out of root what other machines call the computer it's from:
// this one asks each for a name of its own (agentyard host add). here is this
// computer's mesh.yaml, whose self: it keeps.
func asSecond(root, here *yaml.Node) (changed bool) {
	hosts := resolve(mapValue(root, "hosts"))
	if hosts != nil && hosts.Kind == yaml.MappingNode {
		for i := 1; i < len(hosts.Content); i += 2 {
			if h := resolve(hosts.Content[i]); h.Kind == yaml.MappingNode {
				changed = deleteMapKey(h, "as") || changed
			}
		}
	}
	if mine := resolve(mapValue(here, "self")); mine != nil && mapValue(hosts, mine.Value) == nil {
		setMapValue(root, "self", scalar(mine.Value))
		return true
	}
	return deleteMapKey(root, "self") || changed
}

// ReplaceMeshFile writes data as the mesh.yaml at path, in turn with every
// other edit of it. fn gets what's there now (nil: nothing) and gives what's
// to be written; an error leaves the file as it is.
func ReplaceMeshFile(path string, fn func(now []byte) ([]byte, error)) error {
	return lockedEdit(path, func() error {
		_, was, err := readMesh(path)
		if err != nil {
			return err
		}
		out, err := fn(was)
		if err != nil || bytes.Equal(out, was) && was != nil {
			return err
		}
		return replaceMesh(path, was, out)
	})
}

// ReadMeshText is the text of the mesh.yaml at path, nil when there's none.
func ReadMeshText(path string) ([]byte, error) {
	b, err := ReadMeshFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	return b, err
}

// editTree is data as fn changed its tree; as it was, byte for byte, when fn
// says that it changed nothing.
func editTree(data []byte, fn func(root *yaml.Node) bool) ([]byte, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, err
	}
	if doc.Kind == 0 || len(doc.Content) == 0 || !fn(doc.Content[0]) {
		return data, nil
	}
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := errors.Join(enc.Encode(&doc), enc.Close()); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// visit calls fn for every text in n, with the keys that lead to it. An alias
// isn't followed: what it stands for is visited where it's written.
func visit(n *yaml.Node, at LeftOut, fn func(LeftOut, *yaml.Node)) {
	if n == nil {
		return
	}
	switch n.Kind {
	case yaml.ScalarNode:
		if len(at) > 0 && n.Tag != "!!null" {
			fn(at, n)
		}
	case yaml.MappingNode:
		for i := 0; i+1 < len(n.Content); i += 2 {
			visit(n.Content[i+1], append(at, resolve(n.Content[i]).Value), fn)
		}
	case yaml.SequenceNode:
		for i, x := range n.Content {
			visit(x, append(at, strconv.Itoa(i)), fn)
		}
	}
}

func setText(n *yaml.Node, v string) {
	n.Value, n.Tag = v, "!!str"
	if v == "" {
		n.Style = yaml.DoubleQuotedStyle
	}
}

// remoteEntries are the keys of the projects on other machines, whose folders
// aren't this one's.
func remoteEntries(root *yaml.Node) map[string]bool {
	out := map[string]bool{}
	ps := resolve(mapValue(root, "projects"))
	if ps == nil || ps.Kind != yaml.MappingNode {
		return out
	}
	for i := 0; i+1 < len(ps.Content); i += 2 {
		k := resolve(ps.Content[i]).Value
		h := resolve(mapValue(ps.Content[i+1], "host"))
		out[k] = strings.Contains(k, "@") || h != nil && h.Value != LocalHost
	}
	return out
}

// isPath says whether v, what's at l, is or has a path on this computer.
func (l LeftOut) isPath(remote map[string]bool, v string) bool {
	last := l[len(l)-1]
	switch {
	case slices.Contains(l, "mcp"): // the sandbox's
		return false
	case l[0] == "hosts":
		return len(l) == 4 && l[2] == "ssh_args"
	case (last == "api_key" || last == "token") && strings.HasPrefix(v, "file:"):
		return true // also of an agent elsewhere: its key is kept here
	case l[0] == "projects" && remote[l[1]]:
		return false
	case last == "path":
		return l[0] == "projects" && len(l) == 3 || len(l) == 5 && l[2] == "mounts"
	}
	return false
}

// swapHome writes ~ for home where a path starts in v (after file:, or an
// option's =), or the other way round.
func swapHome(v, home string, out bool) string {
	start := 0
	switch {
	case strings.HasPrefix(v, "file:"):
		start = len("file:")
	case strings.HasPrefix(v, "/"), strings.HasPrefix(v, "~"), IsWindowsPath(v):
	case strings.Contains(v, "="):
		start = strings.IndexByte(v, '=') + 1
	case strings.HasPrefix(v, "-") && len(v) > 2:
		start = 2 // -i/home/me/key
	}
	head, p := v[:start], v[start:]
	if out {
		return head + AbbrevPath(p, home)
	}
	if p == "~" || strings.HasPrefix(p, "~/") {
		if abs, err := ExpandPath(p, home); err == nil {
			return head + abs
		}
	}
	return v
}

// ---- secrets

var (
	// harmless are the values of an env that can't be a secret.
	harmless = regexp.MustCompile(`(?i)^(|true|false|yes|no|on|off|debug|info|warn|error|\d{1,5})$`)

	// secretName is in the name of what's secret.
	secretName = `[\w.-]*(?:key|token|secret|passw(?:or)?d|passwd|credential)s?`

	// Each has the secret itself as its last group.
	secretTexts = []*regexp.Regexp{
		regexp.MustCompile(`(?s)()(-----BEGIN [A-Z ]*PRIVATE KEY-----.*?(?:-----END [A-Z ]*PRIVATE KEY-----|$))`),
		// https://token@host, https://me:password@host
		regexp.MustCompile(`(://)([^/\s:@"']{20,})@`),
		regexp.MustCompile(`(://[^/\s:@"']*:)([^/\s@"']+)@`),
		// As the services write theirs.
		regexp.MustCompile(`()\b((?:sk|pk|rk)[-_][\w-]{16,}|gh[a-z]_\w{16,}|github_pat_\w{16,}|glpat-[\w-]{16,}|xox[a-z]-[\w-]{10,}|(?:AKIA|ASIA)[0-9A-Z]{16}|AIza[\w-]{30,}|ya29\.[\w-]{16,}|npm_\w{30,}|hf_\w{20,}|eyJ[\w-]{10,}\.[\w-]+(?:\.[\w-]*)?)`),
		regexp.MustCompile(`(?i)(\b(?:bearer|basic)\s+)([\w.~+/=-]{8,})`),
		// API_KEY=…, --token=…, ?key=…; and --token …
		regexp.MustCompile(`(?i)(` + secretName + `=["']?)([^\s"'&,;]{3,})`),
		regexp.MustCompile(`(?i)(\B--?` + secretName + `\s+["']?)([^\s"'&,;-][^\s"'&,;]{2,})`),
		// api_key: …, where it isn't a word of a sentence.
		regexp.MustCompile(`(?i)(` + secretName + `["']?\s*:\s*["']?)([^\s"'&,;]{4,})`),
	}
	secretFlag = regexp.MustCompile(`(?i)^--?` + secretName + `$`)
	reference  = regexp.MustCompile(`^(?:keychain|env|file|machine):|^\$|^<|^` + removedMark)
	digit      = regexp.MustCompile(`\d`)
	// longPart is a part of an MCP server's address or arguments that reads
	// as a key: some services have it in the path.
	longPart = regexp.MustCompile(`[\w-]{24,}`)
)

// cleaned calls fn for every text under root, with what it is without
// secrets.
func cleaned(root *yaml.Node, fn func(at LeftOut, n *yaml.Node, clean string)) {
	list, flag := "", false // the list the last text is in, and whether it names a secret: ["--token", "…"]
	visit(root, nil, func(at LeftOut, n *yaml.Node) {
		clean, in := withoutSecrets(at, n.Value), at[:len(at)-1].key()
		if flag && in == list && !reference.MatchString(n.Value) && !strings.HasPrefix(n.Value, "-") {
			clean = removedMark
		}
		list, flag = in, secretFlag.MatchString(n.Value)
		fn(at, n, clean)
	})
}

// withoutSecrets is v, what's at l, less what is or may be secret.
func withoutSecrets(l LeftOut, v string) string {
	i := slices.Index(l, "mcp")
	if last := l[len(l)-1]; i < 0 && (l[0] == "a2a" && last == "token" || last == "api_key") {
		return v // where a key is kept: the parser takes nothing else
	}
	if i >= 0 && len(l) > i+2 {
		switch l[i+2] {
		case "env":
			if harmless.MatchString(v) {
				return v
			}
			return ""
		case "url":
			v, _, _ = strings.Cut(v, "?")
		}
		v = longPart.ReplaceAllStringFunc(v, func(p string) string {
			if len(digit.FindAllString(p, 3)) < 3 {
				return p
			}
			return removedMark
		})
	}
	return scrub(v)
}

// scrub is text with what looks like a secret in it replaced.
func scrub(text string) string {
	for i, re := range secretTexts {
		prose := i == len(secretTexts)-1
		text = re.ReplaceAllStringFunc(text, func(m string) string {
			g := re.FindStringSubmatchIndex(m)
			secret := m[g[4]:g[5]]
			if reference.MatchString(secret) || prose && !digit.MatchString(secret) && len(secret) < 20 {
				return m
			}
			return m[:g[4]] + removedMark + m[g[5]:]
		})
	}
	return text
}

// comments scrubs those under n.
func comments(n *yaml.Node) (changed bool) {
	for _, c := range []*string{&n.HeadComment, &n.LineComment, &n.FootComment} {
		if s := scrub(*c); s != *c {
			*c, changed = s, true
		}
	}
	for _, x := range n.Content {
		changed = comments(x) || changed
	}
	return changed
}
