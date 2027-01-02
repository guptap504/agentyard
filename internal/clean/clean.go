// Package clean finds what agentyard left on disk that nothing uses any
// more (templates no plan names, build leftovers, VMs and state dirs of
// agents no longer in mesh.yaml, storage seeds of unused templates) and
// removes it: `agentyard clean`, `agentyard remove --purge` and the
// free-space preflight's "agentyard clean frees N GB".
//
// It never touches a running VM, a template a running VM or a current
// plan uses, a build in progress, or anything it can't tie to this
// agentyard home: VMs of other homes and unlabelled ones are listed as not
// ours and left alone.
package clean

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/creds"
	"github.com/guptap504/agentyard/internal/disk"
	"github.com/guptap504/agentyard/internal/driver"
	"github.com/guptap504/agentyard/internal/driver/smolvm"
	"github.com/guptap504/agentyard/internal/layer"
	"github.com/guptap504/agentyard/internal/rexhome"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/template"
	"github.com/guptap504/agentyard/internal/userns"
)

// VMs is the part of smolvm clean needs; *smolvm.CLI implements it.
type VMs interface {
	Machines(ctx context.Context) ([]smolvm.MachineInfo, error)
	Delete(ctx context.Context, name string) error
}

// Item kinds.
const (
	KindTemplate = "template"
	KindBuild    = "build"    // a build's temp or input dir
	KindBuildVM  = "build_vm" // a build machine left behind
	KindVM       = "vm"
	KindState    = "state" // an agent's state dir: logins, history
	// KindRexState is a Rex server's saved sessions under <home>/rex/state
	// (one server per address: rexhome.StateKey).
	KindRexState = "rex_state"
	KindSeed     = "seed" // a smolvm storage seed (macOS)
	// KindShared is a template's unpacked pack in smolvm's cache (Linux:
	// vms/_shared/<id>, about 1 GB each).
	KindShared = "shared"
	// KindSecret is an agent's own API key file (secrets/<agent>.<kind>)
	// after the agent left mesh.yaml.
	KindSecret = "secret"
	KindLayer  = "layer" // a tool layer under <home>/layers
	KindFill   = "fill"  // a layer fill's staging folder left behind
	// A dev container (isolation: devcontainer), and a template image.
	KindContainer = "container"
	KindImage     = "image"
	// A gVisor sandbox (isolation: gvisor), and a template rootfs.
	KindSandbox = "sandbox"
	KindRootfs  = "rootfs"
)

// Containers is the dev container engine clean looks at
// (*container.CLI). Only this home's containers and images are listed.
type Containers interface {
	// Kinds are its items' kinds: KindContainer and KindImage, or
	// KindSandbox and KindRootfs.
	Kinds() (sandbox, template string)
	List(ctx context.Context) ([]driver.Machine, error)
	Delete(ctx context.Context, name string) error
	Images(ctx context.Context) ([]Image, error)
	RemoveImage(ctx context.Context, tag string) error
}

// Image is a template image of this home's.
type Image struct {
	Tag, Hash string
	Bytes     int64
}

// UsesContainers reports whether a home has made dev containers, so clean
// asks the engine at all (a docker call can start OrbStack).
func UsesContainers(home string) bool {
	if _, err := os.Stat(filepath.Join(home, "containers")); err == nil {
		return true
	}
	m, _ := filepath.Glob(filepath.Join(home, "templates", "*.image"))
	return len(m) > 0
}

// UsesGVisor reports whether a home has made gVisor sandboxes or rootfs
// templates.
func UsesGVisor(home string) bool {
	if _, err := os.Stat(filepath.Join(home, "sandboxes")); err == nil {
		return true
	}
	m, _ := filepath.Glob(filepath.Join(home, "templates", "*.rootfs"))
	return len(m) > 0
}

// Inputs is what a plan looks at.
type Inputs struct {
	Home     string       // the agentyard home
	UserHome string       // for ~ in paths shown
	Mesh     *config.Mesh // the current mesh
	// VMs lists and deletes machines. nil: VMs aren't looked at, and no
	// template is removed (a running VM might use it).
	VMs   VMs
	Cache string // smolvm's cache dir ("" : none known)
	// Size measures a path (nil: disk.Allocated).
	Size func(path string) int64
	// Seeds: also remove storage seeds of templates nothing uses.
	Seeds bool
	// Containers are looked at too: dev containers, gVisor sandboxes.
	Containers []Containers
	// NoSmolvm: setup installed no smolvm here (a machine without a
	// hypervisor), so there are no VMs to list.
	NoSmolvm bool
	// All: the home is being removed, so an ephemeral worker's sandbox goes
	// too.
	All bool
	// RexAddr is the Rex server agentyard uses now (rexhome.Server): its
	// saved sessions are always kept. Alive says whether a pid runs (nil:
	// every pid is taken as running, so no Rex state is removed).
	RexAddr string
	Alive   func(pid int) bool
}

// Plan is what clean would do.
type Plan struct {
	Remove  []disk.Item `json:"remove"`
	Kept    []disk.Item `json:"kept"`     // ours, still used
	NotOurs []disk.Item `json:"not_ours"` // never removed
	Seeds   *SeedReport `json:"seeds"`    // nil: no seed cache (Linux, or none yet)
	Notes   []string    `json:"notes"`
	Total   int64       `json:"total_bytes"` // what Remove frees

	in      Inputs
	homeIDs []string
	ledger  map[string]string // template hash → artifact, to remember for a template removed while its seed stays
	ledgers []string          // ledger files to remove once their seeds are gone
	// ctrMounts are the running dev containers, as machines with their
	// mounts (for the state dirs they hold).
	ctrMounts []smolvm.MachineInfo
}

