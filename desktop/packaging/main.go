// Command packaging makes agentyard's downloads and updates with MyGo's
// `mygo build` (mygo.json), which knows the app but not what ships in it.
// From desktop/:
//
//	go run ./packaging build -version 0.9.0 -platform darwin/arm64,linux/amd64
//	go run ./packaging check-version v0.9.0      a release's tag
//	go run ./packaging check-release 0.9.0 DIR   a release's files, before they go out
//	go run ./packaging store -version 0.9.0      the Microsoft Store's package (store.go)
//	go run ./packaging sign agentyard.app        mygo.json's macos.signCommand
//	go run ./packaging update                    newest Go, modules and actions (make update)
//	go run ./packaging browser DIR               this computer's engine program alone, for make desktop
//
// build compiles the agentyard command for the app and for the machines and
// VMs it sets up, puts them where the app and the daemon look for them, and
// leaves what a release holds in dist/release: each platform's installer,
// under a name without a version so that links to the latest release last,
// and, given the release key, its signed update.
//
// The key is AGENTYARD_SIGNING_KEY (key.go); without it nothing is signed.
// What ships beside the app, by platform:
//
//	macOS    Contents/MacOS/agentyard (the command) and agentyard-browser
//	         (the browser's engine program), Contents/Resources/…
//	Windows  agentyard.exe and agentyard-browser.dll beside agentyard-gui.exe
//	Linux    agentyard and agentyard-browser beside agentyard-gui
//
// The command's path is the one the Wails app had: the daemon, agents that
// run, the login service and people's PATH name it. On Windows it must be at
// the top of the app's folder, as an update can move a program that runs, but
// not a folder that holds one.
//
// The browser's engine program for Windows is a library, which a program of
// CEF's own starts (internal/browsercheck). Go makes those with a C compiler:
// Zig (packaging/zig), for this one alone. The one for Linux starts in a few
// lines of assembly, before Go does (browser/engine/start_linux.go): -E names
// them.
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/guptap504/agentyard/desktop/packaging/zig"
	"github.com/guptap504/agentyard/internal/sys"
	"github.com/guptap504/agentyard/internal/update"
)

const (
	dist    = "dist"
	release = dist + "/release"
	program = "agentyard"         // the command
	browser = "agentyard-browser" // runs the browser pane's engine (browser/engine)
	version = "github.com/guptap504/agentyard/internal/cli.Version"
)

// platforms are the ones a release has (there is no libghostty-vt for
// Windows on arm64).
var platforms = []string{"darwin/arm64", "darwin/amd64", "windows/amd64", "linux/amd64", "linux/arm64"}

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "packaging:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 0 {
		return errors.New("usage: packaging build|store|check-version|check-release|sign|update|browser …")
	}
	switch cmd, a := args[0], args[1:]; {
	case cmd == "build":
		return build(a)
	case cmd == "store":
		return storePackage(a)
	case cmd == "sign" && len(a) == 1:
		return sign(a[0])
	case cmd == "update" && len(a) == 0:
		return toNewest("..", fetch)
	case cmd == "browser" && len(a) == 1:
		bin, err := command(browser, "dev", runtime.GOOS, runtime.GOARCH)
		if err != nil {
			return err
		}
		dst := filepath.Join(a[0], filepath.Base(bin))
		b, err := os.ReadFile(bin)
		if err != nil {
			return err
		}
		return errors.Join(os.WriteFile(dst+".new", b, 0o755), os.Rename(dst+".new", dst)) // one that runs goes on
	case cmd == "check-version" && len(a) == 1:
		return checkVersion(a[0], os.DirFS(".."))
	case cmd == "check-release" && len(a) == 2:
		return checkRelease(a[0], a[1])
	}
	return fmt.Errorf("bad arguments: %q", args)
}

