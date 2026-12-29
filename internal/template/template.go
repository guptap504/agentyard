// Package template is the real driver.Templates: it builds a packed
// template from a spec.TemplatePlan (Smolfile init on a build VM, then
// `pack create --from-vm`, §2.1) into <home>/templates/<hash>.smolmachine.
//
// A build is atomic (packed into a temp dir, then renamed into place) and
// locked per hash, in-process and across processes (flock), so two spawns
// never build the same template twice.
package template

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/guptap504/agentyard/internal/disk"
	"github.com/guptap504/agentyard/internal/driver"
	toollayer "github.com/guptap504/agentyard/internal/layer"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/sys"
)

// Marker is the file init.sh writes once the toolchain is installed.
const Marker = "/etc/agentyard-template"

// Smolvm runs smolvm command lines; *smolvm.CLI implements it.
type Smolvm interface {
	Command(ctx context.Context, argv []string) ([]byte, error)
	Delete(ctx context.Context, name string) error
}

// LineStreamer is a Smolvm that can also hand over a command's output
// lines (stdout and stderr) as it prints them; *smolvm.CLI implements it.
// The builder reports them as template.output progress (shown with -v).
type LineStreamer interface {
	CommandLines(ctx context.Context, argv []string, line func(string)) ([]byte, error)
}

// Images is a runner that can say whether an image exists (a dev
// container engine, *container.CLI): an image template's marker file is
// only good while its image is there.
type Images interface {
	HaveImage(ctx context.Context, tag string) bool
}

// Progress is one step of a build, for the "building…" state.
type Progress struct {
	Hash string
	Step int // 1-based
	Of   int
	What string // "machine create", "machine start (runs init)", …
}

// Builder builds and caches templates.
type Builder struct {
	VM Smolvm
	// OnProgress, if set, is called as each build step starts.
	OnProgress func(Progress)
	// Disk, if set, is the free-space preflight a build runs before its
	// first smolvm call: too little room fails it with a *disk.ErrNoSpace.
	Disk *disk.Check
	// Memory, if set, is what a build in a VM may still take: less than the
	// VM has fails it, before its first smolvm call, with a *sys.ErrNoMemory.
	Memory func() (sys.Memory, bool)

	mu    sync.Mutex
	locks map[string]*sync.Mutex
}

var _ driver.Templates = (*Builder)(nil)

// Have reports whether the packed template and every layer it lists
// exist.
func (b *Builder) Have(ctx context.Context, t spec.TemplatePlan) (bool, error) {
	ok, err := b.haveTemplate(ctx, t)
	if !ok || err != nil {
		return ok, err
	}
	for _, l := range t.Layers {
		if !HaveLayer(l) {
			return false, nil
		}
	}
	return true, nil
}

// HaveLayer reports whether a layer's folder exists (a fill renames it into
// place only once complete).
func HaveLayer(l spec.LayerPlan) bool {
	fi, err := os.Stat(l.Path)
	return err == nil && fi.IsDir()
}

// haveTemplate is haveFile, and for an image template, its image too.
func (b *Builder) haveTemplate(ctx context.Context, t spec.TemplatePlan) (bool, error) {
	ok, err := haveFile(t)
	if !ok || err != nil || t.Image == "" {
		return ok, err
	}
	if im, isIm := b.VM.(Images); isIm && !im.HaveImage(ctx, t.Image) {
		return false, nil
	}
	return true, nil
}

