package config

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"
)

// Subagent is a named agent inside another one (its main agent): it has a
// harness, a model and a conversation of its own, and shares the main agent's
// folder, sandbox, logins and rules. It's in the main agent's mesh.yaml entry:
//
//	projects:
//	  web:
//	    path: ~/code/web
//	    subagents:
//	      review: { harness: codex, description: Reviews changes }
//
// Its address is web/review. It follows whatever it doesn't set, and may set
// nothing that would give it more than the main agent has.
type Subagent struct {
	Name      string
	Overrides Layer // of subagentKeys
	// Instances is how many tasks it works on at once, each in an instance of
	// its own: web/review, web/review#2 and so on. What's sent to web/review
	// goes to one that's free, and each task begins a new conversation. 0 and 1:
	// it's one agent, with one conversation.
	Instances int
	Line      int
}

// subagentKeys are the settings a subagent may have of its own.
var subagentKeys = []string{"harness", "model", "description", "instructions", "session", instancesKey}

const instancesKey = "instances"

// MaxSubagents is how many subagents an agent may have, and MaxInstances how
// many instances each of them.
const (
	MaxSubagents = 32
	MaxInstances = 16
)

const subagentsKey = "subagents"

func (d *decoder) subagents(n *yaml.Node, what string) []*Subagent {
	var out []*Subagent
	d.mapping(n, what, func(name string, k, v *yaml.Node) {
		at := what + "." + name
		if err := ValidName(name); err != nil {
			d.errorf(k, "%s: %v", at, err)
			return
		}
		if len(out) == MaxSubagents {
			d.errorf(k, "%s: an agent has at most %d subagents", at, MaxSubagents)
			return
		}
		s := &Subagent{Name: name, Line: k.Line}
		if !isNull(v) {
			d.mapping(v, at, func(key string, kk, vv *yaml.Node) {
				switch {
				case key == instancesKey:
					if n, ok := d.int(vv, at+"."+key, 1); ok {
						if n > MaxInstances {
							d.errorf(vv, "%s.%s: %d is more than the %d a subagent may have", at, key, n, MaxInstances)
							return
						}
						s.Instances = n
					}
				case slices.Contains(subagentKeys, key):
					fieldByKey(key).parse(d, vv, at+"."+key, &s.Overrides)
				case fieldByKey(key) != nil:
					d.unknownKey(kk, at, subagentKeys, "a subagent shares its agent's "+key)
				default:
					d.unknownKey(kk, at, subagentKeys, "")
				}
			})
		}
		out = append(out, s)
	})
	return out
}

// SubagentsOf are the subagents of this machine's agent called name.
func (m *Mesh) SubagentsOf(name string) []*Subagent {
	if p := m.Project(name); p != nil {
		return p.Subagents
	}
	if o := m.WithoutFolder(name); o != nil {
		return o.Subagents
	}
	return nil
}

// Subagent is the subagent at a (or that a is an instance of), one of this
// machine's, or nil.
func (m *Mesh) Subagent(a Address) *Subagent {
	if a.Sub == "" || a.Host != "" {
		return nil
	}
	for _, s := range m.SubagentsOf(a.Name) {
		if slices.Contains(s.Names(), a.Sub) {
			return s
		}
	}
	return nil
}

// Names are its own name and those of its further instances: review, review#2.
func (s *Subagent) Names() []string {
	out := []string{s.Name}
	for n := 2; n <= s.Instances; n++ {
		out = append(out, s.Name+"#"+strconv.Itoa(n))
	}
	return out
}

// cutInstance splits a subagent's name in an address into its own and which of
// its instances it is, 1 for the subagent itself.
func cutInstance(sub string) (name string, n int, ok bool) {
	name, no, is := strings.Cut(sub, "#")
	if !is {
		return name, 1, true
	}
	n, err := strconv.Atoi(no)
	return name, n, err == nil && n >= 2 && n <= MaxInstances && strconv.Itoa(n) == no
}

// Instance says which instance of its subagent the one at addr is: 1 for the
// first, and for every other agent.
func Instance(addr string) int {
	_, n, _ := cutInstance(SubOf(addr))
	return max(n, 1)
}

// FirstOf is the address of the subagent that addr is an instance of
// (web/review#2: web/review), or addr. It's the one that's written to.
func FirstOf(addr string) string {
	a, err := ParseAddress(addr)
	if err != nil || !strings.Contains(a.Sub, "#") {
		return addr
	}
	a.Sub, _, _ = cutInstance(a.Sub)
	return a.String()
}

// InstanceAt is the address of the nth instance of the subagent at addr.
func InstanceAt(addr string, n int) string {
	if n < 2 {
		return addr
	}
	return suffixed(addr, n)
}

// OnlyFirst names the first instance of the subagent at addr alone
// (web/review#1), where addr would stand for all of them: to stop it.
func OnlyFirst(addr string) string { return suffixed(addr, 1) }

