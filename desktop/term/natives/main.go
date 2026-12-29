// Natives puts libghostty-vt, the terminal emulator of Ghostty, where the
// app and its tests find it: the one MyGo's terminal binds, with the SHA-256
// that third_party/mygo's mygo-plugin.json names. From desktop/:
//
//	go run ./term/natives                    this machine's, into the user's cache
//	go run ./term/natives -target linux-arm64 -out DIR
//	                                         one platform's, beside an app too
//	go run ./term/natives -from DIR          from a folder with the release's files
//
// A file is taken from the cache or downloaded from the release the
// manifest names; one with another SHA-256 is refused.
//
//	go run ./term/natives -record -target all -assets DIR
//
// builds them from Ghostty's source, writes their hashes in the manifest,
// and puts the files of a new release in DIR. It needs git, a network, and
// for the macOS libraries a Mac with Xcode, whose linker makes them. Zig
// (packaging/zig) is downloaded, and Ghostty is fetched from GitHub by its
// commit, which git checks. Two builds differ in some bytes, the order the
// linker met things in: so a build is recorded once, and its files are
// what everyone uses.
package main

import (
	"encoding/json"
	"flag"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/guptap504/agentyard/desktop/packaging/zig"
	"github.com/guptap504/agentyard/internal/sys"
)

// commit is the commit of Ghostty the terminal binds: the first with
// ghostty_snapshot_decoder_*, the animation tick and the render state's
// image iterator that we tried (main, December 2026).
const commit = "22f100c6367045bb5fc86172f837047dee2f7670"

const manifest = "third_party/mygo/plugins/terminal/mygo-plugin.json"

// release is where agentyard publishes the libraries (PATCHES.md).
var release = "https://github.com/guptap504/agentyard/releases/download/libghostty-vt-" + commit[:12] + "/"

// target is a platform: zig its name for Zig, name the library's file, built
// where Zig puts it.
type target struct{ zig, name, built string }

var targets = map[string]target{
	"darwin-arm64": {"aarch64-macos", "libghostty-vt.dylib", "lib/libghostty-vt.dylib"},
	"darwin-amd64": {"x86_64-macos", "libghostty-vt.dylib", "lib/libghostty-vt.dylib"},
	// The glibc of Debian 10 and Ubuntu 20.04, and later.
	"linux-amd64":   {"x86_64-linux-gnu.2.28", "libghostty-vt.so", "lib/libghostty-vt.so"},
	"linux-arm64":   {"aarch64-linux-gnu.2.28", "libghostty-vt.so", "lib/libghostty-vt.so"},
	"windows-amd64": {"x86_64-windows-gnu", "ghostty-vt.dll", "bin/ghostty-vt.dll"},
}

type file struct {
	Name   string `json:"name"`
	SHA256 string `json:"sha256"`
	URL    string `json:"url"`
	// Unsigned is a macOS library's hash without its signature, which
	// packaging an app replaces.
	Unsigned string `json:"unsigned,omitempty"`
}

type lib struct {
	Name   string          `json:"name"`
	Source string          `json:"source"`
	Files  map[string]file `json:"files"`
}

type libs struct {
	Libraries []lib `json:"libraries"`
}

var cache = flag.String("cache", "", "the cache's folder (the user's when empty: where a build run from the source looks)")

func main() {
	log.SetFlags(0)
	which := flag.String("target", runtime.GOOS+"-"+runtime.GOARCH, "the platform, or all")
	out := flag.String("out", "", "copy the library here too (in OS-ARCH folders with -target all)")
	from := flag.String("from", "", "a folder with the release's files, instead of downloading")
	record := flag.Bool("record", false, "build it from source and write its hash in the manifest")
	assets := flag.String("assets", "", "copy the library here as the release names it")
	flag.Parse()
	if *cache != "" {
		abs, err := filepath.Abs(*cache)
		must(err)
		*cache = abs
	} else {
		dir, err := os.UserCacheDir()
		must(err)
		*cache = filepath.Join(dir, "mygo", "natives") // MyGo's own place
	}
	names := []string{*which}
	if *which == "all" {
		names = names[:0]
		for n := range targets {
			names = append(names, n)
		}
		slices.Sort(names)
	}
	m := read()
	if *record && *which == "all" {
		m.Libraries[0].Files = map[string]file{}
	}
	for _, n := range names {
		t, ok := targets[n]
		if !ok {
			log.Fatalf("no libghostty-vt for %s", n)
		}
		f := m.Libraries[0].Files[n]
		var got string
		if *record {
			b := compile(n, t)
			f = file{Name: t.name, SHA256: sum(b), URL: release + asset(n, t), Unsigned: unsigned(n, b)}
			m.Libraries[0].Files[n] = f
			got = keep(b, f)
		} else {
			got = find(n, t, f, *from)
		}
		log.Printf("%s %s %s", n, f.SHA256, got)
		if *out != "" {
			dir := *out
			if *which == "all" {
				dir = filepath.Join(dir, n)
			}
			put(got, filepath.Join(dir, f.Name))
		}
		if *assets != "" {
			put(got, filepath.Join(*assets, asset(n, t)))
		}
	}
	if *record {
		m.Libraries[0].Source = "https://github.com/ghostty-org/ghostty/tree/" + commit
		b, err := json.MarshalIndent(m, "", "  ")
		must(err)
		must(os.WriteFile(manifest, append(b, '\n'), 0o644))
	}
}