func haveFile(t spec.TemplatePlan) (bool, error) {
	fi, err := os.Stat(t.Path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !fi.Mode().IsRegular() || fi.Size() == 0 {
		return false, nil
	}
	if t.Image == "" && strings.HasSuffix(t.Path, ".smolmachine") {
		if _, err := os.Stat(ClosedMark(t.Path)); err != nil {
			return false, nil // packed by an older agentyard: built again
		}
	}
	return true, nil
}

// ClosedMark is the file a build writes beside a pack it made closed, with
// machine update --no-net. An older agentyard packed templates with
// --outbound-localhost-only, a policy that reaches the host, and smolvm
// 1.45 refuses to make a machine from such a pack. A pack without the
// mark is built again, at the same path: the machines made from the old
// one keep running, as they never read it again.
func ClosedMark(path string) string {
	dir, base := filepath.Split(path)
	return filepath.Join(dir, "."+strings.TrimSuffix(base, ".smolmachine")+".closed")
}

// Build writes t.Files and runs t.Build, packing into a temp dir that is
// renamed into place, then fills each of t.Layers that's missing. If
// another build of the same hash (or fill of a layer) finished while this
// one waited for its lock, that step is skipped.
//
// Each step is reported to progress.From(ctx) as template.step (i of n,
// what, how long), and its output lines as template.output.
func (b *Builder) Build(ctx context.Context, t spec.TemplatePlan) error {
	if err := b.buildTemplate(ctx, t); err != nil {
		return err
	}
	for _, l := range t.Layers {
		if err := b.fill(ctx, l); err != nil {
			return err
		}
	}
	return nil
}

func (b *Builder) buildTemplate(ctx context.Context, t spec.TemplatePlan) error {
	if ok, err := b.haveTemplate(ctx, t); err != nil || ok {
		return err
	}
	return b.buildLocked(ctx, t, false)
}

// buildLocked builds the template: if it isn't there, or with again, only if it is
// (Rebuild).
func (b *Builder) buildLocked(ctx context.Context, t spec.TemplatePlan, again bool) error {
	rep := progress.From(ctx)
	unlock, err := b.lock(ctx, filepath.Dir(t.Path), t.Hash, func() {
		rep.Info(progress.StepTemplate, "waiting for another build of template "+t.Hash+" to finish", nil)
	})
	if err != nil {
		return err
	}
	defer unlock()
	if ok, err := b.haveTemplate(ctx, t); err != nil || ok != again {
		if ok {
			rep.Info(progress.StepTemplate, "another build made template "+t.Hash+" meanwhile", nil)
		}
		return err
	}
	if err := b.room("building the agent's template"); err != nil {
		return err
	}
	expect := ExpectedSize(filepath.Dir(t.Path))
	warn, err := b.Disk.Need(ctx, "build template "+t.Hash, BuildNeeds(expect), expect)
	if err != nil {
		return err
	}
	if warn != "" && again {
		return errLowDisk
	}
	if warn != "" {
		rep.Info(progress.StepTemplate, warn, map[string]any{"low_disk": true})
	}
	if t.Image != "" {
		return b.buildImage(ctx, t)
	}
	return b.build(ctx, t)
}

// room checks that what fits in memory.
func (b *Builder) room(what string) error {
	return sys.NeedMemory(b.Memory, what, spec.MinBuildMemory<<20)
}

// buildImage builds a dev container template: t.Build makes the image,
// then the marker file at t.Path names it.
func (b *Builder) buildImage(ctx context.Context, t spec.TemplatePlan) error {
	for _, f := range t.Files {
		if err := sys.WriteAtomic(f.Path, []byte(f.Content), 0o644); err != nil {
			return err
		}
	}
	rep := progress.From(ctx)
	for i, c := range t.Build {
		what := describe(c.Argv)
		if b.OnProgress != nil {
			b.OnProgress(Progress{Hash: t.Hash, Step: i + 1, Of: len(t.Build), What: what})
		}
		label := fmt.Sprintf("%d/%d %s", i+1, len(t.Build), what)
		detail := map[string]any{"i": i + 1, "of": len(t.Build), "what": what}
		rep.Start(progress.StepTemplateStep, label, detail)
		if _, err := b.command(ctx, c.Argv, rep); err != nil {
			return fmt.Errorf("template %s, step %d (%s): %w", t.Hash, i+1, what, err)
		}
		rep.OK(progress.StepTemplateStep, label, detail)
	}
	if im, ok := b.VM.(Images); ok && !im.HaveImage(ctx, t.Image) {
		return fmt.Errorf("template %s: the build made no image %s", t.Hash, t.Image)
	}
	if err := sys.WriteAtomic(t.Path, []byte(t.Image+"\n"), 0o644); err != nil {
		return err
	}
	os.RemoveAll(t.BuildDir)
	os.Remove(filepath.Dir(t.BuildDir))
	return nil
}

// DefaultSize is what a template is expected to take when there's none
// to compare with: Debian, git and Claude Code pack to about 0.3 GB.
const DefaultSize = 300_000_000

// ExpectedSize is how big a new template in dir is likely to be: the
// biggest one there, or DefaultSize.
func ExpectedSize(dir string) int64 {
	n := int64(DefaultSize)
	ents, _ := os.ReadDir(dir)
	for _, e := range ents {
		if !strings.HasSuffix(e.Name(), ".smolmachine") {
			continue
		}
		if fi, err := e.Info(); err == nil && fi.Mode().IsRegular() {
			n = max(n, fi.Size())
		}
	}
	return n
}

// BuildNeeds is the free space a build needs: the build VM's disk, the
// pack and its temp copy, about three times the template, and at least
// 3 GB.
func BuildNeeds(expect int64) int64 { return max(3*expect, 3*disk.GB) }

// LockFile is the cross-process build lock of one template hash.
func LockFile(templates, hash string) string {
	return filepath.Join(templates, "."+hash+".lock")
}

// TryLock takes hash's build lock if no build holds it, for agentyard clean
// to remove the template or its build leftovers meanwhile. ok is false if
// a build (in any process) holds it.
func TryLock(templates, hash string) (unlock func(), ok bool, err error) {
	f, err := os.OpenFile(LockFile(templates, hash), os.O_RDWR, 0)
	if errors.Is(err, os.ErrNotExist) {
		return func() {}, true, nil // never built here: nothing holds it
	}
	if err != nil {
		return nil, false, err
	}
	if err := sys.TryLock(f); err != nil {
		f.Close()
		if errors.Is(err, sys.ErrLocked) {
			return nil, false, nil
		}
		return nil, false, err
	}
	return func() { sys.Unlock(f); f.Close() }, true, nil
}

// Building reports whether a build of hash holds its lock now.
func Building(templates, hash string) bool {
	unlock, ok, err := TryLock(templates, hash)
	if err != nil {
		return false
	}
	if ok {
		unlock()
	}
	return !ok
}

// BuildVMPrefix starts every build machine's name (spec.PlanSpawn names
// it agentyard-build-<hash>).
const BuildVMPrefix = "agentyard-build-"

// TempPrefix starts the temp dir a build packs into, in the templates dir:
// .build-<hash>-<random>.
const TempPrefix = ".build-"

// command runs one build step, streaming its output lines to rep when the
// VM driver can.
func (b *Builder) command(ctx context.Context, argv []string, rep *progress.Reporter) ([]byte, error) {
	ls, ok := b.VM.(LineStreamer)
	if !ok {
		return b.VM.Command(ctx, argv)
	}
	var mu sync.Mutex
	failed := ""
	out, err := ls.CommandLines(ctx, argv, func(line string) {
		if d := toollayer.FailedDownload(line); d != "" {
			mu.Lock()
			failed = d
			mu.Unlock()
		}
		if rep != nil {
			rep.Info(progress.StepTemplateOutput, line, nil)
		}
	})
	mu.Lock()
	defer mu.Unlock()
	if err != nil && failed != "" {
		err = fmt.Errorf("%s: %w", failed, err)
	}
	return out, err
}

// renewals is how often a build machine that got stuck is made anew: killed, it
// may lose what its init wrote.
const renewals = 2

func stuckStart(argv []string, err error) bool {
	return errors.Is(err, driver.ErrStuck) && isCmd(argv, "machine", "start") && flag(argv, "--name") != ""
}

// renew deletes one that got stuck, for the n-th time.
func (b *Builder) renew(ctx context.Context, vm string, n int, rep *progress.Reporter) error {
	rep.Info(progress.StepTemplate, fmt.Sprintf("the build machine got stuck: making a new one (%d of %d)", n+1, renewals+1), nil)
	return b.VM.Delete(ctx, vm)
}

func (b *Builder) build(ctx context.Context, t spec.TemplatePlan) error {
	dir := filepath.Dir(t.Path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	for _, f := range t.Files {
		if err := sys.WriteAtomic(f.Path, []byte(f.Content), 0o644); err != nil {
			return err
		}
	}
	tmp, err := os.MkdirTemp(dir, TempPrefix+t.Hash+"-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	packOut := filepath.Join(tmp, t.Hash) // pack writes <out> (a stub) and <out>.smolmachine
	buildVM := ""
	steps := make([][]string, len(t.Build))
	for i, c := range t.Build {
		argv := append([]string(nil), c.Argv...)
		if isCmd(argv, "machine", "create") {
			buildVM = flag(argv, "--name")
		}
		if isCmd(argv, "pack", "create") {
			if !setFlag(argv, packOut, "-o", "--output") {
				return fmt.Errorf("template %s: the pack step has no -o", t.Hash)
			}
		}
		steps[i] = argv
	}
	if buildVM != "" {
		// A crashed earlier build may have left its machine behind.
		if err := b.VM.Delete(ctx, buildVM); err != nil {
			return err
		}
		defer func() {
			// The last step deletes it on success; this covers failures.
			cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
			defer cancel()
			b.VM.Delete(cctx, buildVM)
		}()
	}
	rep := progress.From(ctx)
	for i, renewed := 0, 0; i < len(steps); i++ {
		argv := steps[i]
		what := describe(argv)
		if b.OnProgress != nil {
			b.OnProgress(Progress{Hash: t.Hash, Step: i + 1, Of: len(steps), What: what})
		}
		label := fmt.Sprintf("%d/%d %s", i+1, len(steps), what)
		detail := map[string]any{"i": i + 1, "of": len(steps), "what": what}
		rep.Start(progress.StepTemplateStep, label, detail)
		if _, err := b.command(ctx, argv, rep); renewed < renewals && stuckStart(argv, err) {
			renewed++
			if err := b.renew(ctx, buildVM, renewed, rep); err != nil {
				return err
			}
			i = slices.IndexFunc(steps, func(a []string) bool { return isCmd(a, "machine", "create") }) - 1
			continue
		} else if err != nil {
			return fmt.Errorf("template %s, step %d (%s): %w", t.Hash, i+1, what, err)
		}
		rep.OK(progress.StepTemplateStep, label, detail)
		if isCmd(argv, "machine", "start") && buildVM != "" {
			// init.sh writes the marker last: a pack of a machine whose
			// init failed would still boot (P5), so check before packing.
			check := []string{"smolvm", "machine", "exec", "--name", buildVM, "--", "cat", Marker}
			if _, err := b.VM.Command(ctx, check); err != nil {
				return fmt.Errorf("template %s: init didn't finish (no %s): %w", t.Hash, Marker, err)
			}
		}
	}
	built := packOut + ".smolmachine"
	if _, err := os.Stat(built); err != nil {
		// On Windows the stub is <out>.exe, and its assets <out>.exe.smolmachine.
		if _, werr := os.Stat(packOut + ".exe.smolmachine"); werr == nil {
			built = packOut + ".exe.smolmachine"
		}
	}
	if fi, err := os.Stat(built); err != nil || fi.Size() == 0 {
		return fmt.Errorf("template %s: pack wrote no %s", t.Hash, filepath.Base(built))
	}
	if err := os.Rename(built, t.Path); err != nil {
		return err
	}
	if err := sys.WriteAtomic(ClosedMark(t.Path), []byte("no-net\n"), 0o644); err != nil {
		return err
	}
	os.RemoveAll(t.BuildDir)            // just the Smolfile and init.sh, kept on failure
	os.Remove(filepath.Dir(t.BuildDir)) // templates/build, if no other build is using it
	return nil
}

// lock serialises builds of one template hash or layer key: a mutex
// within this process, and a flock on <dir>/.<key>.lock across processes.
func (b *Builder) lock(ctx context.Context, dir, key string, waiting func()) (func(), error) {
	b.mu.Lock()
	if b.locks == nil {
		b.locks = map[string]*sync.Mutex{}
	}
	m := b.locks[dir+"/"+key]
	if m == nil {
		m = &sync.Mutex{}
		b.locks[dir+"/"+key] = m
	}
	b.mu.Unlock()
	if !m.TryLock() {
		waiting()
		m.Lock()
	}

	if err := os.MkdirAll(dir, 0o755); err != nil {
		m.Unlock()
		return nil, err
	}
	f, err := os.OpenFile(LockFile(dir, key), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		m.Unlock()
		return nil, err
	}
	if err = sys.TryLock(f); err != nil {
		waiting()
		if errors.Is(err, sys.ErrLocked) {
			err = sys.Lock(ctx, f, 250*time.Millisecond)
		}
	}
	if err != nil {
		f.Close()
		m.Unlock()
		return nil, err
	}
	return func() {
		sys.Unlock(f)
		f.Close()
		m.Unlock()
	}, nil
}

// LayerNeeds is the free space a fill needs: the layer on the fill VM's
// disk and its copy in the layers folder.
const LayerNeeds = 2 * disk.GB

// fill fills one layer, if it's still missing once its lock is held.
func (b *Builder) fill(ctx context.Context, l spec.LayerPlan) error {
	if HaveLayer(l) {
		return nil
	}
	rep := progress.From(ctx)
	dir := filepath.Dir(l.Path)
	unlock, err := b.lock(ctx, dir, l.Key, func() {
		rep.Info(progress.StepTemplate, "waiting for another fill of layer "+l.Title+" to finish", nil)
	})
	if err != nil {
		return err
	}
	defer unlock()
	if HaveLayer(l) {
		return nil
	}
	if err := b.room("installing " + l.Title); err != nil {
		return err
	}
	warn, err := b.Disk.Need(ctx, "fill layer "+l.Title, LayerNeeds, LayerNeeds/4)
	if err != nil {
		return err
	}
	if warn != "" {
		rep.Info(progress.StepTemplate, warn, map[string]any{"low_disk": true})
	}
	if err := os.RemoveAll(l.Staging); err != nil {
		return err
	}
	if err := os.MkdirAll(l.Staging, 0o755); err != nil {
		return err
	}
	done := false
	defer func() {
		if !done {
			os.RemoveAll(l.Staging)
		}
	}()
	vm := ""
	if len(l.Cmds) > 0 {
		vm = flag(l.Cmds[0].Argv, "--name")
	}
	if vm != "" {
		if err := b.VM.Delete(ctx, vm); err != nil { // a crashed fill's
			return err
		}
		defer func() {
			cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
			defer cancel()
			b.VM.Delete(cctx, vm)
		}()
	}
	rep.Info(progress.StepTemplate, fmt.Sprintf("filling layer %s (%s) from %s", l.Title, l.Key, strings.Join(l.Hosts, ", ")), map[string]any{"layer": l.Key})
	for i, renewed := 0, 0; i < len(l.Cmds); i++ {
		c := l.Cmds[i]
		what := describe(c.Argv)
		if isCmd(c.Argv, "machine", "exec") || isCmd(c.Argv, "gvisor", "run") || describe(c.Argv) == "run" {
			what = "install " + l.Title
		}
		if b.OnProgress != nil {
			b.OnProgress(Progress{Hash: l.Key, Step: i + 1, Of: len(l.Cmds), What: what})
		}
		label := fmt.Sprintf("layer %s %d/%d %s", l.Name, i+1, len(l.Cmds), what)
		detail := map[string]any{"i": i + 1, "of": len(l.Cmds), "what": what, "layer": l.Key}
		rep.Start(progress.StepTemplateStep, label, detail)
		if _, err := b.command(ctx, c.Argv, rep); renewed < renewals && stuckStart(c.Argv, err) {
			renewed++
			if err := b.renew(ctx, vm, renewed, rep); err != nil {
				return err
			}
			i = slices.IndexFunc(l.Cmds, func(c spec.Cmd) bool { return isCmd(c.Argv, "machine", "create") }) - 1
			continue
		} else if err != nil {
			return fmt.Errorf("layer %s, step %d (%s): %w", l.Ref(), i+1, what, err)
		}
		rep.OK(progress.StepTemplateStep, label, detail)
	}
	if err := os.Rename(l.Staging, l.Path); err != nil {
		return err
	}
	done = true
	return nil
}

func isCmd(argv []string, group, verb string) bool {
	return len(argv) > 2 && filepath.Base(argv[0]) == "smolvm" && argv[1] == group && argv[2] == verb
}

func flag(argv []string, name string) string {
	for i := 0; i+1 < len(argv); i++ {
		if argv[i] == name {
			return argv[i+1]
		}
	}
	return ""
}

func setFlag(argv []string, value string, names ...string) bool {
	for i := 0; i+1 < len(argv); i++ {
		if slices.Contains(names, argv[i]) {
			argv[i+1] = value
			return true
		}
	}
	return false
}

func describe(argv []string) string {
	if len(argv) < 3 {
		return strings.Join(argv, " ")
	}
	if base := filepath.Base(argv[0]); base == "docker" || base == "podman" {
		switch argv[1] {
		case "build":
			return "image build (runs init)"
		case "run":
			return "run"
		}
		return argv[1]
	}
	if argv[0] == "gvisor" {
		switch argv[1] {
		case "pull":
			return "pull " + argv[2]
		case "run":
			return "run (init in a sandbox)"
		case "commit":
			return "commit"
		}
	}
	d := argv[1] + " " + argv[2]
	if d == "machine start" {
		d += " (runs init)"
	}
	return d
}