func suffixed(addr string, n int) string {
	name, host, far := strings.Cut(addr, "@")
	if name += "#" + strconv.Itoa(n); far {
		name += "@" + host
	}
	return name
}

// IsOnlyFirst is the subagent's address, of what OnlyFirst makes.
func IsOnlyFirst(addr string) (string, bool) {
	name, host, far := strings.Cut(addr, "@")
	name, ok := strings.CutSuffix(name, "#1")
	if !ok || SubOf(name) == "" {
		return addr, false
	}
	if far {
		name += "@" + host
	}
	return name, true
}

// Main is the address of the agent that a is a subagent of, or a itself.
func (a Address) Main() Address { a.Sub = ""; return a }

// There is the address as the agent's own machine has it: without the host.
func (a Address) There() string { a.Host = ""; return a.String() }

// SubAddress is the address of agent's subagent called name.
func SubAddress(agent, name string) string {
	a, err := ParseAddress(agent)
	if err != nil {
		return agent + "/" + name
	}
	a.Sub = name
	return a.String()
}

// MainOf is the address of the agent addr is part of: a subagent's main
// agent, or addr.
func MainOf(addr string) string {
	a, err := ParseAddress(addr)
	if err != nil || a.Sub == "" {
		return addr
	}
	return a.Main().String()
}

// SubOf is a subagent's own name ("" for any other address).
func SubOf(addr string) string {
	a, err := ParseAddress(addr)
	if err != nil {
		return ""
	}
	return a.Sub
}

// HostOf is the machine of an address ("" for this one).
func HostOf(addr string) string {
	a, err := ParseAddress(addr)
	if err != nil {
		return ""
	}
	return a.Host
}

// subAddresses are the addresses of the subagents of the agent at addr, as
// far as this mesh.yaml knows: another machine's are in its own.
func (m *Mesh) subAddresses(addr string) []string {
	a, err := ParseAddress(addr)
	if err != nil || a.Host != "" || a.Sub != "" {
		return nil
	}
	var out []string
	for _, s := range m.SubagentsOf(a.Name) {
		out = append(out, Address{Name: a.Name, Sub: s.Name}.String())
	}
	return out
}

// MayMessage says whether the agent at from may message the one at to. Links
// are between whole agents: a subagent has its main agent's, and is reached by
// whoever may message that; an agent and its subagents all reach each other.
func (m *Mesh) MayMessage(from, to string) bool {
	if FirstOf(from) == FirstOf(to) {
		return false
	}
	f, t := MainOf(from), MainOf(to)
	return f == t || slices.Contains(m.linked(f), t)
}

// SubagentUpdate is a change to a subagent's settings: nil leaves one alone,
// "" removes it, so that it follows the main agent's (or its harness's own).
type SubagentUpdate struct {
	Harness      *string
	Model        *string
	Description  *string
	Instructions *string
	Session      *string
	Instances    *int // 0 or 1 removes it
	New          bool // refuse one that exists, rather than update it
}

// SubagentFields are a subagent's settings as its entry has them.
type SubagentFields struct {
	Name         string `json:"name"`
	Harness      string `json:"harness"`
	Model        string `json:"model"`
	Description  string `json:"description"`
	Instructions string `json:"instructions"`
	Session      string `json:"session"`             // "": its main agent's
	Instances    int    `json:"instances,omitempty"` // 0: one
}

// Fields are what its entry sets.
func (s *Subagent) Fields() SubagentFields {
	o := s.Overrides
	return SubagentFields{Name: s.Name, Harness: o.Harness.V, Model: o.Model.V, Description: o.Description.V, Instructions: o.Instructions.V, Session: o.Session.V, Instances: s.Instances}
}

// SetSubagent adds the subagent at addr (web/review) to its agent's entry, or
// updates it.
func SetSubagent(path, home, addr string, u SubagentUpdate) error {
	a, err := subAddress(addr)
	if err != nil {
		return err
	}
	return editEntryNode(path, home, a.Name, func(m *Mesh, entry *yaml.Node) (bool, error) {
		have := m.Subagent(a) != nil
		switch {
		case have && u.New:
			return false, fmt.Errorf("%s has a subagent called %s already", a.Name, a.Sub)
		case !have:
			if err := NewName(a.Sub); err != nil {
				return false, err
			}
		}
		subs := resolve(mapValue(entry, subagentsKey))
		if subs == nil || subs.Kind != yaml.MappingNode {
			subs = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
			setMapValue(entry, subagentsKey, subs)
		}
		sub := resolve(mapValue(subs, a.Sub))
		changed := !have
		if sub == nil || sub.Kind != yaml.MappingNode {
			sub = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Style: yaml.FlowStyle}
			setMapValue(subs, a.Sub, sub)
		}
		for _, f := range []struct {
			key string
			v   *string
		}{{"harness", u.Harness}, {"model", u.Model}, {"description", u.Description}, {"instructions", u.Instructions}, {"session", u.Session}} {
			if f.v == nil {
				continue
			}
			if v := strings.TrimSpace(*f.v); v == "" {
				changed = deleteMapKey(sub, f.key) || changed
			} else {
				changed = setScalar(sub, f.key, "!!str", v) || changed
			}
		}
		if n := u.Instances; n != nil {
			switch {
			case *n < 0 || *n > MaxInstances:
				return false, fmt.Errorf("instances is a number from 1 to %d, not %d", MaxInstances, *n)
			case *n <= 1:
				changed = deleteMapKey(sub, instancesKey) || changed
			default:
				changed = setScalar(sub, instancesKey, "!!int", strconv.Itoa(*n)) || changed
			}
		}
		if i := keyIndex(subs, a.Sub); i >= 0 {
			restyleEntry(subs.Content[i], sub, 6)
		}
		return changed, nil
	})
}