func build(args []string) error {
	fs := flag.NewFlagSet("build", flag.ContinueOnError)
	v := fs.String("version", "", "the version, as 0.9.0 or its tag")
	list := fs.String("platform", runtime.GOOS+"/"+runtime.GOARCH, "comma separated GOOS/GOARCH, or all")
	signed := fs.Bool("signed", false, "fail without the release key")
	if err := fs.Parse(args); err != nil {
		return err
	}
	ver := strings.TrimPrefix(*v, "v")
	if !update.IsRelease(ver) {
		return fmt.Errorf("-version %q isn't a release version", *v)
	}
	targets := strings.Split(*list, ",")
	if *list == "all" {
		targets = platforms
	}
	// From here on the key is in keyEnv only, for mygo alone.
	keyEnv, err := takeKey()
	if err != nil {
		return err
	}
	if *signed && keyEnv == "" {
		return errors.New("no release key: set " + ourKey)
	}
	if err := writeChangelog("..", ver, filepath.Join(dist, "CHANGELOG.md")); err != nil {
		return err
	}
	for _, t := range targets {
		if !slices.Contains(platforms, t) {
			return fmt.Errorf("no app for %q: %s", t, strings.Join(platforms, ", "))
		}
		if err := buildOne(ver, t, keyEnv); err != nil {
			return fmt.Errorf("%s: %w", t, err)
		}
	}
	return nil
}

func buildOne(ver, target, keyEnv string) error {
	goos, goarch, _ := strings.Cut(target, "/")
	plat := goos + "-" + goarch
	// mygo ships resources/<platform>/ with that platform's app alone.
	res := filepath.Join("resources", plat)
	if err := os.RemoveAll(res); err != nil {
		return err
	}
	defer os.RemoveAll(res)
	for _, s := range shipped(goos, goarch) {
		bin, err := command(s.name, ver, s.goos, s.goarch)
		if err != nil {
			return err
		}
		if err := place(bin, filepath.Join(res, s.path)); err != nil {
			return err
		}
	}
	notices, err := licenses(goos, goarch)
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(res, "LICENSES.txt"), notices, 0o644); err != nil {
		return err
	}
	if goos == "linux" {
		// An AppImage of the Wails app leaves an installed app alone only
		// when this file names a later version; ours reads it too.
		if err := update.WriteRelease(res, update.Release{Version: ver, Platform: plat}); err != nil {
			return err
		}
	}
	mygo := sys.Command("go", "tool", "mygo", "build", "-version", ver, "-platform", target)
	mygo.Stdout, mygo.Stderr = os.Stdout, os.Stderr
	// The last flags win: a test may point the app at a feed of its own.
	mygo.Env = append(os.Environ(), "MYGO_LDFLAGS="+strings.TrimSpace("-X "+version+"="+ver+" "+os.Getenv("MYGO_LDFLAGS")))
	if keyEnv != "" {
		mygo.Env = append(mygo.Env, keyEnv)
	}
	if err := mygo.Run(); err != nil {
		return fmt.Errorf("mygo build: %w", err)
	}
	return collect(ver, goos, goarch)
}

type shippedCommand struct{ name, path, goos, goarch string }

// shipped is every program that an app holds, by its path among the app's
// files: the command's own build, those of the VMs and Linux machines, and
// the Windows one, but none twice; and the browser's.
func shipped(goos, goarch string) []shippedCommand {
	list := []shippedCommand{{program, fileName(program, goos), goos, goarch}, {browser, fileName(browser, goos), goos, goarch}}
	for _, p := range [][2]string{{"linux", "amd64"}, {"linux", "arm64"}, {"windows", "amd64"}} {
		if p != [2]string{goos, goarch} {
			list = append(list, shippedCommand{program, filepath.Join(p[0]+"-"+p[1], fileName(program, p[0])), p[0], p[1]})
		}
	}
	return list
}

func fileName(name, goos string) string {
	switch {
	case goos != "windows":
		return name
	case name == browser:
		return name + ".dll"
	}
	return name + ".exe"
}

