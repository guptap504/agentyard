package cli

import (
	"context"
	"encoding/json"
	"github.com/guptap504/agentyard/internal/testpath"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/disk"
	"github.com/guptap504/agentyard/internal/driver/smolvm"
	"github.com/guptap504/agentyard/internal/layer"
	"github.com/guptap504/agentyard/internal/spec"
)

// fakeVMs is smolvm's machine list for clean, remove and status.
type fakeVMs struct {
	mu      sync.Mutex
	ms      []smolvm.MachineInfo
	deleted []string
	stopped []string
}

func (f *fakeVMs) Machines(context.Context) ([]smolvm.MachineInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.ms), nil
}

func (f *fakeVMs) Delete(_ context.Context, name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.deleted = append(f.deleted, name)
	f.ms = slices.DeleteFunc(f.ms, func(m smolvm.MachineInfo) bool { return m.Name == name })
	return nil
}

func (f *fakeVMs) Stop(_ context.Context, name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stopped = append(f.stopped, name)
	for i := range f.ms {
		if f.ms[i].Name == name {
			f.ms[i].State = "stopped"
		}
	}
	return nil
}

// sparse makes a file of n bytes that takes no room (sizes are measured
// with disk.Apparent in these tests).
func sparse(t *testing.T, path string, n int64) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := makeSparse(f); err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(n); err != nil {
		t.Fatal(err)
	}
}

// diskFixture is a home with things on disk: templates (one in use, one
// not), build leftovers, VMs of this home and others, state dirs and
// storage seeds.
type diskFixture struct {
	*fixture
	vms   *fakeVMs
	cache string
	dir   string // the agentyard home
	used  string // backend's template hash
	free  int64
}

const (
	unusedHash = "0123456789ab"
	buildHash  = "deadbeef0000"
)

func newDiskFixture(t *testing.T) *diskFixture {
	t.Helper()
	f := &diskFixture{fixture: newFixture(t), vms: &fakeVMs{}, cache: filepath.Join(t.TempDir(), "smolvm"), free: 30 * disk.GB}
	f.dir = filepath.Join(f.home, ".agentyard")
	m, err := config.LoadMesh(config.MeshFile(f.dir), f.home)
	if err != nil {
		t.Fatal(err)
	}
	s, err := spec.ResolveHeld(m, "backend", nil) // no daemon says its repo spec is approved
	if err != nil {
		t.Fatal(err)
	}
	f.used = s.TemplateHash()
	f.env.Smolvm, f.env.SmolvmCache, f.env.Size = f.vms, f.cache, disk.Apparent
	f.env.Free = func(string) (int64, error) { return f.free, nil }
	tpl := filepath.Join(f.dir, "templates")
	sparse(t, filepath.Join(tpl, f.used+".smolmachine"), 300_000_000)
	sparse(t, filepath.Join(tpl, unusedHash+".smolmachine"), 250_000_000)
	sparse(t, filepath.Join(tpl, "build", buildHash, "init.sh"), 2_000)
	sparse(t, filepath.Join(tpl, ".build-"+buildHash+"-123", buildHash), 100_000_000)
	sparse(t, filepath.Join(f.dir, "state", "backend", "claude", "history.jsonl"), 5_000_000)
	sparse(t, filepath.Join(f.dir, "state", "old", "claude", "history.jsonl"), 12_000_000)
	sparse(t, filepath.Join(f.dir, "state", "gone", "claude", "history.jsonl"), 1_000_000)
	home := spec.HomeID(f.dir)
	vm := func(name, st string, labels map[string]string, state string, size int64) {
		mi := smolvm.MachineInfo{Name: name, State: st, Labels: labels}
		if state != "" {
			mi.Folders = []smolvm.Folder{{Host: state, Guest: "/state", Mode: "rw"}}
		}
		f.vms.ms = append(f.vms.ms, mi)
		sparse(t, filepath.Join(smolvm.VMDir(f.cache, name), "storage.raw"), size)
	}
	vm("backend-agent", "running", map[string]string{spec.LabelAgent: "backend", spec.LabelTemplate: f.used, spec.LabelHome: home}, filepath.Join(f.dir, "state", "backend"), 900_000_000)
	vm("old-agent", "stopped", map[string]string{spec.LabelAgent: "old", spec.LabelTemplate: unusedHash}, filepath.Join(f.dir, "state", "old"), 600_000_000)
	vm("gone-agent", "running", map[string]string{spec.LabelAgent: "gone", spec.LabelTemplate: f.used, spec.LabelHome: home}, filepath.Join(f.dir, "state", "gone"), 700_000_000)
	vm("frontend-agent", "stopped", map[string]string{spec.LabelAgent: "frontend", spec.LabelTemplate: "aaaaaaaaaaaa", spec.LabelHome: "ffffffffffff"}, "/Users/someone/other-home/state/frontend", 800_000_000)
	vm("legacy-agent", "stopped", map[string]string{spec.LabelAgent: "legacy", spec.LabelTemplate: "bbbbbbbbbbbb"}, "/Users/someone/other-home/state/legacy", 500_000_000)
	vm("stray-agent", "stopped", nil, "", 100_000_000)
	vm("tessera", "running", nil, "", 400_000_000) // not agentyard's: not listed
	f.vms.ms = append(f.vms.ms, smolvm.MachineInfo{Name: "agentyard-build-" + buildHash, State: "stopped",
		Folders: []smolvm.Folder{{Host: filepath.Join(tpl, "build", buildHash), Guest: "/agentyard-build", Mode: "ro"}}})
	sparse(t, filepath.Join(smolvm.VMDir(f.cache, "agentyard-build-"+buildHash), "storage.raw"), 650_000_000)
	// Seeds: one per template here (smolvm recorded their digests), and
	// one from some other pack.
	seed := func(artifact string, size int64, of string) {
		dir := filepath.Join(smolvm.SeedsDir(f.cache), "v2-"+artifact+"-auto")
		sparse(t, filepath.Join(dir, "storage.raw"), size)
		os.WriteFile(filepath.Join(dir, "seed.json"), []byte(`{"format":2,"artifact":"`+artifact+`","storage_gib":20}`), 0o644)
		if of != "" {
			key, err := smolvm.DigestKey(of)
			if err != nil {
				t.Fatal(err)
			}
			os.MkdirAll(filepath.Join(smolvm.SeedsDir(f.cache), ".digests"), 0o755)
			os.WriteFile(filepath.Join(smolvm.SeedsDir(f.cache), ".digests", key), []byte(artifact), 0o644)
		}
	}
	seed(strings.Repeat("a", 64), 860_000_000, filepath.Join(tpl, f.used+".smolmachine"))
	seed(strings.Repeat("b", 64), 570_000_000, filepath.Join(tpl, unusedHash+".smolmachine"))
	seed(strings.Repeat("c", 64), 800_000_000, "")
	return f
}

