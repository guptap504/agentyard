package spec

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/guptap504/agentyard/internal/config"
)

// Holding a repo spec to what the user approved.
//
// A project's .agentyard.yaml is in its folder, which its own agent can
// write (and so can any agent its folder is shared into). Most of what a
// repo spec may set stays inside the agent's sandbox, but some of it
// reaches past it or past the user's say. Hold leaves out what of those the
// user hasn't approved. repoKeys says of every key which of the two it is;
// one it doesn't know isn't applied at all. Taking something away (a host,
// a port, a server) is never held.

// RepoChange is one thing a repo spec asks for that differs from what the
// user approved of it. Its texts are whoever wrote the file's, in full:
// show them with what they hide written out.
type RepoChange struct {
	Key  string `json:"key"`            // the repo spec's key: "egress"
	Item string `json:"item,omitempty"` // which of several: an MCP server's or a window's name
	Name string `json:"name"`           // for people: "Host it may reach"
	Old  string `json:"old,omitempty"`  // as approved, or as your defaults have it ("": none)
	New  string `json:"new,omitempty"`  // "": taken out
	// Widens: it applies only once the user allows it. Why says what it
	// reaches.
	Widens bool   `json:"widens,omitempty"`
	Why    string `json:"why,omitempty"`
}

// ID names what the change asks for: a yes to one is a yes to no other.
func (c RepoChange) ID() string {
	b, _ := json.Marshal([]string{c.Key, c.Item, c.New})
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// Short is the change in a line, cut where it's long: for a log, never to
// approve by.
func (c RepoChange) Short() string {
	old, now := oneLine(c.Old), oneLine(c.New)
	switch c.Key {
	case "egress", "ports", "layers":
		switch {
		case now == "":
			return c.Key + " -" + old
		case old != "":
			return c.Key + " " + old + " → " + now
		}
		return c.Key + " +" + now
	case "init":
		if now == "" {
			return "setup command taken out: `" + old + "`"
		}
		return "setup command `" + now + "`"
	case "mcp":
		switch {
		case now == "":
			return "MCP server " + oneLine(c.Item) + " taken out"
		case old != "":
			return "MCP server " + oneLine(c.Item) + " changed to " + now
		}
		return "MCP server " + oneLine(c.Item) + " (new: " + now + ")"
	case "instructions":
		return "instructions changed"
	case "windows":
		if c.Item != "" {
			return "window " + c.Item + " runs " + or(now, "nothing any more")
		}
		return "windows changed"
	}
	name := c.Key
	if name == "mcp_packages" {
		name = "MCP packages"
	}
	return name + " " + or(old, "(none)") + " → " + or(now, "(none)")
}

// Asks are the changes that wait for the user's yes.
func Asks(all []RepoChange) []RepoChange {
	return slices.DeleteFunc(slices.Clone(all), func(c RepoChange) bool { return !c.Widens })
}

// AskIDs are the IDs of what waits for the user's yes.
func AskIDs(all []RepoChange) []string {
	var out []string
	for _, c := range Asks(all) {
		out = append(out, c.ID())
	}
	return out
}

// How much a repo spec may ask for at once: more than anybody reads can't
// be approved.
const (
	maxAsks    = 200
	maxAskText = 64 << 10
	maxTold    = 2000 // characters of a change that needs no yes
)

// TooMuch says why what a repo spec asks for can't be approved, or "".
func TooMuch(all []RepoChange) string {
	n, size := 0, 0
	for _, c := range Asks(all) {
		n, size = n+1, size+len(c.Item)+len(c.Old)+len(c.New)
	}
	if n <= maxAsks && size <= maxAskText {
		return ""
	}
	return fmt.Sprintf("it asks for more than anybody can check (%d things, %d KB; at most %d and %d KB): shorten the file, or set what you want in mesh.yaml", n, size>>10, maxAsks, maxAskText>>10)
}

// RepoHold is a repo spec held to what the user approved.
type RepoHold struct {
	Layer   *config.Layer // what applies now
	Changes []RepoChange  // what differs from the approved, what widens first
	// Now is what's approved of it as it is now (what it no longer asks for
	// is gone), Yes what is once the user allows what widens.
	Now, Yes *config.Layer
}

// repoKey is what is decided about a key a repo spec may set: Hold holds
// it, or it's harmless, for the reason given.
type repoKey struct {
	key, name string
	why       string // what a wider one reaches
	harmless  string
	hold      func(*holding, repoKey)
}

// repoKeys has every key a repo spec may set (config.RepoKeys, which a test
// compares), the harness first: others follow it.
var repoKeys = []repoKey{
	{key: "harness", name: "Coding agent", why: "it gets that harness's login", hold: func(h *holding, k repoKey) {
		h.other = holdValue(h, k, func(l *config.Layer) *config.Opt[string] { return &l.Harness }, nil, self)
	}},
	{key: "model", name: "Model", harmless: "the agent can switch its own model inside its harness", hold: func(h *holding, k repoKey) {
		get := func(l *config.Layer) *config.Opt[string] { return &l.Model }
		n := len(h.changes)
		if tell(h, k, get, self); h.other { // written for the harness that isn't applied
			h.eff.Model, h.now.Model = h.ok.Model, h.ok.Model
			for i := range h.changes[n:] {
				h.changes[n+i].Widens, h.changes[n+i].Why = true, "for that coding agent"
			}
		}
	}},
	{key: "description", name: "Description", harmless: "words for its peers and for you, cut and shown as words; it can tell them anything in a message too",
		hold: func(h *holding, k repoKey) {
			tell(h, k, func(l *config.Layer) *config.Opt[string] { return &l.Description }, self)
		}},
	{key: "permissions", name: "Permissions", why: "it does more without asking you", hold: holdPermissions},
	{key: "session", name: "Conversation at a start", harmless: "whether it continues its own conversation",
		hold: func(h *holding, k repoKey) {
			tell(h, k, func(l *config.Layer) *config.Opt[string] { return &l.Session }, self)
		}},
	{key: "land", name: "Where its commits go", harmless: "which branch its own instructions name; it has the whole folder either way",
		hold: func(h *holding, k repoKey) {
			tell(h, k, func(l *config.Layer) *config.Opt[string] { return &l.Land }, self)
		}},
	{key: "instructions", name: "Instructions", harmless: "words for itself, as in the files its harness reads in the project",
		hold: func(h *holding, k repoKey) {
			tell(h, k, func(l *config.Layer) *config.Opt[string] { return &l.Instructions }, self)
		}},
	{key: "mcp", name: "MCP server", why: "it starts with the agent and has its tools, network and login", hold: func(h *holding, k repoKey) {
		holdList(h, k, list[NamedMCP]{
			get: func(l *config.Layer) config.Opt[[]NamedMCP] { return mcpList(l.MCP) },
			set: func(l *config.Layer, v []NamedMCP) {
				l.MCP = config.Opt[map[string]config.MCPServer]{V: mcpMap(v), Set: true}
			},
			id:    func(m NamedMCP) string { return m.Name },
			words: func(m NamedMCP) string { return mcpWords(m.MCPServer) }, item: true,
		})
	}},

	{key: "image", name: "Image", why: "its sandbox is made from it", hold: func(h *holding, k repoKey) {
		holdValue(h, k, func(l *config.Layer) *config.Opt[string] { return &l.Image }, nil, self)
	}},
	{key: "init", name: "Setup command", why: "it runs while its template is built, with the network open", hold: func(h *holding, k repoKey) {
		holdList(h, k, plain(func(l *config.Layer) *config.Opt[[]string] { return &l.Init }, self))
	}},
	{key: "mcp_packages", name: "MCP packages", why: "they're installed while its template is built, with the network open", hold: func(h *holding, k repoKey) {
		holdValue(h, k, func(l *config.Layer) *config.Opt[[]string] { return &l.MCPPackages },
			func(a, b []string) bool { return !subset(a, b) }, func(v []string) string { return strings.Join(v, "\n") })
	}},
	{key: "harness_version", name: "Coding agent's version", why: "it's installed while its template is built, and gets the login", hold: func(h *holding, k repoKey) {
		holdValue(h, k, func(l *config.Layer) *config.Opt[string] { return &l.HarnessVersion }, nil, self)
	}},
	{key: "layers", name: "Tool", why: "it's downloaded and set up with the network open, and kept for your other agents too", hold: func(h *holding, k repoKey) {
		holdList(h, k, plain(func(l *config.Layer) *config.Opt[[]string] { return &l.ToolLayers }, layerName))
	}},

	{key: "cpus", name: "CPUs", why: "they're this machine's", hold: func(h *holding, k repoKey) {
		holdValue(h, k, func(l *config.Layer) *config.Opt[int] { return &l.CPUs }, moreOf, strconv.Itoa)
	}},
	{key: "memory", name: "Memory (MiB)", why: "it's this machine's", hold: func(h *holding, k repoKey) {
		holdValue(h, k, func(l *config.Layer) *config.Opt[int] { return &l.Memory }, moreOf, strconv.Itoa)
	}},

	{key: "egress", name: "Host it may reach", why: "it can send the project's files there", hold: func(h *holding, k repoKey) {
		l := plain(func(l *config.Layer) *config.Opt[[]string] { return &l.Egress }, self)
		l.masked = func(x string) bool { return slices.Contains(h.entry.EgressRemove.V, x) } // taken out anyway
		holdList(h, k, l)
	}},
	{key: "ports", name: "Port of this machine", why: "forwarded into its sandbox (machine:sandbox)", hold: func(h *holding, k repoKey) {
		holdList(h, k, list[config.Port]{
			get:   func(l *config.Layer) config.Opt[[]config.Port] { return l.Ports },
			set:   func(l *config.Layer, v []config.Port) { l.Ports = config.Opt[[]config.Port]{V: v, Set: true} },
			id:    func(p config.Port) string { return fmt.Sprint(p.Host) },
			words: config.Port.String,
		})
	}},
	{key: "reads", name: "Other projects it reads", harmless: "a repo spec's is ignored (config.ParseRepoSpec)", hold: func(*holding, repoKey) {}},
	{key: "windows", name: "Window", why: "with no isolation it runs as you, on this machine", harmless: "in a sandbox it runs there, where the agent runs anything it likes; one with host: true is left out (dropHostWindows)",
		hold: func(h *holding, k repoKey) {
			if h.entry.Windows.Set {
				return
			}
			if !h.host {
				tell(h, k, func(l *config.Layer) *config.Opt[[]config.Window] { return &l.Windows }, func(v []config.Window) string {
					var out []string
					for _, w := range v {
						out = append(out, w.Name+": "+windowWords(w))
					}
					return strings.Join(out, "\n")
				})
				return
			}
			holdList(h, k, list[config.Window]{
				get:   func(l *config.Layer) config.Opt[[]config.Window] { return l.Windows },
				set:   func(l *config.Layer, v []config.Window) { l.Windows = config.Opt[[]config.Window]{V: v, Set: true} },
				id:    func(w config.Window) string { return w.Name },
				words: windowWords, item: true,
			})
		}},
}

// holding is one HoldRepo.
type holding struct {
	cur, ok, entry *config.Layer
	below          []*config.Layer // highest first
	host           bool
	other          bool // another harness is asked for, and left out
	eff, now, yes  config.Layer
	changes        []RepoChange
}

// HoldRepo holds cur, a repo spec as it is now (nil: there's none), to ok,
// as the user approved it (nil: none of it). entry is the project's
// mesh.yaml entry, above the repo: what it sets, the repo can't change.
// below are the layers under the repo, highest first: what they give is the
// user's already. host: the agent has no isolation, so its windows run on
// this machine.
func HoldRepo(cur, ok, entry *config.Layer, below []*config.Layer, host bool) RepoHold {
	none := &config.Layer{}
	h := &holding{cur: cur, ok: ok, entry: entry, below: below, host: host}
	for _, l := range []**config.Layer{&h.cur, &h.ok, &h.entry} {
		if *l == nil {
			*l = none
		}
	}
	for _, k := range repoKeys {
		k.hold(h, k)
	}
	slices.SortStableFunc(h.changes, func(a, b RepoChange) int { return rank(a) - rank(b) })
	return RepoHold{Layer: &h.eff, Changes: h.changes, Now: &h.now, Yes: &h.yes}
}

func rank(c RepoChange) int {
	if c.Widens {
		return 0
	}
	return 1
}

func (h *holding) add(k repoKey, item, old, now string, widens bool) {
	c := RepoChange{Key: k.key, Item: item, Name: k.name, Old: old, New: now, Widens: widens}
	if widens {
		c.Why = k.why
	} else {
		c.Item, c.Old, c.New = atMost(item), atMost(old), atMost(now)
	}
	h.changes = append(h.changes, c)
}

func atMost(s string) string {
	if r := []rune(s); len(r) > maxTold {
		return string(r[:maxTold]) + fmt.Sprintf("… (%d more characters)", len(r)-maxTold)
	}
	return s
}

// tell applies a harmless key as it is, and says what it changes.
func tell[T any](h *holding, k repoKey, get func(*config.Layer) *config.Opt[T], words func(T) string) {
	cur, ok := *get(h.cur), *get(h.ok)
	*get(&h.eff), *get(&h.now), *get(&h.yes) = cur, cur, cur
	if get(h.entry).Set || sameJSON(cur, ok) {
		return
	}
	old, now := "", ""
	if ok.Set {
		old = words(ok.V)
	}
	if cur.Set {
		now = words(cur.V)
	}
	h.add(k, "", old, now, false)
}

// holdValue holds a key with one value: the repo's applies unless the entry
// sets it. It's held when it differs and is wider (nil: whenever it
// differs), also by no longer being set. It reports whether it's held.
func holdValue[T any](h *holding, k repoKey, get func(*config.Layer) *config.Opt[T], wider func(a, b T) bool, words func(T) string) bool {
	cur, ok := *get(h.cur), *get(h.ok)
	if get(h.entry).Set { // no effect, so not shown, so not approved
		*get(&h.now), *get(&h.yes) = ok, ok
		return false
	}
	real := func(o config.Opt[T]) config.Opt[T] {
		for _, l := range h.below {
			if !o.Set {
				o = *get(l)
			}
		}
		return o
	}
	a, b := real(cur), real(ok)
	*get(&h.yes) = cur
	if sameJSON(a, b) {
		*get(&h.eff), *get(&h.now) = cur, cur
		return false
	}
	old, now := "", "(your default)"
	if b.Set {
		old = words(b.V)
	}
	if a.Set {
		now = words(a.V)
	}
	if wider != nil && !wider(a.V, b.V) {
		*get(&h.eff), *get(&h.now) = cur, cur
		h.add(k, "", old, now, false)
		return false
	}
	*get(&h.eff), *get(&h.now) = ok, ok
	h.add(k, "", old, now, true)
	return true
}

// list is a key of several entries, which the layers join.
type list[T any] struct {
	get    func(*config.Layer) config.Opt[[]T]
	set    func(*config.Layer, []T)
	id     func(T) string // entries with the same one replace each other
	words  func(T) string
	masked func(T) bool // the user's entry undoes it
	item   bool         // the id is a name to show
}

func plain(get func(*config.Layer) *config.Opt[[]string], id func(string) string) list[string] {
	return list[string]{get: func(l *config.Layer) config.Opt[[]string] { return *get(l) },
		set: func(l *config.Layer, v []string) { *get(l) = config.Opt[[]string]{V: v, Set: true} }, id: id, words: self}
}

// holdList holds each new or changed entry on its own.
func holdList[T any](h *holding, k repoKey, l list[T]) {
	cur, ok := l.get(h.cur), l.get(h.ok)
	if !cur.Set && !ok.Set {
		return
	}
	find := func(in config.Opt[[]T], v T) (T, bool) {
		for _, x := range in.V {
			if l.id(x) == l.id(v) {
				return x, true
			}
		}
		var none T
		return none, false
	}
	name := func(v T) string {
		if l.item {
			return l.id(v)
		}
		return ""
	}
	eff, now, yes := []T{}, []T{}, []T{}
	seen := map[string]bool{}
	for _, v := range cur.V {
		if seen[l.id(v)] {
			continue
		}
		seen[l.id(v)] = true
		was, had := find(ok, v)
		same := had && sameJSON(was, v)
		if same {
			eff, now, yes = append(eff, v), append(now, v), append(yes, v)
			continue
		}
		_, mine := find(l.get(h.entry), v)
		given := mine || l.masked != nil && l.masked(v)
		for _, b := range h.below {
			if x, there := find(l.get(b), v); there && !given {
				given = sameJSON(x, v)
				break
			}
		}
		if had {
			now = append(now, was)
		}
		if given { // the user's own, or no effect: not shown, so not approved
			eff = append(eff, v)
			if had {
				yes = append(yes, was)
			}
			continue
		}
		yes = append(yes, v)
		old := ""
		if had {
			eff, old = append(eff, was), l.words(was)
		} else {
			for _, b := range h.below {
				if x, there := find(l.get(b), v); there {
					old = l.words(x)
					break
				}
			}
		}
		h.add(k, name(v), old, l.words(v), true)
	}
	for _, v := range ok.V {
		if !seen[l.id(v)] {
			seen[l.id(v)] = true
			h.add(k, name(v), l.words(v), "", false)
		}
	}
	if cur.Set {
		l.set(&h.eff, eff)
		l.set(&h.now, now)
		l.set(&h.yes, yes)
	}
}

// Hold is s, a project's spec as mesh.yaml and its repo say (Resolve), with
// its repo spec held to ok, as the user last approved it (nil: none of it).
// It reads the repo spec from s, not again from the folder.
func Hold(m *config.Mesh, s *Spec, ok *config.Layer, host bool) (*Spec, error) {
	return resolve(m, s.Address(), &held{ok: ok, from: s, host: host}, true)
}

// ResolveHeld is Resolve, held to ok.
func ResolveHeld(m *config.Mesh, nameOrAddr string, ok *config.Layer) (*Spec, error) {
	s, err := Resolve(m, nameOrAddr)
	if err != nil {
		return nil, err
	}
	return Hold(m, s, ok, s.Isolation == IsolationNone)
}

// held is Hold's: what the user approved, and the spec that was read.
type held struct {
	ok   *config.Layer
	from *Spec
	host bool
}

// HoldFolder holds a folder's repo spec before it's a project: entry is
// what mesh.yaml will say of it.
func HoldFolder(m *config.Mesh, repo, entry *config.Layer, host bool) RepoHold {
	builtin := Builtin()
	if repo != nil {
		l := *repo
		dropHostWindows(&l)
		repo = &l
	}
	return HoldRepo(repo, nil, entry, []*config.Layer{&m.Defaults, &builtin}, host)
}

// moreOf: 0 is the sandbox's own default, which isn't known here.
func moreOf(a, b int) bool { return a == 0 || b == 0 || a > b }

func subset(a, b []string) bool {
	return !slices.ContainsFunc(a, func(x string) bool { return !slices.Contains(b, x) })
}

func sameJSON(a, b any) bool {
	ja, err1 := json.Marshal(a)
	jb, err2 := json.Marshal(b)
	return err1 == nil && err2 == nil && string(ja) == string(jb)
}

func mcpMap(v []NamedMCP) map[string]config.MCPServer {
	out := map[string]config.MCPServer{}
	for _, m := range v {
		out[m.Name] = m.MCPServer
	}
	return out
}

// permRank orders the permission modes from the one that asks most.
var permRank = map[string]int{config.PermDefault: 0, config.PermAllow: 1, config.PermAuto: 2, config.PermSkip: 3}

// wider reports whether a lets the harness do more without asking than b:
// a mode further from default, or allow with rules b lacks.
func wider(a, b config.Permissions) bool {
	ra, rb := permRank[a.Mode], permRank[b.Mode]
	if ra != rb {
		return ra > rb
	}
	return a.Mode == config.PermAllow && !subset(a.Allow, b.Allow)
}

// holdPermissions: unset is skip in a sandbox, which contains the agent, and
// auto with none (HostPermissions), where the same skip widens a lot.
func holdPermissions(h *holding, k repoKey) {
	in, n := *h, len(h.changes)
	if h.host && len(h.below) > 0 {
		builtin := *h.below[len(h.below)-1]
		builtin.Permissions.V = config.Permissions{Mode: config.PermAuto}
		h.below = append(slices.Clone(h.below[:len(h.below)-1]), &builtin)
	}
	holdValue(h, k, func(l *config.Layer) *config.Opt[config.Permissions] { return &l.Permissions }, wider, permWords)
	h.below = in.below
	if !h.host && h.cur.Permissions.Set && !h.ok.Permissions.Set && len(h.changes) == n {
		// What the sandbox has anyway, so nobody was asked: no yes to it
		// should the agent lose its sandbox.
		h.now.Permissions, h.yes.Permissions = h.ok.Permissions, h.ok.Permissions
	}
}

func permWords(p config.Permissions) string {
	if p.Mode == config.PermAllow {
		return "allow without asking:\n" + strings.Join(p.Allow, "\n")
	}
	return or(p.Mode, config.PermSkip)
}

// mcpWords is an MCP server in full: what runs, or where it is, and the
// variables it gets.
func mcpWords(m config.MCPServer) string {
	out := m.URL
	if out == "" {
		out = "runs " + ShellJoin(m.Command)
	}
	for _, k := range sortedKeys(m.Env) {
		out += "\nwith " + k + "=" + m.Env[k]
	}
	return out
}

func windowWords(w config.Window) string {
	if len(w.Command) == 0 {
		return "a shell"
	}
	return ShellJoin(w.Command)
}

func sortedKeys[V any](m map[string]V) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

func oneLine(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > 120 {
		s = string(r[:119]) + "…"
	}
	return s
}

func or(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// RepoReview is what a project's repo spec asks for, for the user to say
// yes or no to before a start.
type RepoReview struct {
	Agent string `json:"agent"`
	File  string `json:"file"` // the repo spec, for people
	// Changes is all that differs from what the user approved, what widens
	// (Asks) first.
	Changes []RepoChange `json:"changes,omitempty"`
	// Refused: the user said no to all of what widens already, so a start
	// doesn't ask again.
	Refused bool `json:"refused,omitempty"`
	// TooMuch says why it can't be approved ("": it can).
	TooMuch string `json:"too_much,omitempty"`
	// Changed answers an answer: the file asks for something it didn't when
	// it was shown, so nothing was approved. The rest is as it is now.
	Changed bool `json:"changed,omitempty"`
	Running bool `json:"running,omitempty"` // the agent runs (or starts)
	// Applies is the repo spec as a start would apply it now (nil: there's
	// none).
	Applies *config.Layer `json:"applies,omitempty"`
	// NewVM, in what an answer gives: why its next restart needs a new VM
	// ("": it doesn't).
	NewVM string `json:"new_vm,omitempty"`
	// Older: that machine's agentyard is older and doesn't say; nothing new
	// applies there from here.
	Older bool `json:"older,omitempty"`
}

// Asks is what waits for the user's yes.
func (r RepoReview) Asks() []RepoChange { return Asks(r.Changes) }

// AskText writes out what waits for a yes, in full, old beside new. show
// makes a text of the file's safe to read where it's shown (nil: as it is).
// Every line of such a text is indented, so none looks like one of ours.
func AskText(all []RepoChange, show func(string) string) string {
	if show == nil {
		show = func(s string) string { return s }
	}
	in := func(s string) string { return "    " + strings.ReplaceAll(show(s), "\n", "\n    ") }
	var b strings.Builder
	for _, c := range Asks(all) {
		what := "New"
		switch {
		case c.Old != "" && c.New == "":
			what = "Taken out"
		case c.Old != "":
			what = "Changed"
		}
		fmt.Fprintf(&b, "%s: %s (%s)\n", what, c.Name, c.Why)
		if c.Item != "" {
			fmt.Fprintf(&b, "  named\n%s\n", in(c.Item))
		}
		if c.Old != "" {
			fmt.Fprintf(&b, "  now\n%s\n  then\n", in(c.Old))
		}
		fmt.Fprintf(&b, "%s\n", in(or(c.New, "(none)")))
	}
	return strings.TrimRight(b.String(), "\n")
}