// RemoveSubagent takes the subagent at addr out of its agent's entry.
func RemoveSubagent(path, home, addr string) error {
	a, err := subAddress(addr)
	if err != nil {
		return err
	}
	return editEntryNode(path, home, a.Name, func(m *Mesh, entry *yaml.Node) (bool, error) {
		if m.Subagent(a) == nil {
			return false, m.NoAgent(addr)
		}
		subs := resolve(mapValue(entry, subagentsKey))
		deleteMapKey(subs, a.Sub)
		if len(subs.Content) == 0 {
			deleteMapKey(entry, subagentsKey)
		}
		return true, nil
	})
}

func subAddress(addr string) (Address, error) {
	a, err := ParseAddress(addr)
	switch {
	case err != nil:
		return a, err
	case a.Sub == "":
		return a, fmt.Errorf("%q isn't a subagent's address: write its agent, a slash and its name (web/review)", addr)
	case FirstOf(addr) != addr:
		return a, fmt.Errorf("%s is one of the instances of %s, which have the same settings: write %s", addr, FirstOf(addr), FirstOf(addr))
	case a.Host != "":
		return a, fmt.Errorf("%s runs on host %s: change it in the mesh.yaml there", addr, a.Host)
	}
	return a, nil
}

// errSubagent is for what's a whole agent's, asked of a subagent.
func errSubagent(a Address) error {
	return fmt.Errorf("%s is a subagent of %s, and shares this with it: write %s", a, a.Main(), a.Main())
}

var errAlias = errors.New("is an alias or anchor: edit it by hand")

// editEntryNode changes the entry of this machine's agent called name with
// fn, which says whether it changed anything, and rewrites only that entry's
// lines where it can.
func editEntryNode(path, home, name string, fn func(m *Mesh, entry *yaml.Node) (bool, error)) error {
	return lockedEdit(path, func() error {
		data, was, m, err := readMeshForEdit(path, home)
		if err != nil {
			return err
		}
		section, key := "", name
		if p := m.Project(name); p != nil {
			section, key = "projects", p.Key
		} else if o := m.WithoutFolder(name); o != nil {
			section = sectionOf(o.Scratch)
		} else {
			return m.NoAgent(name)
		}
		var doc yaml.Node
		if err := yaml.Unmarshal(data, &doc); err != nil {
			return err
		}
		root := resolve(doc.Content[0])
		in := resolve(mapValue(root, section))
		idx := keyIndex(in, key)
		if idx < 0 {
			return m.NoAgent(name) // can't happen: the parser found it
		}
		k, entry := in.Content[idx], in.Content[idx+1]
		if isNull(entry) { // "ops:" alone
			entry = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
			in.Content[idx+1] = entry
		}
		if entry.Kind != yaml.MappingNode || entry.Anchor != "" {
			return fmt.Errorf("%s.%s in %s %w", section, key, m.File, errAlias)
		}
		changed, err := fn(m, entry)
		if err != nil || !changed {
			return err
		}
		if mapValue(entry, subagentsKey) != nil && entry.Style&yaml.FlowStyle != 0 {
			entry.Style &^= yaml.FlowStyle // a list of agents reads best a line each
			if k.LineComment == "" {
				k.LineComment, entry.LineComment = entry.LineComment, "" // as restyleEntry does
			}
		}
		restyleEntry(k, entry, k.Column-1)
		out, err := encodeDoc(&doc)
		if err != nil {
			return err
		}
		if spliced, ok := spliceEntry(data, root, in, idx); ok && sameYAML(spliced, out) {
			out = spliced
		}
		if _, err := ParseMesh(m.File, out, home); err != nil {
			return fmt.Errorf("the edited config would be invalid, so %s was not changed:\n%w", m.File, err)
		}
		return replaceMesh(path, was, out)
	})
}