func (f *diskFixture) normalize(s string) string {
	s = testpath.UnixUnder(strings.ReplaceAll(s, f.cache, "$CACHE"), "$CACHE")
	s = strings.ReplaceAll(s, f.used, "<used-hash>.") // 12 characters, so columns stay aligned
	return stepTime.ReplaceAllString(s, "  0.0s\n")
}

// stepTime is a failed step's elapsed time, which a slow machine makes
// 0.1s or more.
var stepTime = regexp.MustCompile(`  [0-9]+\.[0-9]s\n`)

// clean without --yes lists what it would remove, what it keeps and why,
// what isn't this home's, and the seed cache; it removes nothing.
func TestCleanDryRun(t *testing.T) {
	f := newDiskFixture(t)
	if code := f.run("clean"); code != 0 {
		t.Fatalf("clean: exit %d: %s", code, f.err)
	}
	f.golden(t, "clean-dry-run.txt", f.normalize(f.out.String()))
	if len(f.vms.deleted) > 0 {
		t.Errorf("a dry run deleted %v", f.vms.deleted)
	}
	if _, err := os.Stat(filepath.Join(f.dir, "templates", unusedHash+".smolmachine")); err != nil {
		t.Errorf("a dry run removed the template: %v", err)
	}
	// --json: the same plan.
	if code := f.run("clean", "--json"); code != 0 {
		t.Fatal(f.err)
	}
	var out struct {
		DryRun  bool        `json:"dry_run"`
		Remove  []disk.Item `json:"remove"`
		NotOurs []disk.Item `json:"not_ours"`
		Total   int64       `json:"total_bytes"`
		Seeds   struct {
			Unused int64 `json:"unused_bytes"`
			Other  int64 `json:"other_bytes"`
		} `json:"seeds"`
	}
	if err := json.Unmarshal(f.out.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if !out.DryRun || len(out.Remove) != 6 || len(out.NotOurs) != 3 || out.Total != 250_000_000+100_000_000+2_000+600_000_000+650_000_000+12_000_000 ||
		out.Seeds.Unused/1000 != 570_000 || out.Seeds.Other/1000 != 800_000 { // plus seed.json
		t.Errorf("json: %s", f.out)
	}
}

// clean --yes removes what the dry run listed, and nothing else; the seed
// of the removed template stays (no --seeds), but is remembered, so a later
// clean --seeds still removes it.
func TestCleanYes(t *testing.T) {
	f := newDiskFixture(t)
	if code := f.run("clean", "--yes"); code != 0 {
		t.Fatalf("clean --yes: exit %d: %s%s", code, f.out, f.err)
	}
	slices.Sort(f.vms.deleted)
	if !slices.Equal(f.vms.deleted, []string{"agentyard-build-" + buildHash, "old-agent"}) {
		t.Errorf("deleted %v", f.vms.deleted)
	}
	tpl := filepath.Join(f.dir, "templates")
	for path, want := range map[string]bool{
		filepath.Join(tpl, unusedHash+".smolmachine"):  false,
		filepath.Join(tpl, f.used+".smolmachine"):      true,
		filepath.Join(tpl, "build"):                    false,
		filepath.Join(tpl, ".build-"+buildHash+"-123"): false,
		filepath.Join(f.dir, "state", "old"):           false,
		filepath.Join(f.dir, "state", "gone"):          true, // mounted by a running VM
		filepath.Join(f.dir, "state", "backend"):       true,
		filepath.Join(tpl, "."+unusedHash+".digest"):   true, // its seed stays: remembered
	} {
		if _, err := os.Stat(path); (err == nil) != want {
			t.Errorf("%s exists = %v, want %v", path, err == nil, want)
		}
	}
	if !strings.Contains(f.out.String(), "removed VM old-agent (0.6 GB)\n") || !strings.Contains(f.out.String(), "freed 1.6 GB; 30.0 GB free now\n") {
		t.Errorf("output:\n%s", f.out)
	}
	// clean --seeds: the remembered seed goes, the others stay.
	if code := f.run("clean", "--seeds", "--yes"); code != 0 {
		t.Fatalf("clean --seeds --yes: exit %d: %s%s", code, f.out, f.err)
	}
	seeds := smolvm.SeedsDir(f.cache)
	for a, want := range map[string]bool{"a": true, "b": false, "c": true} {
		if _, err := os.Stat(filepath.Join(seeds, "v2-"+strings.Repeat(a, 64)+"-auto")); (err == nil) != want {
			t.Errorf("seed %s exists = %v, want %v", a, err == nil, want)
		}
	}
	if _, err := os.Stat(filepath.Join(tpl, "."+unusedHash+".digest")); err == nil {
		t.Error("the ledger outlived its seed")
	}
	if !strings.Contains(f.out.String(), "removed seed v2-bbbbbbbbbbbb… (0.6 GB)") {
		t.Errorf("output:\n%s", f.out)
	}
}

// A build with too little free space fails before any smolvm call, at the
// template step, saying how much is free, how much it needs, the biggest
// things agentyard has, and what clean would free.
func TestBuildPreflight(t *testing.T) {
	f := newDiskFixture(t)
	os.Remove(filepath.Join(f.dir, "templates", f.used+".smolmachine"))
	f.free = 1_300_000_000
	code := f.run("build", "backend")
	if code != 1 {
		t.Fatalf("build: exit %d", code)
	}
	f.golden(t, "build-preflight.txt", f.normalize(f.out.String()+"--- stderr\n"+f.err.String()))
	if len(f.vms.deleted) > 0 {
		t.Errorf("smolvm was called: %v", f.vms.deleted)
	}
	if _, err := os.Stat(filepath.Join(f.dir, "templates", "build", f.used)); err == nil {
		t.Error("the build wrote its files")
	}
}

// status shows the disk line, and warns under 5 GB free.
func TestStatusDisk(t *testing.T) {
	f := newDiskFixture(t)
	f.free = 4_200_000_000
	if code := f.run("status"); code != 0 {
		t.Fatalf("status: exit %d: %s", code, f.err)
	}
	out := f.out.String()
	if !strings.Contains(out, "disk:   templates 0.6 GB, VMs 2.9 GB, free 4.2 GB\n") ||
		!strings.Contains(out, "warning: only 4.2 GB free on the volume of ~/.agentyard (under 5.0 GB): builds and VM creates may fail; agentyard clean frees 1.6 GB\n") {
		t.Errorf("status:\n%s", out)
	}
	if code := f.run("status", "--json"); code != 0 {
		t.Fatal(f.err)
	}
	var st struct {
		Disk struct {
			Templates int64 `json:"templates_bytes"`
			Free      int64 `json:"free_bytes"`
			Low       bool  `json:"low"`
		} `json:"disk"`
	}
	if err := json.Unmarshal(f.out.Bytes(), &st); err != nil || st.Disk.Templates != 550_000_000 || st.Disk.Free != 4_200_000_000 || !st.Disk.Low {
		t.Errorf("status --json: %s", f.out)
	}
}

// remove stops a running agent first. Without --purge it says
// what's left behind; --purge deletes the VM, the state dir and a template
// nothing else uses.
func TestRemoveLeftovers(t *testing.T) {
	f := newDiskFixture(t)
	// infra: a running VM of this home, a state dir, a template of its own.
	m, _ := config.LoadMesh(config.MeshFile(f.dir), f.home)
	s, err := spec.Resolve(m, "infra")
	if err != nil {
		t.Fatal(err)
	}
	h := s.TemplateHash()
	sparse(t, filepath.Join(f.dir, "templates", h+".smolmachine"), 280_000_000)
	sparse(t, filepath.Join(f.dir, "state", "infra", "claude", "x"), 3_000_000)
	f.vms.ms = append(f.vms.ms, smolvm.MachineInfo{Name: "infra-agent", State: "running",
		Labels:  map[string]string{spec.LabelAgent: "infra", spec.LabelTemplate: h, spec.LabelHome: spec.HomeID(f.dir)},
		Folders: []smolvm.Folder{{Host: filepath.Join(f.dir, "state", "infra"), Guest: "/state"}}})
	sparse(t, filepath.Join(smolvm.VMDir(f.cache, "infra-agent"), "storage.raw"), 700_000_000)

	if code := f.run("remove", "infra"); code != 0 {
		t.Fatalf("remove of a running agent: exit %d %s", code, f.err)
	}
	if !slices.Equal(f.vms.stopped, []string{"infra-agent"}) || len(f.vms.deleted) > 0 {
		t.Errorf("stopped %v, deleted %v", f.vms.stopped, f.vms.deleted)
	}
	// infra's template is frontend's and lead's too: it stays.
	if want := "infra: stopped\nremoved infra (also from orchestrator.lead.coordinates, peers.backend)\n" +
		"left behind: VM infra-agent (0.7 GB), state dir ~/.agentyard/state/infra (3 MB: its logins and conversation history)\n" +
		"agentyard clean removes them later (0.7 GB); agentyard remove --purge deletes them at once\n" +
		"kept: template " + h + " (used by backend, frontend, lead)\n"; f.out.String() != want {
		t.Errorf("remove:\n%s\nwant:\n%s", f.out, want)
	}
	// The --purge it (and the app's dialog) speaks of works afterwards too.
	if code := f.run("remove", "infra", "--purge"); code != 0 {
		t.Fatalf("remove --purge after remove: exit %d %s", code, f.err)
	}
	if out := f.out.String(); !strings.Contains(out, "deleted VM infra-agent (0.7 GB)\n") || !strings.Contains(out, "deleted state dir ~/.agentyard/state/infra (3 MB)") ||
		!slices.Equal(f.vms.deleted, []string{"infra-agent"}) {
		t.Errorf("remove --purge after remove: deleted %v\n%s", f.vms.deleted, out)
	}
	if code := f.run("remove", "nobody", "--purge"); code == 0 || !strings.Contains(f.err.String(), `no agent "nobody"`) {
		t.Errorf("remove --purge of nothing: exit %d %s", code, f.err)
	}

	// --purge: legacy-agent is another home's (left alone); frontend's own
	// VM and state dir go; its template stays if another agent uses it.
	f2 := newDiskFixture(t)
	for i, m := range f2.vms.ms {
		if m.Name == "frontend-agent" {
			f2.vms.ms[i].Labels[spec.LabelHome] = spec.HomeID(f2.dir)
		}
	}
	sparse(t, filepath.Join(f2.dir, "state", "frontend", "claude", "x"), 4_000_000)
	m2, _ := config.LoadMesh(config.MeshFile(f2.dir), f2.home)
	fs, _ := spec.Resolve(m2, "frontend")
	shared := fs.TemplateHash() == f2.used
	if code := f2.run("remove", "frontend", "--purge"); code != 0 {
		t.Fatalf("remove --purge: exit %d %s", code, f2.err)
	}
	out := f2.out.String()
	if !strings.Contains(out, "deleted state dir ~/.agentyard/state/frontend (4 MB): frontend's logins and conversation history are gone\n") ||
		!strings.Contains(out, "deleted VM frontend-agent (0.8 GB)\n") {
		t.Errorf("remove --purge:\n%s", out)
	}
	if shared != strings.Contains(out, "kept: template") {
		t.Errorf("template shared=%v:\n%s", shared, out)
	}
	if !slices.Equal(f2.vms.deleted, []string{"frontend-agent"}) {
		t.Errorf("deleted %v", f2.vms.deleted)
	}
}

// clean removes layers no agent lists, a fill's leftovers, and keeps the
// layers agents use; with a running VM the mesh doesn't know, an unused
// layer is kept too (that VM may be using it).
func TestCleanLayers(t *testing.T) {
	f := newDiskFixture(t)
	gone := slices.IndexFunc(f.vms.ms, func(m smolvm.MachineInfo) bool { return m.Name == "gone-agent" })
	goneVM := f.vms.ms[gone]
	f.vms.ms = slices.Delete(f.vms.ms, gone, gone+1)
	m, _ := config.LoadMesh(config.MeshFile(f.dir), f.home)
	s, _ := spec.Resolve(m, "backend")
	tools, err := s.ToolLayers()
	if err != nil || len(tools) == 0 {
		t.Fatalf("backend's layers: %v %v", tools, err)
	}
	layers := filepath.Join(f.dir, layer.Dir)
	used := filepath.Join(layers, tools[0].Key())
	unused := filepath.Join(layers, "go-1.20.0-arm64-deadbeef")
	staging := filepath.Join(layers, ".fill-node-26.15.1-arm64-cafef00d")
	sparse(t, filepath.Join(used, "bin", "claude"), 200_000_000)
	sparse(t, filepath.Join(unused, "bin", "go"), 70_000_000)
	sparse(t, filepath.Join(staging, "bin", "node"), 30_000_000)
	fillVM := spec.LayerVMName("node-26.15.1-arm64-cafef00d")
	f.vms.ms = append(f.vms.ms, smolvm.MachineInfo{Name: fillVM, State: "stopped", Folders: []smolvm.Folder{{Host: staging, Guest: "/out", Mode: "rw"}}})

	if code := f.run("clean", "--json"); code != 0 {
		t.Fatal(f.err)
	}
	var out struct {
		Remove []disk.Item `json:"remove"`
		Kept   []disk.Item `json:"kept"`
	}
	if err := json.Unmarshal(f.out.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	has := func(items []disk.Item, kind, name string) bool {
		return slices.ContainsFunc(items, func(it disk.Item) bool { return it.Kind == kind && it.Name == name })
	}
	if !has(out.Remove, "layer", "go-1.20.0-arm64-deadbeef") || !has(out.Remove, "fill", "layers/.fill-node-26.15.1-arm64-cafef00d") || !has(out.Remove, "build_vm", fillVM) {
		t.Errorf("remove: %+v", out.Remove)
	}
	if !has(out.Kept, "layer", tools[0].Key()) || has(out.Remove, "layer", tools[0].Key()) {
		t.Errorf("backend's layer isn't kept: %+v", out.Kept)
	}
	if code := f.run("clean", "--yes"); code != 0 {
		t.Fatalf("clean --yes: %d %s", code, f.err)
	}
	for path, want := range map[string]bool{used: true, unused: false, staging: false} {
		if _, err := os.Stat(path); (err == nil) != want {
			t.Errorf("%s exists = %v, want %v", path, err == nil, want)
		}
	}

	// A running VM the mesh doesn't know may use any layer: keep them.
	sparse(t, filepath.Join(unused, "bin", "go"), 70_000_000)
	f.vms.ms = append(f.vms.ms, goneVM)
	if code := f.run("clean", "--json"); code != 0 {
		t.Fatal(f.err)
	}
	if !strings.Contains(f.out.String(), `"name":"go-1.20.0-arm64-deadbeef"`) || !strings.Contains(f.out.String(), "gone-agent is running and isn't the mesh's to vouch for") {
		t.Errorf("with gone-agent running: %s", f.out)
	}
}