func read() libs {
	b, err := os.ReadFile(manifest)
	if err != nil {
		log.Fatalf("run it from desktop/: %v", err)
	}
	var m libs
	must(json.Unmarshal(b, &m))
	return m
}

// asset is the library's name in the release.
func asset(n string, t target) string { return "libghostty-vt-" + n + filepath.Ext(t.name) }

// find returns the path of the library f in the cache, put there first
// from a folder of the release's files or the release when it isn't.
func find(n string, t target, f file, from string) string {
	path := filepath.Join(*cache, f.SHA256, f.Name)
	if _, err := os.Stat(path); err == nil && sum(path) == f.SHA256 {
		return path
	}
	if from != "" {
		src := filepath.Join(from, asset(n, t))
		if s := sum(src); s != f.SHA256 {
			log.Fatalf("%s: its SHA-256 is %s, the manifest's %s: refused", src, s, f.SHA256)
		}
		return keep(src, f)
	}
	tmp := filepath.Join(*cache, "download")
	defer os.Remove(tmp)
	if err := zig.Download(f.URL, f.SHA256, tmp); err != nil {
		log.Fatalf("%s: %v\nWithout the release, -from takes a folder with its files, and -record builds the library (and changes the manifest).", n, err)
	}
	return keep(tmp, f)
}

// unsigned is what the terminal's loader makes of the library at path.
func unsigned(n, path string) string {
	arch, ok := strings.CutPrefix(n, "darwin-")
	if !ok {
		return ""
	}
	cmd := sys.Command("go", "run", "-C", "third_party/mygo", "./plugins/terminal/internal/library/unsigned", path, arch)
	cmd.Stderr = os.Stderr
	b, err := cmd.Output()
	must(err)
	return strings.TrimSpace(string(b))
}

func keep(built string, f file) string {
	path := filepath.Join(*cache, f.SHA256, f.Name)
	put(built, path)
	return path
}

// compile builds the library for t and returns its path.
func compile(n string, t target) string {
	tool, err := zig.Tool(filepath.Join(*cache, "build"))
	must(err)
	src := source()
	env := append(os.Environ(), zig.Environ(filepath.Join(*cache, "build"))...)
	for try := 1; ; try++ { // its dependencies, which Zig checks: some of their hosts fail now and then
		cmd := sys.Command(tool, "build", "--fetch")
		cmd.Dir, cmd.Env, cmd.Stderr = src, env, os.Stderr
		err := cmd.Run()
		if err == nil {
			break
		}
		if try == 5 {
			log.Fatal("fetching Ghostty's dependencies: ", err)
		}
		time.Sleep(time.Duration(try) * 5 * time.Second)
	}
	prefix := filepath.Join(*cache, "build", "out-"+n)
	must(os.RemoveAll(prefix))
	log.Printf("%s: building with Zig %s", n, zig.Version)
	cmd := sys.Command(tool, "build", "-Demit-lib-vt", "-Dtarget="+t.zig, "-Doptimize=ReleaseFast", "-Dstrip=true",
		"-Dversion-string=1.3.2-dev", "--prefix", prefix)
	cmd.Dir = src
	cmd.Env = env
	cmd.Stdout, cmd.Stderr = os.Stderr, os.Stderr
	must(cmd.Run())
	built := filepath.Join(prefix, filepath.FromSlash(t.built))
	if strings.HasPrefix(n, "linux-") {
		built = stripELF(built)
	}
	return built
}

// source is a checkout of Ghostty at the commit.
func source() string {
	dir := filepath.Join(*cache, "build", "ghostty-"+commit[:12])
	if out, err := sys.Command("git", "-C", dir, "rev-parse", "HEAD").Output(); err == nil && strings.TrimSpace(string(out)) == commit {
		return dir
	}
	must(os.RemoveAll(dir))
	must(os.MkdirAll(dir, 0o755))
	run("git", "-C", dir, "init", "-q")
	run("git", "-C", dir, "fetch", "-q", "--depth=1", "https://github.com/ghostty-org/ghostty", commit)
	run("git", "-C", dir, "-c", "advice.detachedHead=false", "checkout", "-q", "FETCH_HEAD")
	return dir
}

func sum(path string) string {
	h, err := zig.Sum(path)
	must(err)
	return h
}

// put copies src to dst by a rename, so that no one reads half of it.
func put(src, dst string) {
	b, err := os.ReadFile(src)
	must(err)
	must(os.MkdirAll(filepath.Dir(dst), 0o755))
	must(os.WriteFile(dst+".new", b, 0o755))
	must(os.Rename(dst+".new", dst))
}

func run(name string, args ...string) {
	cmd := sys.Command(name, args...)
	cmd.Stdout, cmd.Stderr = os.Stderr, os.Stderr
	if err := cmd.Run(); err != nil {
		log.Fatalf("%s %s: %v", name, strings.Join(args, " "), err)
	}
}

func must(err error) {
	if err != nil {
		log.Fatal(err)
	}
}