// engine is the Containers whose sandboxes are of kind.
func (p *Plan) engine(kind string) Containers {
	for _, e := range p.in.Containers {
		if k, _ := e.Kinds(); k == kind {
			return e
		}
	}
	return nil
}

func kindNoun(k string) string {
	if k == KindSandbox {
		return "gVisor sandbox"
	}
	return "dev container"
}

// containerMounts are the running containers among cs, as machines.
func containerMounts(cs []driver.Machine) []smolvm.MachineInfo {
	var out []smolvm.MachineInfo
	for _, c := range cs {
		if !c.Running {
			continue
		}
		m := smolvm.MachineInfo{Name: c.Name, State: "running", Labels: c.Labels}
		if m.Labels == nil {
			m.Labels = map[string]string{}
		}
		for _, f := range c.Mounts {
			m.Folders = append(m.Folders, smolvm.Folder{Host: f.Host, Guest: f.Guest})
		}
		out = append(out, m)
	}
	return out
}

// SeedReport is smolvm's storage-seed cache, as clean sees it.
type SeedReport struct {
	Dir    string `json:"dir"`
	Bytes  int64  `json:"bytes"`
	Unused int64  `json:"unused_bytes"` // seeds of this home's templates that nothing uses: --seeds removes them
	InUse  int64  `json:"in_use_bytes"` // seeds of templates a plan or a running VM uses
	Other  int64  `json:"other_bytes"`  // not tied to this home's templates: left alone
	Budget string `json:"budget"`       // smolvm's cap on the cache
}

// SeedBudget is smolvm's cap on its seed cache, as it is set now.
func SeedBudget(getenv func(string) string) string {
	if getenv != nil {
		if v := getenv("SMOLVM_PACK_CACHE_MAX_BYTES"); v != "" {
			return v + " bytes, from SMOLVM_PACK_CACHE_MAX_BYTES"
		}
	}
	return "20 GiB, its default (SMOLVM_PACK_CACHE_MAX_BYTES sets a lower one)"
}

func (in Inputs) size(p string) int64 {
	if in.Size != nil {
		return in.Size(p)
	}
	return disk.Allocated(p)
}

func (in Inputs) abbrev(p string) string { return config.AbbrevPath(p, in.UserHome) }

func (in Inputs) templates() string { return filepath.Join(in.Home, "templates") }

// agents is what the mesh says about the local agents: their names, and
// the template each one's plan uses (hash → agents). Agents whose spec
// doesn't resolve are in names but not in uses.
type agents struct {
	names  map[string]bool
	uses   map[string][]string
	layers map[string][]string // layer key → agents
	broken []string
	specs  []*spec.Spec
}

func meshAgents(m *config.Mesh) agents {
	a := agents{names: map[string]bool{}, uses: map[string][]string{}, layers: map[string][]string{}}
	if m == nil {
		return a
	}
	var addrs []string
	for _, p := range m.Projects {
		if p.Host == "" {
			addrs = append(addrs, p.Address().String())
			a.names[p.Name] = true
		}
	}
	for _, o := range m.Folderless {
		addrs = append(addrs, o.Name)
		a.names[o.Name] = true
	}
	for _, addr := range addrs {
		s, err := spec.Resolve(m, addr)
		if err != nil {
			a.broken = append(a.broken, addr)
			continue
		}
		a.specs = append(a.specs, s)
		tools, err := s.ToolLayers()
		if err != nil {
			a.broken = append(a.broken, addr)
			continue
		}
		use := func(s *spec.Spec, tools []layer.Layer) {
			if h := s.TemplateHash(); !slices.Contains(a.uses[h], s.Name) {
				a.uses[h] = append(a.uses[h], s.Name)
			}
			for _, l := range tools {
				if !slices.Contains(a.layers[l.Key()], s.Name) {
					a.layers[l.Key()] = append(a.layers[l.Key()], s.Name)
				}
			}
		}
		use(s, tools)
		// And without what its repo spec asks for, as it starts until the
		// user allows that.
		if hs, err := spec.Hold(m, s, nil, s.Isolation == spec.IsolationNone); err == nil {
			if tools, err := hs.ToolLayers(); err == nil {
				use(hs, tools)
			}
		}
	}
	return a
}

// Make plans a clean. It only reads.
func Make(ctx context.Context, in Inputs) (*Plan, error) {
	if in.Home == "" {
		return nil, errors.New("clean: no agentyard home")
	}
	p := &Plan{in: in, ledger: map[string]string{}, homeIDs: homeIDs(in.Home)}
	ag := meshAgents(in.Mesh)
	for _, b := range ag.broken {
		p.note("%s's spec doesn't resolve, so the template it would use can't be told; the one its VM has is kept", b)
	}
	// Templates in use: by a plan, a running VM, a broken spec's VM, or a
	// build now.
	used := map[string]string{} // hash → why
	for h, names := range ag.uses {
		slices.Sort(names)
		used[h] = "used by " + strings.Join(names, ", ")
	}
	var machines []smolvm.MachineInfo
	listed := false
	if in.VMs != nil {
		ms, err := in.VMs.Machines(ctx)
		if err != nil {
			p.note("smolvm machine ls failed (%v): VMs weren't checked, and no template is removed", err)
		} else {
			machines, listed = ms, true
		}
	} else if in.NoSmolvm {
		listed = true
	} else {
		p.note("smolvm isn't available: VMs weren't checked, and no template is removed")
	}
	for _, m := range machines {
		h := m.Labels[spec.LabelTemplate]
		if h == "" {
			continue
		}
		agent := m.Labels[spec.LabelAgent]
		switch {
		case m.Running() && used[h] == "":
			used[h] = "a running VM (" + m.Name + ") uses it"
		case slices.Contains(ag.broken, agent) && used[h] == "":
			used[h] = agent + "'s VM has it (its spec doesn't resolve)"
		}
	}
	for _, eng := range in.Containers {
		cs, err := eng.List(ctx)
		if err != nil {
			p.note("the container engine didn't list its containers (%v): they weren't checked", err)
			continue
		}
		p.ctrMounts = append(p.ctrMounts, containerMounts(cs)...)
		p.planContainers(ctx, eng, cs, ag)
	}
	p.planVMs(ctx, machines, ag)
	p.planTemplates(used, listed)
	p.planLayers(append(slices.Clone(machines), p.ctrMounts...), ag, listed)
	p.planBuildDirs()
	p.planState(append(slices.Clone(machines), p.ctrMounts...), ag)
	p.planRex()
	p.planSeeds(used)
	p.planShared(used)
	p.planSecrets(ag)
	for _, it := range p.Remove {
		p.Total += it.Bytes
	}
	return p, nil
}