// command builds a program that ships beside the app (the agentyard command,
// or the browser's) for one platform, once per run.
func command(name, ver, goos, goarch string) (string, error) {
	out := filepath.Join(dist, "command", goos+"-"+goarch, fileName(name, goos))
	if built[out] {
		return out, nil
	}
	abs, err := filepath.Abs(out)
	if err != nil {
		return "", err
	}
	flags := "-s -w -X " + version + "=" + ver
	if name == browser && goos == "linux" {
		flags += " -E=main.start"
	}
	c := sys.Command("go", "build", "-trimpath", "-ldflags", flags, "-o", abs)
	c.Env = append(os.Environ(), "CGO_ENABLED=0", "GOOS="+goos, "GOARCH="+goarch)
	c.Stdout, c.Stderr = os.Stdout, os.Stderr
	switch {
	case name != browser:
		c.Dir = ".."
		c.Args = append(c.Args, "./cmd/agentyard")
	case goos == "windows":
		env, err := withC(goarch)
		if err != nil {
			return "", err
		}
		c.Env = append(c.Env, env...)
		c.Args = append(c.Args, "-buildmode=c-shared", "./browser/engine")
		defer os.Remove(strings.TrimSuffix(abs, ".dll") + ".h") // for C programs
	default:
		c.Args = append(c.Args, "./browser/engine")
	}
	if err := c.Run(); err != nil {
		return "", fmt.Errorf("building %s for %s/%s: %w", name, goos, goarch, err)
	}
	built[out] = true
	return out, nil
}

// withC is the environment for Go to build with C for Windows.
func withC(goarch string) ([]string, error) {
	cache, err := zig.Cache()
	if err != nil {
		return nil, err
	}
	tool, err := zig.Tool(cache)
	if err != nil {
		return nil, err
	}
	arch := map[string]string{"amd64": "x86_64", "arm64": "aarch64"}[goarch]
	return append(zig.Environ(cache), "CGO_ENABLED=1", `CC="`+tool+`" cc -target `+arch+"-windows-gnu"), nil
}

var built = map[string]bool{}

// place puts src at dst, as the same file where it can.
func place(src, dst string) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	if os.Link(src, dst) == nil {
		return nil
	}
	b, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	return os.WriteFile(dst, b, 0o755)
}

// installers are the name mygo build gives each platform's, and ours.
func installer(ver, goos, goarch string) (mygo, ours string) {
	switch goos {
	case "darwin":
		return "agentyard-" + ver + "-" + goarch + ".dmg", "agentyard-darwin-" + goarch + ".dmg"
	case "windows":
		return "agentyard-setup-" + ver + "-" + goarch + ".exe", "agentyard-windows-" + goarch + "-setup.exe"
	}
	arch := map[string]string{"amd64": "x86_64"}[goarch]
	if arch == "" {
		arch = goarch
	}
	return "agentyard-" + ver + "-linux-" + arch + ".AppImage", "agentyard-linux-" + goarch + ".AppImage"
}

// collect puts what a release holds of one platform's build in dist/release.
func collect(ver, goos, goarch string) error {
	plat := goos + "-" + goarch
	dir := filepath.Join(dist, plat)
	if err := os.MkdirAll(release, 0o755); err != nil {
		return err
	}
	theirs, ours := installer(ver, goos, goarch)
	os.Remove(filepath.Join(release, ours))
	switch _, err := os.Stat(filepath.Join(dir, theirs)); {
	case err == nil:
		if err := place(filepath.Join(dir, theirs), filepath.Join(release, ours)); err != nil {
			return err
		}
	default:
		// mygo only warns: no NSIS here, or no Mac.
		fmt.Fprintf(os.Stderr, "packaging: no installer for %s was made here\n", plat)
	}
	manifest, err := os.ReadFile(filepath.Join(dir, "update-"+plat+".json"))
	if errors.Is(err, os.ErrNotExist) {
		return nil // not signed: no update
	} else if err != nil {
		return err
	}
	// The manifest names the AppImage by mygo's name; the file's signature
	// doesn't cover it.
	manifest = []byte(strings.ReplaceAll(string(manifest), "/"+theirs+`"`, "/"+ours+`"`))
	var m updateManifest
	if err := json.Unmarshal(manifest, &m); err != nil {
		return err
	}
	for _, f := range m.files() {
		if f.name() == ours {
			continue
		}
		os.Remove(filepath.Join(release, f.name()))
		if err := place(filepath.Join(dir, f.name()), filepath.Join(release, f.name())); err != nil {
			return err
		}
	}
	return os.WriteFile(filepath.Join(release, "update-"+plat+".json"), manifest, 0o644)
}
