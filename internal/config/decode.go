package config

import (
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"
)

// PosError is a config error at a position in a file. Error() reads
// "file:line:col: message", the form editors and terminals link to.
type PosError struct {
	File      string
	Line, Col int
	Msg       string
}

func (e *PosError) Error() string {
	switch {
	case e.Line == 0:
		return fmt.Sprintf("%s: %s", e.File, e.Msg)
	case e.Col == 0:
		return fmt.Sprintf("%s:%d: %s", e.File, e.Line, e.Msg)
	}
	return fmt.Sprintf("%s:%d:%d: %s", e.File, e.Line, e.Col, e.Msg)
}

// decoder walks a yaml.Node tree, collecting positioned errors and
// warnings instead of stopping at the first one.
type decoder struct {
	file  string // as shown in messages
	errs  []error
	warns []string
}

func (d *decoder) errorf(n *yaml.Node, format string, args ...any) {
	e := &PosError{File: d.file, Msg: fmt.Sprintf(format, args...)}
	if n != nil {
		e.Line, e.Col = n.Line, n.Column
	}
	d.errs = append(d.errs, e)
}

func (d *decoder) warnf(n *yaml.Node, format string, args ...any) {
	w := &PosError{File: d.file, Msg: fmt.Sprintf(format, args...)}
	if n != nil {
		w.Line, w.Col = n.Line, n.Column
	}
	d.warns = append(d.warns, w.Error())
}

func (d *decoder) err() error { return errors.Join(d.errs...) }

var yamlLineErr = regexp.MustCompile(`^yaml: line (\d+): (.*)$`)

// parseDoc parses YAML text into its document's root node (nil for an empty
// document) and rewrites the parser's "yaml: line N: …" into file:N: ….
func parseDoc(file string, data []byte) (*yaml.Node, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		msg := err.Error()
		if m := yamlLineErr.FindStringSubmatch(msg); m != nil {
			line, _ := strconv.Atoi(m[1])
			return nil, &PosError{File: file, Line: line, Msg: m[2]}
		}
		return nil, &PosError{File: file, Msg: strings.TrimPrefix(msg, "yaml: ")}
	}
	if doc.Kind == 0 || len(doc.Content) == 0 {
		return nil, nil
	}
	return doc.Content[0], nil
}

func resolve(n *yaml.Node) *yaml.Node {
	for n != nil && n.Kind == yaml.AliasNode {
		n = n.Alias
	}
	return n
}

func isNull(n *yaml.Node) bool {
	n = resolve(n)
	return n == nil || (n.Kind == yaml.ScalarNode && n.Tag == "!!null")
}

func kindName(n *yaml.Node) string {
	switch resolve(n).Kind {
	case yaml.MappingNode:
		return "a mapping"
	case yaml.SequenceNode:
		return "a list"
	case yaml.ScalarNode:
		return "a scalar"
	}
	return "an unexpected node"
}

// mapping calls fn for each key of a mapping node, in file order. It reports
// a non-mapping, non-string keys and duplicate keys. A null value counts as
// an empty mapping.
func (d *decoder) mapping(n *yaml.Node, what string, fn func(key string, k, v *yaml.Node)) {
	n = resolve(n)
	if isNull(n) {
		return
	}
	if n.Kind != yaml.MappingNode {
		d.errorf(n, "%s: expected a mapping, got %s", what, kindName(n))
		return
	}
	seen := map[string]int{}
	for i := 0; i+1 < len(n.Content); i += 2 {
		k, v := resolve(n.Content[i]), n.Content[i+1]
		if k.Kind != yaml.ScalarNode {
			d.errorf(k, "%s: keys must be plain strings", what)
			continue
		}
		if line, dup := seen[k.Value]; dup {
			d.errorf(k, "%s: duplicate key %q (first at line %d)", what, k.Value, line)
			continue
		}
		seen[k.Value] = k.Line
		fn(k.Value, k, v)
	}
}

func (d *decoder) str(n *yaml.Node, what string) (string, bool) {
	n = resolve(n)
	if isNull(n) {
		d.errorf(n, "%s: missing value", what)
		return "", false
	}
	if n.Kind != yaml.ScalarNode {
		d.errorf(n, "%s: expected a string, got %s", what, kindName(n))
		return "", false
	}
	return n.Value, true
}

func (d *decoder) enum(n *yaml.Node, what string, allowed ...string) (string, bool) {
	s, ok := d.str(n, what)
	if !ok {
		return "", false
	}
	for _, a := range allowed {
		if s == a {
			return s, true
		}
	}
	d.errorf(n, "%s: %q is not one of %s", what, s, strings.Join(allowed, ", "))
	return "", false
}

func (d *decoder) int(n *yaml.Node, what string, min int) (int, bool) {
	n = resolve(n)
	s, ok := d.str(n, what)
	if !ok {
		return 0, false
	}
	v, err := strconv.Atoi(s)
	if err != nil || n.Tag != "!!int" {
		d.errorf(n, "%s: expected a whole number, got %q", what, s)
		return 0, false
	}
	if v < min {
		d.errorf(n, "%s: must be at least %d, got %d", what, min, v)
		return 0, false
	}
	return v, true
}

func (d *decoder) bool(n *yaml.Node, what string) (bool, bool) {
	n = resolve(n)
	s, ok := d.str(n, what)
	if !ok {
		return false, false
	}
	if n.Tag != "!!bool" {
		d.errorf(n, "%s: expected true or false, got %q", what, s)
		return false, false
	}
	return strings.EqualFold(s, "true"), true
}

// strList decodes a list of strings. A null value is an empty list.
func (d *decoder) strList(n *yaml.Node, what string) ([]string, bool) {
	n = resolve(n)
	if isNull(n) {
		return []string{}, true
	}
	if n.Kind != yaml.SequenceNode {
		d.errorf(n, "%s: expected a list, got %s", what, kindName(n))
		return nil, false
	}
	out := make([]string, 0, len(n.Content))
	ok := true
	for i, item := range n.Content {
		s, good := d.str(item, fmt.Sprintf("%s[%d]", what, i))
		if !good {
			ok = false
			continue
		}
		out = append(out, s)
	}
	return out, ok
}

// unknownKey reports a key that isn't allowed at this place, with a hint if
// the key belongs somewhere else or looks like a typo of an allowed one.
func (d *decoder) unknownKey(k *yaml.Node, what string, allowed []string, hint string) {
	msg := fmt.Sprintf("%s: unknown key %q", what, k.Value)
	switch {
	case hint != "":
		msg += ": " + hint
	case closest(k.Value, allowed) != "":
		msg += fmt.Sprintf(" (did you mean %q?)", closest(k.Value, allowed))
	default:
		sorted := append([]string(nil), allowed...)
		sort.Strings(sorted)
		msg += " (allowed: " + strings.Join(sorted, ", ") + ")"
	}
	d.errorf(k, "%s", msg)
}

// closest returns the allowed key within edit distance 2 of s, if any.
func closest(s string, allowed []string) string {
	best, bestD := "", 3
	for _, a := range allowed {
		if dist := editDistance(s, a); dist < bestD {
			best, bestD = a, dist
		}
	}
	return best
}

func editDistance(a, b string) int {
	prev := make([]int, len(b)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(a); i++ {
		cur := make([]int, len(b)+1)
		cur[0] = i
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
		}
		prev = cur
	}
	return prev[len(b)]
}