func (p *Plan) note(format string, args ...any) {
	p.Notes = append(p.Notes, fmt.Sprintf(format, args...))
}

// homeIDs are the HomeID and the paths a home is known by: as given and
// with symlinks resolved (/tmp is /private/tmp on macOS).
func homeIDs(home string) []string {
	h := filepath.Clean(home)
	out := []string{h}
	if r, err := filepath.EvalSymlinks(h); err == nil && r != h {
		out = append(out, r)
	}
	return out
}

// under reports whether path is in one of the home's paths.
func (p *Plan) under(path string, sub ...string) bool {
	for _, h := range p.homeIDs {
		root := filepath.Join(append([]string{h}, sub...)...)
		c := filepath.Clean(path)
		if c == root || strings.HasPrefix(c, root+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

// owner says whether a machine is this home's: its agentyard.home label,
// or, for one made before that label, a shared folder under the home (its
// /state, the guest binary, a build's input dir). why says otherwise.
func (p *Plan) owner(m smolvm.MachineInfo) (ours bool, why string) {
	id := spec.HomeID(p.in.Home)
	if h := m.Labels[spec.LabelHome]; h != "" {
		if h == id {
			return true, ""
		}
		return false, "made by another agentyard home (agentyard.home=" + h + ")"
	}
	var state string
	for _, f := range m.Folders {
		if p.under(f.Host) {
			return true, ""
		}
		if f.Guest == "/state" {
			state = f.Host
		}
	}
	if m.Labels[spec.LabelAgent] == "" && !strings.HasPrefix(p.base(m.Name), template.BuildVMPrefix) {
		return false, "no agentyard labels"
	}
	if state != "" {
		return false, "another agentyard home's (its /state is " + p.in.abbrev(state) + ")"
	}
	return false, "nothing ties it to this home (no agentyard.home label, no mount under it)"
}

// base is a VM's name without this home's VMPrefix: what its kind and
// agent are read from. Another home's VMs keep theirs, so they never read
// as this home's build, fill or agent VMs.
func (p *Plan) base(name string) string {
	if pre := spec.VMPrefix(p.in.Home, p.in.UserHome); pre != "" {
		return strings.TrimPrefix(name, pre)
	}
	return name
}

func (p *Plan) vmSize(name string) int64 {
	if p.in.Cache == "" {
		return 0
	}
	return p.in.size(smolvm.VMDir(p.in.Cache, name))
}

func (p *Plan) planVMs(ctx context.Context, machines []smolvm.MachineInfo, ag agents) {
	for _, m := range machines {
		agent, name := m.Labels[spec.LabelAgent], p.base(m.Name)
		if strings.HasPrefix(name, spec.LayerVMPrefix) {
			p.planFillVM(m)
			continue
		}
		build := strings.HasPrefix(name, template.BuildVMPrefix)
		looks := agent != "" || build || strings.HasSuffix(name, "-agent")
		if !looks {
			continue // not agentyard's at all: not even listed
		}
		it := disk.Item{Kind: KindVM, Name: m.Name, Bytes: p.vmSize(m.Name)}
		if build {
			it.Kind = KindBuildVM
		}
		ours, why := p.owner(m)
		if !ours {
			it.Why = why
			p.NotOurs = append(p.NotOurs, it)
			continue
		}
		switch {
		case build:
			hash := strings.TrimPrefix(name, template.BuildVMPrefix)
			switch {
			case template.Building(p.in.templates(), hash):
				it.Why = "a build of template " + hash + " is running"
				p.Kept = append(p.Kept, it)
			case m.Running():
				it.Why = "running, though no build holds its lock; stop it first (smolvm machine stop --name " + m.Name + ")"
				p.Kept = append(p.Kept, it)
			default:
				it.Why = "left behind by a build that didn't finish"
				p.Remove = append(p.Remove, it)
			}
		case m.Labels[spec.LabelRole] == spec.RoleWorker && m.Labels[spec.LabelTask] != "" && !p.in.All:
			// An ephemeral worker's: the daemon removes it with its task,
			// or at its next start; agentyard discard removes a kept one.
			addr := spec.WorkerAddress(agent, m.Labels[spec.LabelTask])
			it.Why = "worker " + addr + "'s VM (agentyard discard " + addr + " removes it)"
			p.Kept = append(p.Kept, it)
		case ag.names[agent]:
			it.Why = agent + "'s VM"
			if m.Running() {
				it.Why += " (running)"
			}
			p.Kept = append(p.Kept, it)
		case m.Running():
			it.Why = "running, though " + agent + " isn't in mesh.yaml; stop it first (agentyard stop " + agent + ", or smolvm machine stop --name " + m.Name + ")"
			p.Kept = append(p.Kept, it)
		default:
			if agent == "" {
				agent = strings.TrimSuffix(name, "-agent")
			}
			it.Why = agent + " isn't in mesh.yaml"
			p.Remove = append(p.Remove, it)
		}
	}
}

// planContainers is planVMs for dev containers: one of an agent that
// isn't in mesh.yaml goes, unless it runs.
func (p *Plan) planContainers(ctx context.Context, eng Containers, ctrs []driver.Machine, ag agents) {
	kSandbox, kTemplate := eng.Kinds()
	id := spec.HomeID(p.in.Home)
	used := map[string]string{} // image hash → why
	for h, names := range ag.uses {
		used[h] = "used by " + strings.Join(names, ", ")
	}
	for _, c := range ctrs {
		agent := c.Labels[spec.LabelAgent]
		it := disk.Item{Kind: kSandbox, Name: c.Name}
		if kSandbox == KindSandbox {
			it.Bytes = p.in.size(spec.GVisorDir(p.in.Home, c.Name))
		}
		switch {
		case c.Labels[spec.LabelHome] != id:
			it.Why = "made by another agentyard home"
			p.NotOurs = append(p.NotOurs, it)
			continue
		case ag.names[agent]:
			it.Why = agent + "'s " + kindNoun(kSandbox)
			if c.Running {
				it.Why += " (running)"
			}
			p.Kept = append(p.Kept, it)
		case c.Running:
			it.Why = "running, though " + agent + " isn't in mesh.yaml; stop it first (agentyard stop " + agent + ")"
			p.Kept = append(p.Kept, it)
		default:
			it.Why = agent + " isn't in mesh.yaml"
			switch kSandbox {
			case KindContainer:
				it.Path = spec.ContainerDir(p.in.Home, agent)
			case KindSandbox:
				it.Path = spec.GVisorDir(p.in.Home, c.Name) // its bundle
			}
			p.Remove = append(p.Remove, it)
			continue
		}
		if h := c.Labels[spec.LabelTemplate]; h != "" && used[h] == "" {
			used[h] = c.Name + " uses it"
		}
	}
	ims, err := eng.Images(ctx)
	if err != nil {
		p.note("the container engine didn't list its images (%v): template images weren't checked", err)
		return
	}
	for _, im := range ims {
		it := disk.Item{Kind: kTemplate, Name: im.Tag, Path: filepath.Join(p.in.templates(), im.Hash+".image"), Bytes: im.Bytes}
		if kTemplate == KindRootfs {
			it.Name, it.Path = im.Hash, im.Tag
		} else if !strings.HasPrefix(im.Tag, spec.ContainerImage("")) {
			it.Path = "" // the devcontainer CLI's: no marker of its own
		}
		switch {
		case used[im.Hash] != "":
			it.Why = used[im.Hash]
			p.Kept = append(p.Kept, it)
		case template.Building(p.in.templates(), im.Hash):
			it.Why = "a build of it is running"
			p.Kept = append(p.Kept, it)
		default:
			it.Why = "no agent's plan or container uses it"
			p.Remove = append(p.Remove, it)
		}
	}
}

func (p *Plan) planTemplates(used map[string]string, listed bool) {
	dir := p.in.templates()
	ents, _ := os.ReadDir(dir)
	for _, e := range ents {
		name := e.Name()
		hash, ok := strings.CutSuffix(name, ".smolmachine")
		if !ok || e.IsDir() || strings.HasPrefix(name, ".") {
			continue
		}
		path := filepath.Join(dir, name)
		it := disk.Item{Kind: KindTemplate, Name: hash, Path: path, Bytes: p.in.size(path)}
		switch {
		case used[hash] != "":
			it.Why = used[hash]
			p.Kept = append(p.Kept, it)
		case template.Building(dir, hash):
			it.Why = "a build of it is running"
			p.Kept = append(p.Kept, it)
		case !listed:
			it.Why = "no plan uses it, but the VMs couldn't be checked"
			p.Kept = append(p.Kept, it)
		default:
			it.Why = "no agent's plan uses it"
			p.Remove = append(p.Remove, it)
		}
	}
}

func (in Inputs) layers() string { return filepath.Join(in.Home, layer.Dir) }

// filling is the key of the layer whose fill holds its lock now and whose
// fill VM is vm ("" for none).
func (p *Plan) filling(vm string) string {
	ents, _ := os.ReadDir(p.in.layers())
	for _, e := range ents {
		key, ok := strings.CutSuffix(strings.TrimPrefix(e.Name(), "."), ".lock")
		if ok && strings.HasPrefix(e.Name(), ".") && (vm == "" || spec.LayerVMName(key) == p.base(vm)) && template.Building(p.in.layers(), key) {
			return key
		}
	}
	return ""
}

// planFillVM plans a layer fill's machine: a fill deletes it when done,
// so one that's there and whose fill isn't running was left behind.
func (p *Plan) planFillVM(m smolvm.MachineInfo) {
	it := disk.Item{Kind: KindBuildVM, Name: m.Name, Bytes: p.vmSize(m.Name)}
	if ours, why := p.owner(m); !ours {
		it.Why = why
		p.NotOurs = append(p.NotOurs, it)
		return
	}
	switch {
	case p.filling(m.Name) != "":
		it.Why = "a fill of layer " + p.filling(m.Name) + " is running"
		p.Kept = append(p.Kept, it)
	case m.Running():
		it.Why = "running, though no fill holds its lock; stop it first (smolvm machine stop --name " + m.Name + ")"
		p.Kept = append(p.Kept, it)
	default:
		it.Why = "left behind by a layer fill that didn't finish"
		p.Remove = append(p.Remove, it)
	}
}

// planLayers plans the tool layers: one no agent lists goes, unless it's
// being filled, or a running VM the mesh can't vouch for (not in it, or
// its spec broken) might be using it.
func (p *Plan) planLayers(machines []smolvm.MachineInfo, ag agents, listed bool) {
	dir := p.in.layers()
	unknown := ""
	running := map[string]string{} // of a harness's version that agents don't start with any more, by the VM that still runs it
	for _, m := range machines {
		for _, f := range m.Folders {
			if m.Running() {
				for _, key := range spec.RunsLayers(f.Host) {
					running[key] = m.Name
				}
			}
		}
		agent := m.Labels[spec.LabelAgent]
		if m.Running() && agent != "" && (!ag.names[agent] || slices.Contains(ag.broken, agent)) {
			unknown = m.Name
		}
	}
	ents, _ := os.ReadDir(dir)
	for _, e := range ents {
		name := e.Name()
		if !e.IsDir() {
			continue
		}
		path := filepath.Join(dir, name)
		if key, ok := strings.CutPrefix(name, ".fill-"); ok {
			it := disk.Item{Kind: KindFill, Name: "layers/" + name, Path: path, Bytes: p.in.size(path), Why: "the staging folder of a layer fill that didn't finish"}
			if template.Building(dir, key) {
				it.Why = "a fill of layer " + key + " is using it"
				p.Kept = append(p.Kept, it)
			} else {
				p.Remove = append(p.Remove, it)
			}
			continue
		}
		if strings.HasPrefix(name, ".") {
			continue
		}
		it := disk.Item{Kind: KindLayer, Name: name, Path: path, Bytes: p.in.size(path)}
		users := ag.layers[name]
		if m := running[name]; m != "" && len(users) == 0 {
			it.Why = "a running VM (" + m + ") uses it"
			p.Kept = append(p.Kept, it)
			continue
		}
		slices.Sort(users)
		switch {
		case len(users) > 0:
			it.Why = "used by " + strings.Join(slices.Compact(users), ", ")
			p.Kept = append(p.Kept, it)
		case template.Building(dir, name):
			it.Why = "a fill of it is running"
			p.Kept = append(p.Kept, it)
		case !listed:
			it.Why = "no plan uses it, but the VMs couldn't be checked"
			p.Kept = append(p.Kept, it)
		case unknown != "":
			it.Why = "no plan uses it, but " + unknown + " is running and isn't the mesh's to vouch for"
			p.Kept = append(p.Kept, it)
		default:
			it.Why = "no agent's plan uses it"
			p.Remove = append(p.Remove, it)
		}
	}
}

func (p *Plan) planBuildDirs() {
	dir := p.in.templates()
	ents, _ := os.ReadDir(dir)
	for _, e := range ents {
		rest, ok := strings.CutPrefix(e.Name(), template.TempPrefix)
		if !ok || !e.IsDir() {
			continue
		}
		hash, _, _ := strings.Cut(rest, "-")
		p.buildDir(filepath.Join(dir, e.Name()), "templates/"+e.Name(), hash, "the temp dir of a build that didn't finish")
	}
	bdir := filepath.Join(dir, "build")
	ents, _ = os.ReadDir(bdir)
	for _, e := range ents {
		if e.IsDir() {
			p.buildDir(filepath.Join(bdir, e.Name()), "templates/build/"+e.Name(), e.Name(), "the Smolfile and init.sh of a build that didn't finish")
		}
	}
}

func (p *Plan) buildDir(path, name, hash, why string) {
	it := disk.Item{Kind: KindBuild, Name: name, Path: path, Bytes: p.in.size(path), Why: why}
	if template.Building(p.in.templates(), hash) {
		it.Why = "a build of template " + hash + " is using it"
		p.Kept = append(p.Kept, it)
		return
	}
	p.Remove = append(p.Remove, it)
}

func (p *Plan) planState(machines []smolvm.MachineInfo, ag agents) {
	dir := filepath.Join(p.in.Home, "state")
	ents, _ := os.ReadDir(dir)
	for _, e := range ents {
		if !e.IsDir() || ag.names[e.Name()] {
			continue
		}
		path := filepath.Join(dir, e.Name())
		it := disk.Item{Kind: KindState, Name: p.in.abbrev(path), Path: path, Bytes: p.in.size(path)}
		if m := mounter(machines, path); m != "" {
			it.Why = e.Name() + "'s logins and history; the running VM " + m + " has it mounted"
			p.Kept = append(p.Kept, it)
			continue
		}
		it.Why = e.Name() + "'s logins and conversation history (" + e.Name() + " isn't in mesh.yaml)"
		p.Remove = append(p.Remove, it)
	}
}

// planRex looks at the saved sessions of the Rex servers that ran with
// the home's Rex state dir: the one agentyard uses now is kept, and so is
// any that runs; the others' (a server -S named once, or an earlier
// address of this home) are removed.
func (p *Plan) planRex() {
	dir := filepath.Join(rexhome.StateDir(p.in.Home), "servers")
	ents, _ := os.ReadDir(dir)
	cur := ""
	if p.in.RexAddr != "" {
		cur = rexhome.StateKey(p.in.RexAddr)
	}
	for _, e := range ents {
		if !e.IsDir() {
			continue
		}
		path := filepath.Join(dir, e.Name())
		it := disk.Item{Kind: KindRexState, Name: p.in.abbrev(path), Path: path, Bytes: p.in.size(path) + p.in.size(path+".log")}
		switch pid := rexPID(path); {
		case e.Name() == cur:
			it.Why = "agentyard's Rex server's saved sessions: it restores them when it starts"
			p.Kept = append(p.Kept, it)
		case p.rexAlive(pid):
			it.Why = fmt.Sprintf("a Rex server that runs now (pid %d) saves its sessions here", pid)
			p.Kept = append(p.Kept, it)
		default:
			it.Why = "the saved sessions of a Rex server agentyard doesn't use now (one -S named, or an earlier address of this home); it isn't running"
			p.Remove = append(p.Remove, it)
		}
	}
}

func (p *Plan) rexAlive(pid int) bool { return p.in.Alive == nil || (pid > 0 && p.in.Alive(pid)) }

// rexPID is the pid of the Rex server that last held a server state dir
// (its snapshot.lock), 0 if none says.
func rexPID(dir string) int {
	b, err := os.ReadFile(filepath.Join(dir, "snapshot.lock"))
	if err != nil {
		return 0
	}
	var l struct {
		PID int `json:"pid"`
	}
	if json.Unmarshal(b, &l) != nil {
		return 0
	}
	return l.PID
}

// mounter is the running machine that has path mounted, if any.
func mounter(machines []smolvm.MachineInfo, path string) string {
	for _, m := range machines {
		if !m.Running() {
			continue
		}
		for _, f := range m.Folders {
			if filepath.Clean(f.Host) == path || strings.HasPrefix(path, filepath.Clean(f.Host)+"/") || strings.HasPrefix(filepath.Clean(f.Host), path+"/") {
				return m.Name
			}
		}
	}
	return ""
}

// ledgerFile remembers a removed template's pack digest, so a later
// `clean --seeds` can still tie its storage seed to it.
func ledgerFile(templates, hash string) string { return filepath.Join(templates, "."+hash+".digest") }

// planSecrets removes the copies of API keys of agents no longer in
// mesh.yaml.
func (p *Plan) planSecrets(ag agents) {
	cs, _ := creds.KeyCopies(p.in.Home, creds.KeyFiles(ag.specs))
	for _, c := range cs {
		if ag.names[c.Agent] {
			continue
		}
		p.Remove = append(p.Remove, disk.Item{Kind: KindSecret, Name: filepath.Base(c.File), Path: c.File,
			Why: c.Agent + " isn't in mesh.yaml: its API key copy goes (the source the config named stays)"})
	}
}

// Pruner is a VMs that can drop a pack's unpacked copy from smolvm's
// cache (*smolvm.CLI).
type Pruner interface {
	PrunePack(ctx context.Context, artifact string) error
}

// planShared plans the unpacked packs (Linux) of this home's templates
// that are gone or being removed: smolvm keeps each in vms/_shared/<id>,
// with <id>.artifact-source.json naming the pack it came from.
func (p *Plan) planShared(used map[string]string) {
	if p.in.Cache == "" {
		return
	}
	dir := filepath.Join(p.in.Cache, "vms", "_shared")
	srcs, _ := filepath.Glob(filepath.Join(dir, "*.artifact-source.json"))
	removing := map[string]bool{}
	for _, it := range p.Remove {
		if it.Kind == KindTemplate {
			removing[it.Name] = true
		}
	}
	tdir := filepath.Clean(p.in.templates())
	for _, src := range srcs {
		b, err := os.ReadFile(src)
		if err != nil {
			continue
		}
		var a struct {
			Path string `json:"canonical_path"`
		}
		if json.Unmarshal(b, &a) != nil || filepath.Dir(filepath.Clean(a.Path)) != tdir {
			continue
		}
		hash, ok := strings.CutSuffix(filepath.Base(a.Path), ".smolmachine")
		if !ok {
			continue
		}
		id := strings.TrimSuffix(filepath.Base(src), ".artifact-source.json")
		path := filepath.Join(dir, id)
		it := disk.Item{Kind: KindShared, Name: id, Path: path, Bytes: p.in.size(path)}
		_, err = os.Stat(a.Path)
		switch {
		case removing[hash]:
			it.Why = "template " + hash + "'s unpacked copy in smolvm's cache; the template goes"
		case errors.Is(err, os.ErrNotExist):
			it.Why = "template " + hash + "'s unpacked copy in smolvm's cache; the template was removed"
		default:
			it.Why = "template " + hash + "'s unpacked copy in smolvm's cache"
			if u := used[hash]; u != "" {
				it.Why += " (" + u + ")"
			}
			p.Kept = append(p.Kept, it)
			continue
		}
		p.Remove = append(p.Remove, it)
	}
}

func (p *Plan) planSeeds(used map[string]string) {
	if p.in.Cache == "" {
		return
	}
	seeds, err := smolvm.Seeds(p.in.Cache)
	if err != nil {
		p.note("smolvm's seed cache couldn't be read: %v", err)
		return
	}
	if len(seeds) == 0 {
		return
	}
	dir := p.in.templates()
	// Which pack each seed was made from: this home's templates, as smolvm
	// recorded them in .digests, and the digests of templates clean
	// removed earlier (ledger files).
	live := map[string]string{} // artifact → hash of a template file here now
	gone := map[string]string{} // artifact → hash of a removed one
	ents, _ := os.ReadDir(dir)
	for _, e := range ents {
		if hash, ok := strings.CutSuffix(e.Name(), ".smolmachine"); ok && !strings.HasPrefix(hash, ".") {
			if d, ok := smolvm.SeedArtifact(p.in.Cache, filepath.Join(dir, e.Name())); ok {
				live[d] = hash
			}
		}
	}
	for _, e := range ents {
		rest, ok := strings.CutPrefix(e.Name(), ".")
		hash, ok2 := strings.CutSuffix(rest, ".digest")
		if !ok || !ok2 {
			continue
		}
		b, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if d := strings.TrimSpace(string(b)); err == nil && len(d) == 64 && live[d] == "" {
			gone[d] = hash
		}
	}
	removing := map[string]bool{}
	for _, it := range p.Remove {
		if it.Kind == KindTemplate {
			removing[it.Name] = true
		}
	}
	rep := &SeedReport{Dir: smolvm.SeedsDir(p.in.Cache), Budget: SeedBudget(os.Getenv)}
	stillTied := map[string]bool{} // ledger hashes with a seed that stays
	for _, s := range seeds {
		size := p.in.size(s.Dir)
		rep.Bytes += size
		it := disk.Item{Kind: KindSeed, Name: seedName(s.Dir), Path: s.Dir, Bytes: size}
		hash, isLive := live[s.Artifact]
		if !isLive {
			hash = gone[s.Artifact]
		}
		switch {
		case hash == "":
			rep.Other += size
			continue
		case isLive && used[hash] != "":
			rep.InUse += size
			it.Why = "seed of template " + hash + " (" + used[hash] + ")"
			p.Kept = append(p.Kept, it)
			continue
		}
		rep.Unused += size
		if isLive && !removing[hash] {
			// The template stays (it couldn't be removed): so does its seed.
			rep.Unused -= size
			rep.InUse += size
			it.Why = "seed of template " + hash + ", which is kept"
			p.Kept = append(p.Kept, it)
			continue
		}
		it.Why = "seed of template " + hash + ", which no agent uses"
		if !isLive {
			it.Why = "seed of template " + hash + ", removed earlier"
		}
		if p.in.Seeds {
			p.Remove = append(p.Remove, it)
			if !isLive {
				p.ledgers = append(p.ledgers, ledgerFile(dir, hash))
			}
		} else {
			if isLive {
				p.ledger[hash] = s.Artifact
			}
			stillTied[hash] = true
		}
	}
	// A ledger whose seed smolvm already evicted is no use any more.
	for d, hash := range gone {
		found := false
		for _, s := range seeds {
			found = found || s.Artifact == d
		}
		if !found && !stillTied[hash] {
			p.ledgers = append(p.ledgers, ledgerFile(dir, hash))
		}
	}
	p.Seeds = rep
}

// Result is what a clean did.
type Result struct {
	Removed []disk.Item `json:"removed"`
	Failed  []Failure   `json:"failed"`
	Freed   int64       `json:"freed_bytes"`
}

// Failure is an item clean couldn't remove.
type Failure struct {
	disk.Item
	Error string `json:"error"`
}

// Do removes the plan's items. Each is checked again first: a VM that
// started meanwhile, a template a build picked up, a seed smolvm is using
// are skipped (reported as failures).
func (p *Plan) Do(ctx context.Context) Result {
	var r Result
	var running map[string]bool
	if p.in.VMs != nil {
		if ms, err := p.in.VMs.Machines(ctx); err == nil {
			running = map[string]bool{}
			for _, m := range ms {
				running[m.Name] = m.Running()
				for _, f := range m.Folders {
					if m.Running() {
						running["mount:"+filepath.Clean(f.Host)] = true
					}
				}
			}
		}
	}
	for _, eng := range p.in.Containers {
		if running == nil {
			break
		}
		if cs, err := eng.List(ctx); err == nil {
			for _, m := range containerMounts(cs) {
				for _, f := range m.Folders {
					running["mount:"+filepath.Clean(f.Host)] = true
				}
			}
		}
	}
	fail := func(it disk.Item, err error) { r.Failed = append(r.Failed, Failure{Item: it, Error: err.Error()}) }
	seedUnlock := func() {}
	seedsLocked := false
	defer func() { seedUnlock() }()
	for _, it := range p.Remove {
		var err error
		switch it.Kind {
		case KindVM, KindBuildVM:
			switch {
			case running == nil:
				err = errors.New("smolvm couldn't list its machines just now")
			case running[it.Name]:
				err = errors.New("it's running now")
			default:
				err = p.in.VMs.Delete(ctx, it.Name)
			}
		case KindSandbox:
			if err = p.engine(KindSandbox).Delete(ctx, it.Name); err == nil && it.Path != "" {
				os.RemoveAll(it.Path) // its config.json, relay.json and runsc.log
			}
		case KindRootfs:
			err = p.removeLocked(p.in.templates(), it.Name, func() error {
				return p.engine(KindSandbox).RemoveImage(ctx, it.Path)
			})
		case KindContainer:
			if err = p.engine(KindContainer).Delete(ctx, it.Name); err == nil && it.Path != "" {
				os.RemoveAll(it.Path) // its devcontainer.json and relay.json
			}
		case KindImage:
			hash := strings.TrimSuffix(strings.TrimPrefix(it.Name, spec.ContainerImage("")), ":latest")
			if it.Path != "" {
				hash = strings.TrimSuffix(filepath.Base(it.Path), ".image")
			}
			err = p.removeLocked(p.in.templates(), hash, func() error {
				if err := p.engine(KindContainer).RemoveImage(ctx, it.Name); err != nil {
					return err
				}
				if it.Path != "" {
					os.Remove(it.Path)
				}
				return nil
			})
		case KindSecret:
			err = os.Remove(it.Path)
		case KindRexState:
			if pid := rexPID(it.Path); p.rexAlive(pid) {
				err = fmt.Errorf("a Rex server (pid %d) runs with it now", pid)
			} else if err = os.RemoveAll(it.Path); err == nil {
				os.Remove(it.Path + ".log")
			}
		case KindShared:
			if pr, ok := p.in.VMs.(Pruner); ok {
				err = pr.PrunePack(ctx, it.Name)
			} else {
				err = os.RemoveAll(it.Path)
			}
		case KindTemplate:
			err = p.removeLocked(p.in.templates(), it.Name, func() error {
				if d := p.ledger[it.Name]; d != "" {
					// Its seed stays (no --seeds): remember which it is.
					_ = os.WriteFile(ledgerFile(p.in.templates(), it.Name), []byte(d+"\n"), 0o644)
				}
				if err := os.Remove(it.Path); err != nil {
					return err
				}
				os.Remove(template.LockFile(p.in.templates(), it.Name))
				return nil
			})
		case KindBuild:
			hash := strings.TrimPrefix(filepath.Base(it.Path), template.TempPrefix)
			hash, _, _ = strings.Cut(hash, "-")
			err = p.removeLocked(p.in.templates(), hash, func() error { return os.RemoveAll(it.Path) })
			if err == nil {
				os.Remove(filepath.Join(p.in.templates(), "build")) // if empty
			}
		case KindLayer:
			err = p.removeLocked(p.in.layers(), it.Name, func() error {
				if err := os.RemoveAll(it.Path); err != nil {
					return err
				}
				os.Remove(template.LockFile(p.in.layers(), it.Name))
				return nil
			})
		case KindFill:
			key := strings.TrimPrefix(filepath.Base(it.Path), ".fill-")
			err = p.removeLocked(p.in.layers(), key, func() error { return os.RemoveAll(it.Path) })
		case KindState:
			if running["mount:"+it.Path] {
				err = errors.New("a running VM has it mounted now")
			} else {
				err = disk.Gone(func() error { return os.RemoveAll(it.Path) })
			}
		case KindSeed:
			if !seedsLocked {
				unlock, ok, lerr := smolvm.LockSeeds(p.in.Cache)
				switch {
				case lerr != nil:
					err = lerr
				case !ok:
					err = errors.New("smolvm is using its seed cache now; run agentyard clean --seeds again in a moment")
				default:
					seedUnlock, seedsLocked = unlock, true
				}
			}
			if err == nil {
				err = os.RemoveAll(it.Path)
				os.Remove(it.Path + ".lock")
			}
		}
		if err != nil && errors.Is(err, fs.ErrPermission) && it.Path != "" {
			// A rootless Docker agent's private files (another uid's):
			// give them back to this user, and try again.
			if rerr := userns.Reclaim(ctx, []string{it.Path}); rerr == nil {
				err = os.RemoveAll(it.Path)
			}
		}
		if err != nil {
			fail(it, err)
			continue
		}
		r.Removed = append(r.Removed, it)
		r.Freed += it.Bytes
	}
	for _, l := range p.ledgers {
		os.Remove(l)
	}
	return r
}

// removeLocked runs rm holding the build lock of hash (a template, in
// dir templates) or key (a layer, in dir layers), so no build or fill
// starts on what's being removed.
func (p *Plan) removeLocked(dir, hash string, rm func() error) error {
	unlock, ok, err := template.TryLock(dir, hash)
	if err != nil {
		return err
	}
	if !ok {
		return errors.New("a build or fill of " + hash + " started meanwhile")
	}
	defer unlock()
	return rm()
}

// Reclaim is the preflight's view of a plan: what clean frees, and the
// three biggest things this home has on disk.
func (p *Plan) Reclaim() disk.Reclaim {
	var all []disk.Item
	for _, it := range append(slices.Clone(p.Remove), p.Kept...) {
		if it.Kind != KindSeed {
			all = append(all, it)
		}
	}
	slices.SortStableFunc(all, func(a, b disk.Item) int { return cmp.Compare(b.Bytes, a.Bytes) })
	return disk.Reclaim{Biggest: all[:min(3, len(all))], Frees: p.Total}
}

// Usage is this home's disk use, for status.
type Usage struct {
	Templates int64 `json:"templates_bytes"`
	VMs       int64 `json:"vms_bytes"`
	Free      int64 `json:"free_bytes"`
	Frees     int64 `json:"clean_frees_bytes"`
}

// Usage sums the plan's templates and VMs (ours, used or not).
func (p *Plan) Usage() Usage {
	var u Usage
	for _, it := range append(slices.Clone(p.Remove), p.Kept...) {
		switch it.Kind {
		case KindTemplate:
			u.Templates += it.Bytes
		case KindVM, KindBuildVM:
			u.VMs += it.Bytes
		}
	}
	u.Frees = p.Total
	return u
}

// DiskCheck is the free-space preflight for a home: it checks the home's
// volume and smolvm's cache's, and says what agentyard clean would free.
// mesh is called at each check (the daemon's mesh changes).
func DiskCheck(home, userHome, cache string, mesh func() *config.Mesh, vms VMs) *disk.Check {
	return &disk.Check{
		Paths: []string{home, cache},
		Reclaim: func(ctx context.Context) disk.Reclaim {
			p, err := Make(ctx, Inputs{Home: home, UserHome: userHome, Mesh: mesh(), VMs: vms, Cache: cache})
			if err != nil {
				return disk.Reclaim{}
			}
			return p.Reclaim()
		},
	}
}

// Only is the plan with just the removals keep accepts (remove --purge:
// one agent's things).
func (p *Plan) Only(keep func(disk.Item) bool) *Plan {
	q := *p
	q.Remove, q.Total, q.ledgers = nil, 0, nil
	for _, it := range p.Remove {
		if keep(it) {
			q.Remove = append(q.Remove, it)
			q.Total += it.Bytes
		}
	}
	return &q
}

// Find is the first item of the plan (removals, then kept, then not ours)
// that match accepts.
func (p *Plan) Find(match func(disk.Item) bool) (disk.Item, string, bool) {
	for _, l := range []struct {
		items []disk.Item
		where string
	}{{p.Remove, "remove"}, {p.Kept, "kept"}, {p.NotOurs, "not_ours"}} {
		for _, it := range l.items {
			if match(it) {
				return it, l.where, true
			}
		}
	}
	return disk.Item{}, "", false
}

// seedName is a seed's folder name as a list shows it: the first 15 bytes
// of a long one, never part of a character.
func seedName(dir string) string {
	short := filepath.Base(dir)
	if len(short) > 20 {
		n := 15
		for n > 0 && !utf8.RuneStart(short[n]) {
			n--
		}
		short = short[:n] + "…"
	}
	return short
}
