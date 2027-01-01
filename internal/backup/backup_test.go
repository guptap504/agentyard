package backup

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/schedule"
	"github.com/guptap504/agentyard/internal/sys"
)

var at = time.Date(2026, 12, 27, 15, 4, 5, 0, time.UTC)

// computer is an agentyard home in a user's home folder, with files in it.
type computer struct {
	t           *testing.T
	home, users string
}

func newComputer(t *testing.T, files map[string]string) computer {
	c := computer{t, "", t.TempDir()}
	c.home = filepath.Join(c.users, ".agentyard")
	for name, text := range files {
		if err := sys.WriteAtomic(filepath.Join(c.home, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return c
}

func (c computer) read(name string) string {
	b, err := os.ReadFile(filepath.Join(c.home, name))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		c.t.Fatal(err)
	}
	return string(b)
}

// all is every file there and what's in it.
func (c computer) all() map[string]string {
	out := map[string]string{}
	_ = filepath.WalkDir(c.home, func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && !strings.HasSuffix(p, ".lock") {
			rel, _ := filepath.Rel(c.home, p)
			out[filepath.ToSlash(rel)] = c.read(rel)
		}
		return nil
	})
	return out
}

func (c computer) save() string {
	c.t.Helper()
	b, err := Make(Source{Home: c.home, UserHome: c.users, Version: "0.9.2", Computer: "Old Mac", OS: "darwin", App: json.RawMessage(`{"prefs":{"theme":"dark"}}`)}, at)
	if err != nil {
		c.t.Fatal(err)
	}
	path := filepath.Join(c.t.TempDir(), Name(at))
	if err := b.Save(path); err != nil {
		c.t.Fatal(err)
	}
	return path
}

func (c computer) open(path string) (*Backup, Plan) {
	c.t.Helper()
	b, err := Open(path)
	if err != nil {
		c.t.Fatal(err)
	}
	p, err := b.Plan(c.home, c.users)
	if err != nil {
		c.t.Fatal(err)
	}
	return b, p
}

const (
	oldMesh = `version: 1
hosts:
  box: { url: ssh://me@box, home: ~/.agentyard-abc123, as: mac-2 }
projects:
  web: { path: ~/code/web, mcp: { db: { command: [db], env: { KEY: S3CR3T } } }, auth: { claude: { api_key: "keychain:web-key" } } }
  api@box: {}
peers:
  web: [api@box]
`
	oldListed = `{"box":["api","gone"]}`
	forwards  = `[{"agent":"web","port":3000,"local":3001}]`
)

func oldComputer(t *testing.T) computer {
	return newComputer(t, map[string]string{"mesh.yaml": oldMesh, "id": "abc123\n", "listed.json": oldListed, "forwards.json": forwards, "lenders.json": `{"of":{"claude":"box"}}`,
		// What a backup has nothing of.
		"secrets/claude-token": "S3CR3T", "secrets/a2a-token": "S3CR3T", "runtime/swap/ca.key": "S3CR3T", "state/web/history": "S3CR3T", "audit.db": "S3CR3T"})
}

// The computer was erased: the new one has everything, and its id.
func TestRoundTrip(t *testing.T) {
	old := oldComputer(t)
	path := old.save()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	z, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, f := range z.File {
		names = append(names, f.Name)
		if b, err := read(f); err != nil || bytes.Contains(b, []byte("S3CR3T")) || bytes.Contains(b, []byte(old.users)) {
			t.Errorf("%s has a secret or the home folder in it (%v):\n%s", f.Name, err, b)
		}
	}
	slices.Sort(names)
	if want := []string{"app.json", "forwards.json", "id", "lenders.json", "listed.json", "manifest.json", "mesh.yaml"}; !slices.Equal(names, want) {
		t.Errorf("it has %q in it", names)
	}

	c := newComputer(t, nil)
	b, p := c.open(path)
	if p.SameID || !p.TakeID || p.Computer != "Old Mac" || len(p.Going) > 0 || !slices.Equal(p.Machines, []string{"box"}) {
		t.Errorf("the plan is %+v", p)
	}
	if want := []Agent{{Address: "web", Folder: "~/code/web", Missing: true}, {Address: "api@box"}}; !slices.Equal(p.Agents, want) {
		t.Errorf("the agents are %+v", p.Agents)
	}
	if want := []string{"web: mcp.db.env.KEY", "web: the API key for claude, in keychain:web-key"}; !slices.Equal(p.Again, want) {
		t.Errorf("to give again: %q", p.Again)
	}
	if len(c.all()) > 0 {
		t.Errorf("looking at it wrote %v", c.all())
	}
	done, err := b.Import(c.home, c.users, p.TakeID, nil, at)
	if err != nil {
		t.Fatal(err)
	}
	if done.Kept != "" || !done.Restart {
		t.Errorf("done: %+v", done)
	}
	got := c.all()
	if got["id"] != "abc123\n" || len(got) != 5 {
		t.Errorf("it has now %v", got)
	}
	var listed map[string][]string
	if json.Unmarshal([]byte(got["listed.json"]), &listed) != nil || !slices.Equal(listed["box"], []string{"api", "gone"}) {
		t.Errorf("listed.json is %s", got["listed.json"])
	}
	if !strings.Contains(got["lenders.json"], `"claude": "box"`) {
		t.Errorf("lenders.json is %s", got["lenders.json"])
	}
	m, err := config.LoadMesh(config.MeshFile(c.home), c.users)
	if err != nil || m.Host("box").As != "mac-2" || m.ProjectAt(config.Address{Name: "web"}).Path != filepath.Join(c.users, "code", "web") {
		t.Errorf("mesh.yaml: %v\n%s", err, got["mesh.yaml"])
	}
	// Once more: nothing to choose, nothing new, and nothing begins anew.
	b, p = c.open(path)
	if !p.SameID || !p.TakeID {
		t.Errorf("the second time: %+v", p)
	}
	if done, err = b.Import(c.home, c.users, true, nil, at); err != nil || done.Restart {
		t.Errorf("the second time: %+v, %v", done, err)
	}
}

// Over the setup it was made from, the keys that aren't in it stay.
func TestImportWhereItWasMade(t *testing.T) {
	old := oldComputer(t)
	path := old.save()
	text := strings.Replace(oldMesh, "version: 1\n", "version: 1\nself: later\n", 1)
	if err := os.WriteFile(filepath.Join(old.home, "mesh.yaml"), []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	b, p := old.open(path)
	if len(p.Again) > 0 || !p.SameID {
		t.Errorf("the plan is %+v", p)
	}
	done, err := b.Import(old.home, old.users, true, []byte("{}"), at)
	if err != nil {
		t.Fatal(err)
	}
	if got := old.read("mesh.yaml"); !strings.Contains(got, "S3CR3T") || strings.Contains(got, "later") {
		t.Errorf("mesh.yaml is now\n%s", got)
	}
	rel, _ := filepath.Rel(old.home, done.Kept)
	if old.read(filepath.Join(rel, "mesh.yaml")) != text || old.read(filepath.Join(rel, "app.json")) != "{}" {
		t.Errorf("kept in %s: %v", rel, old.all())
	}
	if old.read("secrets/claude-token") != "S3CR3T" || old.read("audit.db") != "S3CR3T" {
		t.Error("it touched what isn't in it")
	}
}

const newMesh = `self: desk
hosts:
  gpu: { url: ssh://me@gpu, home: ~/.agentyard-zzz999 }
projects:
  web: { path: ~/other }
  mine: { path: ~/mine }
`

// A second computer keeps its id by default when machines know it, and drops
// what they call the first one. The other choice takes the first's place.
func TestSecondComputer(t *testing.T) {
	path := oldComputer(t).save()
	for _, take := range []bool{false, true} {
		c := newComputer(t, map[string]string{"mesh.yaml": newMesh, "id": "zzz999\n"})
		if err := os.MkdirAll(filepath.Join(c.users, "code", "web"), 0o700); err != nil {
			t.Fatal(err)
		}
		b, p := c.open(path)
		if p.SameID || p.TakeID || !slices.Equal(p.Going, []string{"mine"}) || !slices.Equal(p.GoingMachines, []string{"gpu"}) || p.Agents[0].Missing {
			t.Errorf("the plan is %+v", p)
		}
		done, err := b.Import(c.home, c.users, take, nil, at)
		if err != nil {
			t.Fatal(err)
		}
		m, err := config.LoadMesh(config.MeshFile(c.home), c.users)
		if err != nil {
			t.Fatal(err)
		}
		id, self, as := "zzz999\n", "desk", ""
		if take {
			id, self, as = "abc123\n", "", "mac-2"
		}
		if c.read("id") != id || m.Self != self || m.Host("box").As != as || m.Host("box").Home != "~/.agentyard-abc123" {
			t.Errorf("take %v: id %s, self %q, box %+v", take, c.read("id"), m.Self, m.Host("box"))
		}
		if b, err := os.ReadFile(filepath.Join(done.Kept, "mesh.yaml")); err != nil || string(b) != newMesh {
			t.Errorf("kept: %s, %v", b, err)
		}
	}
	// Known to no machine yet: a new computer.
	if _, p := newComputer(t, map[string]string{"mesh.yaml": "version: 1\n", "id": "zzz999\n"}).open(path); !p.TakeID {
		t.Error("an id that nobody knows is kept")
	}
	// One that has none gets its own, not the other's.
	c := newComputer(t, nil)
	b, _ := c.open(path)
	if _, err := b.Import(c.home, c.users, false, nil, at); err != nil || c.read("id") != "" {
		t.Errorf("the id is %q, %v", c.read("id"), err)
	}
}

// The mesh.yaml here is broken: it's replaced all the same, and kept.
func TestImportOverABrokenOne(t *testing.T) {
	path := oldComputer(t).save()
	c := newComputer(t, map[string]string{"mesh.yaml": "projects: [\n"})
	b, p := c.open(path)
	if p.Broken == "" {
		t.Errorf("the plan is %+v", p)
	}
	done, err := b.Import(c.home, c.users, true, nil, at)
	if err != nil {
		t.Fatal(err)
	}
	if kept, _ := os.ReadFile(filepath.Join(done.Kept, "mesh.yaml")); string(kept) != "projects: [\n" {
		t.Errorf("kept %q", kept)
	}
	if _, err := Make(Source{Home: newComputer(t, map[string]string{"mesh.yaml": "projects: [\n"}).home}, at); err == nil {
		t.Error("a broken mesh.yaml was backed up")
	}
}

// A write that fails, whichever it is, leaves everything as it was.
func TestInterrupted(t *testing.T) {
	path := oldComputer(t).save()
	defer func() { replace = sys.ReplaceFile }()
	for _, files := range []map[string]string{{}, {"mesh.yaml": newMesh, "id": "zzz999\n", "listed.json": "{}\n"}} {
		for fail := 1; fail <= 4; fail++ {
			c := newComputer(t, files)
			if err := os.MkdirAll(c.home, 0o700); err != nil {
				t.Fatal(err)
			}
			b, _ := c.open(path)
			before, n := c.all(), 0
			replace = func(from, to string) error {
				if n++; n == fail {
					return errors.New("the disk is full")
				}
				return sys.ReplaceFile(from, to)
			}
			if fail == 4 { // mesh.yaml itself can't be written
				if err := os.RemoveAll(config.MeshFile(c.home)); err != nil {
					t.Fatal(err)
				}
				if err := os.Mkdir(config.MeshFile(c.home), 0o700); err != nil {
					t.Fatal(err)
				}
				delete(before, "mesh.yaml")
			}
			_, err := b.Import(c.home, c.users, true, nil, at)
			if err == nil || !strings.Contains(err.Error(), "nothing was imported") {
				t.Errorf("write %d: %v", fail, err)
			}
			after := c.all()
			if len(before) != len(after) {
				t.Errorf("write %d: there was %v, there is %v", fail, before, after)
			}
			for name, text := range before {
				if after[name] != text {
					t.Errorf("write %d: %s is %q, was %q", fail, name, after[name], text)
				}
			}
		}
	}
}

// make is a zip with entries, as somebody else might write one.
type entry struct {
	name, text string
	mode       fs.FileMode
}

func made(t *testing.T, entries ...entry) string {
	t.Helper()
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	for _, e := range entries {
		h := &zip.FileHeader{Name: e.name, Method: zip.Deflate}
		h.SetMode(e.mode | 0o600)
		w, err := z.CreateHeader(h)
		if err == nil {
			_, err = w.Write([]byte(e.text))
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "b.zip")
	if err := os.WriteFile(path, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// good is a backup's files; each change is one thing wrong with it.
func good(change ...entry) []entry {
	out := []entry{{"manifest.json", `{"format":1,"agentyard":"0.9.2","files":["mesh.yaml","id","listed.json","forwards.json","lenders.json"]}`, 0},
		{"mesh.yaml", "version: 1\n", 0}, {"id", "abc123\n", 0}, {"listed.json", "{}", 0}, {"forwards.json", "[]", 0}, {"lenders.json", "{}", 0}}
	for _, c := range change {
		if i := slices.IndexFunc(out, func(e entry) bool { return e.name == c.name }); i >= 0 {
			out[i] = c
		} else {
			out = append(out, c)
		}
	}
	return out
}

func TestDamagedAndHostile(t *testing.T) {
	if _, err := Open(made(t, good()...)); err != nil {
		t.Fatalf("a good one: %v", err)
	}
	whole, err := os.ReadFile(oldComputer(t).save())
	if err != nil {
		t.Fatal(err)
	}
	file := func(b []byte) string {
		p := filepath.Join(t.TempDir(), "b.zip")
		if err := os.WriteFile(p, b, 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	// In what mesh.yaml says: a byte of a header nobody reads harms nothing.
	flipped := slices.Clone(whole)
	z, err := zip.NewReader(bytes.NewReader(whole), int64(len(whole)))
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range z.File {
		if from, err := f.DataOffset(); err != nil {
			t.Fatal(err)
		} else if f.Name == "mesh.yaml" {
			flipped[from+int64(f.CompressedSize64)/2] ^= 0xff
		}
	}
	big := strings.Repeat("a", 2<<20)
	huge, err := os.Create(filepath.Join(t.TempDir(), "huge.zip"))
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(huge.Truncate(maxFile+1), huge.Close()); err != nil {
		t.Fatal(err)
	}
	drop := func(name string) []entry {
		return slices.DeleteFunc(good(), func(e entry) bool { return e.name == name })
	}
	for name, path := range map[string]string{
		"nothing":            file(nil),
		"text":               file([]byte("version: 1\n")),
		"cut short":          file(whole[:len(whole)/2]),
		"a byte short":       file(whole[:len(whole)-1]),
		"a byte changed":     file(flipped),
		"a folder":           t.TempDir(),
		"too large":          huge.Name(),
		"another zip":        made(t, entry{"readme.txt", "hello", 0}),
		"up and out":         made(t, good(entry{"../../.ssh/authorized_keys", "x", 0})...),
		"an absolute path":   made(t, good(entry{"/etc/passwd", "x", 0})...),
		"a Windows path":     made(t, good(entry{`..\..\x`, "x", 0})...),
		"a login":            made(t, good(entry{"secrets/claude-token", "x", 0})...),
		"twice the same":     made(t, append(good(), entry{"id", "zzz999", 0})...),
		"two manifests":      made(t, append(good(), entry{"manifest.json", "{}", 0})...),
		"a link":             made(t, good(entry{"id", "/etc/passwd", fs.ModeSymlink})...),
		"a linked manifest":  made(t, good(entry{"manifest.json", "/etc/passwd", fs.ModeSymlink})...),
		"no id":              made(t, drop("id")...),
		"no mesh":            made(t, drop("mesh.yaml")...),
		"no manifest":        made(t, drop("manifest.json")...),
		"less than it says":  made(t, good(entry{"manifest.json", `{"format":1,"files":["app.json"]}`, 0})...),
		"a wrong manifest":   made(t, good(entry{"manifest.json", `{"format":"1"}`, 0})...),
		"no format":          made(t, good(entry{"manifest.json", `{}`, 0})...),
		"wrong types":        made(t, good(entry{"manifest.json", `{"format":1,"files":7}`, 0})...),
		"a long id":          made(t, good(entry{"id", big, 0})...),
		"an id with a path":  made(t, good(entry{"id", "../../x", 0})...),
		"a wrong list":       made(t, good(entry{"listed.json", `["a"]`, 0})...),
		"a name with a path": made(t, good(entry{"listed.json", `{"../x":["a"]}`, 0})...),
		"no such port":       made(t, good(entry{"forwards.json", `[{"agent":"web","port":70000}]`, 0})...),
		"a wrong lender":     made(t, good(entry{"lenders.json", `{"of":{"claude":"../x"}}`, 0})...),
		"a wrong forward":    made(t, good(entry{"forwards.json", `[{"agent":"../x","port":7}]`, 0})...),
		"a wrong app.json":   made(t, good(entry{"app.json", `[1]`, 0})...),
		"a large app.json":   made(t, good(entry{"app.json", `{"a":"` + big + `"}`, 0})...),
	} {
		b, err := Open(path)
		if err == nil {
			t.Errorf("%s was taken: %+v", name, b.Manifest)
		} else if strings.Contains(err.Error(), filepath.Dir(path)) && name != "nothing" {
			t.Logf("%s: %v", name, err)
		}
	}
	// Found by what reads it.
	for name, mesh := range map[string]string{"not a mesh": "[1]", "a wrong key": "bogus: 1", "an agent nowhere": "projects: { web: { path: ~/x, host: nowhere } }", "itself": "projects: &p { web: *p }"} {
		c := newComputer(t, map[string]string{"mesh.yaml": newMesh, "id": "zzz999\n"})
		b, err := Open(made(t, good(entry{"mesh.yaml", mesh, 0})...))
		if err != nil {
			continue
		}
		before := c.all()
		if _, err := b.Plan(c.home, c.users); err == nil {
			t.Errorf("%s was taken", name)
		}
		if _, err := b.Import(c.home, c.users, true, nil, at); err == nil {
			t.Errorf("%s was imported", name)
		}
		if after := c.all(); len(after) != len(before) || after["id"] != "zzz999\n" || after["mesh.yaml"] != newMesh {
			t.Errorf("%s changed what's here: %v", name, after)
		}
	}
}

func TestNewerFormat(t *testing.T) {
	_, err := Open(made(t, entry{"manifest.json", `{"format":3,"agentyard":"1.4.0 \u001b[31m","files":{"other":"kind"}}`, 0}, entry{"new/thing", "x", 0}))
	if err == nil || !strings.Contains(err.Error(), "a newer agentyard made it (1.4.0): update agentyard") {
		t.Errorf("got %v", err)
	}
}

// Scheduled tasks go along, without what they did, and are counted anew. A
// backup without any is one older agentyards read, and leaves those here.
func TestSchedules(t *testing.T) {
	tasks := `{"last":7,"schedules":[{"id":"s-7","agent":"web","name":"Nightly","message":"Run the tests","when":{"at":"02:00"},"next":"2020-01-01T02:00:00Z","failed":2,"runs":[{"at":"2020-01-01T02:00:00Z","task":"t-9","how":"done","note":"S3CR3T"}]}]}`
	old := newComputer(t, map[string]string{"mesh.yaml": oldMesh, "schedules.json": tasks})
	c := newComputer(t, nil)
	b, _ := c.open(old.save())
	if b.Format != 2 || strings.Contains(string(b.files["schedules.json"]), "S3CR3T") {
		t.Errorf("format %d:\n%s", b.Format, b.files["schedules.json"])
	}
	done, err := b.Import(c.home, c.users, true, nil, at)
	if err != nil || !done.Restart {
		t.Fatalf("%+v, %v", done, err)
	}
	l, err := schedule.Open(c.home, func() time.Time { return at }).List()
	if err != nil || len(l) != 1 || l[0].Name != "Nightly" || len(l[0].Runs) != 0 || !l[0].Next.After(at) || l[0].Next.After(at.Add(25*time.Hour)) {
		t.Errorf("%+v, %v", l, err)
	}
	// Again: nothing is new, so nothing has to begin anew for them.
	b, _ = c.open(c.save())
	if done, err := b.Import(c.home, c.users, true, nil, at); err != nil || done.Restart {
		t.Errorf("the same again: %+v, %v", done, err)
	}

	b, _ = c.open(newComputer(t, map[string]string{"mesh.yaml": oldMesh, "schedules.json": `{"last":3,"schedules":[]}`}).save())
	if b.Format != 1 || b.files["schedules.json"] != nil {
		t.Errorf("without any: format %d, %s", b.Format, b.files["schedules.json"])
	}
	was := c.read("schedules.json")
	if _, err := b.Import(c.home, c.users, true, nil, at); err != nil || c.read("schedules.json") != was {
		t.Errorf("those here are %s (%v)", c.read("schedules.json"), err)
	}
	// A damaged file doesn't keep the rest from being backed up, and one in a
	// backup isn't imported.
	if b, err := Open(newComputer(t, map[string]string{"schedules.json": "{"}).save()); err != nil || b.files["schedules.json"] != nil {
		t.Errorf("damaged: %v", err)
	}
	for _, bad := range []string{"{", `{"schedules":[{"id":"../x","agent":"a","message":"m","when":{"at":"02:00"}}]}`, `{"schedules":[{"id":"s-1","agent":"a","message":"m","when":{"at":"99:00"}}]}`,
		strings.Replace(tasks, `"schedules":[`, `"schedules":[{"id":"s-7","agent":"a","message":"m","when":{"at":"02:00"}},`, 1)} {
		if _, err := Open(made(t, good(entry{"schedules.json", bad, 0})...)); err == nil || !strings.Contains(err.Error(), "schedules.json") {
			t.Errorf("%s: %v", bad, err)
		}
	}
}

// Damaged files of the daemon's don't keep the rest from being backed up.
func TestMakeWithDamagedFiles(t *testing.T) {
	c := newComputer(t, map[string]string{"listed.json": "{", "forwards.json": `{"a":1}`})
	b, err := Open(c.save())
	if err != nil || string(b.files["forwards.json"]) != "[]\n" || string(b.files["listed.json"]) != "{}\n" || string(b.files["mesh.yaml"]) != "version: 1\n" {
		t.Errorf("%v, %v", b, err)
	}
}
