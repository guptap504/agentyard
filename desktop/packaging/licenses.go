package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/guptap504/agentyard/internal/sys"
)

// ghosttyRelease is the release the terminal's library comes from, whose
// LICENSES.txt is in this folder: another release needs its own.
const ghosttyRelease = "libghostty-vt-22f100c63670"

// ownNotices are the licences of what ships besides Go modules.
var ownNotices = []struct{ name, file string }{
	{"agentyard", "../LICENSE"},
	{"MyGo", "third_party/mygo/LICENSE"},
	{"MyGo: permission guide", "third_party/mygo/plugins/permissionflow/NOTICE.md"},
	{"libghostty-vt", "packaging/" + ghosttyRelease + "-LICENSES.txt"},
	{"Geist and Geist Mono", "ui/kit/fonts/LICENSE"},
	{"Lucide", "ui/icon/LUCIDE-LICENSE"},
}

var licenseFile = regexp.MustCompile(`(?i)^(licen[sc]e|copying|notice|copyright)([-_.].*)?$`)

// licenses is LICENSES.txt, which ships with the app: the licences and
// notices of everything in it, those of the Go modules the app and the
// command are built from included.
func licenses(goos, goarch string) ([]byte, error) {
	var out bytes.Buffer
	out.WriteString("agentyard contains the following software.\n")
	add := func(name, file string) error {
		b, err := os.ReadFile(file)
		if err != nil {
			return err
		}
		fmt.Fprintf(&out, "\n================ %s ================\n\n%s\n", name, bytes.TrimSpace(b))
		return nil
	}
	for _, n := range ownNotices {
		if err := add(n.name, n.file); err != nil {
			return nil, err
		}
	}
	if goos == "windows" { // the C runtime in the libraries that Zig builds
		if err := add("MinGW-w64 runtime", "packaging/mingw-w64-LICENSE.txt"); err != nil {
			return nil, err
		}
	}
	modules := map[string]string{} // by path and version: the folder
	from := []struct{ dir, pkg string }{{".", "."}, {"..", "./cmd/agentyard"}}
	if hasBrowser(goos) {
		from = append(from, struct{ dir, pkg string }{".", "./browser/engine"})
	}
	for _, p := range from {
		if err := listModules(p.dir, p.pkg, goos, goarch, modules); err != nil {
			return nil, err
		}
	}
	var names []string
	for m := range modules {
		names = append(names, m)
	}
	slices.Sort(names)
	for _, m := range names {
		entries, err := os.ReadDir(modules[m])
		if err != nil {
			return nil, err
		}
		found := false
		for _, e := range entries {
			if e.IsDir() || !licenseFile.MatchString(e.Name()) || filepath.Ext(e.Name()) == ".go" {
				continue
			}
			found = true
			if err := add(m+" ("+e.Name()+")", filepath.Join(modules[m], e.Name())); err != nil {
				return nil, err
			}
		}
		if !found {
			return nil, fmt.Errorf("%s has no licence file: name its licence in packaging/licenses.go", m)
		}
	}
	return out.Bytes(), nil
}

// listModules adds the modules that pkg is built from, Go itself among them.
func listModules(dir, pkg, goos, goarch string, modules map[string]string) error {
	c := sys.Command("go", "list", "-deps", "-json=Standard,Module", pkg)
	c.Dir = dir
	c.Env = append(os.Environ(), "CGO_ENABLED=0", "GOOS="+goos, "GOARCH="+goarch)
	c.Stderr = os.Stderr
	b, err := c.Output()
	if err != nil {
		return fmt.Errorf("go list %s: %w", pkg, err)
	}
	for d := json.NewDecoder(bytes.NewReader(b)); ; {
		var p struct {
			Module *struct {
				Path, Version, Dir string
				Replace            *struct{ Path string }
			}
		}
		if err := d.Decode(&p); errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			return err
		}
		// Ours, and MyGo's copy, are in ownNotices.
		if m := p.Module; m != nil && m.Dir != "" && m.Version != "" && m.Replace == nil && !strings.HasPrefix(m.Path, "github.com/guptap504/agentyard") {
			modules[m.Path+" "+m.Version] = m.Dir
		}
	}
	root, err := sys.Command("go", "env", "GOROOT").Output()
	if err != nil {
		return err
	}
	modules["Go"] = strings.TrimSpace(string(root))
	if _, err := os.Stat(filepath.Join(modules["Go"], "LICENSE")); err != nil {
		modules["Go"] = filepath.Dir(modules["Go"]) // Homebrew's keeps it a folder up
	}
	return nil
}
