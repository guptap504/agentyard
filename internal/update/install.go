package update

import (
	"archive/zip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/guptap504/agentyard/internal/proc"
)

// Release is the file a release archive carries in its install root
// (release.json; in a macOS bundle, Contents/Resources/release.json). An
// app without it wasn't installed from a release (a development build in
// bin/, say), and the updater leaves it alone.
type Release struct {
	Version  string `json:"version"`
	Platform string `json:"platform"`
}

// ErrNotRelease: this app wasn't installed from a release archive.
var ErrNotRelease = errors.New("this agentyard wasn't installed from a release, so it doesn't update itself")

// ErrTranslocated: macOS runs the app from a read-only copy (it was opened
// where it was downloaded), so it can't be replaced.
var ErrTranslocated = errors.New("macOS runs agentyard from a temporary read-only copy: move agentyard.app to Applications (or any folder of yours) and open it from there to update")

func releaseFile(root string) string {
	if strings.HasSuffix(root, ".app") {
		return filepath.Join(root, "Contents", "Resources", "release.json")
	}
	return filepath.Join(root, "release.json")
}

// Root is the install root of the app at exe: its .app bundle on macOS
// (exe is Contents/MacOS/…), else exe's folder. It must hold release.json.
func Root(exe string) (string, Release, error) {
	exe, err := filepath.EvalSymlinks(exe)
	if err != nil {
		return "", Release{}, err
	}
	root := filepath.Dir(exe)
	if runtime.GOOS == "darwin" {
		if filepath.Base(root) != "MacOS" || filepath.Base(filepath.Dir(root)) != "Contents" {
			return "", Release{}, ErrNotRelease
		}
		root = filepath.Dir(filepath.Dir(root))
		if strings.Contains(root, "/AppTranslocation/") {
			return "", Release{}, ErrTranslocated
		}
	}
	r, err := readRelease(root)
	if err != nil {
		return "", Release{}, ErrNotRelease
	}
	return root, r, nil
}

// WriteRelease stamps root as a release install (the release workflow).
func WriteRelease(root string, r Release) error {
	b, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(releaseFile(root)), 0o755); err != nil {
		return err
	}
	return os.WriteFile(releaseFile(root), append(b, '\n'), 0o644)
}

func readRelease(root string) (Release, error) {
	b, err := os.ReadFile(releaseFile(root))
	if err != nil {
		return Release{}, err
	}
	var r Release
	if err := json.Unmarshal(b, &r); err != nil || !IsRelease(r.Version) {
		return Release{}, fmt.Errorf("%s: no release version", releaseFile(root))
	}
	return r, nil
}

// side names the files beside root that the updater makes: .<base>.new-*
// (a staged update) and .<base>.old-* (the app it replaced).
func side(root, kind string) string {
	return filepath.Join(filepath.Dir(root), "."+filepath.Base(root)+"."+kind+"-")
}

// Cleanup removes what earlier updates left beside root: replaced apps,
// and staged ones never swapped in.
func Cleanup(root string) {
	for _, kind := range []string{"old", "new"} {
		ms, _ := filepath.Glob(side(root, kind) + "*")
		for _, m := range ms {
			os.RemoveAll(m)
		}
	}
}

// Stage unpacks a release archive (one top-level folder: the install root)
// beside root, on the same volume so the swap is a rename, and checks it's
// the version wanted for this platform. It returns the staged root.
func Stage(archive, root, want string) (string, error) {
	dir, err := os.MkdirTemp(filepath.Dir(root), filepath.Base(side(root, "new"))+"*")
	if err != nil {
		return "", fmt.Errorf("can't write beside %s to stage the update: %w", root, err)
	}
	top, err := unzip(archive, dir)
	if err != nil {
		os.RemoveAll(dir)
		return "", err
	}
	staged := filepath.Join(dir, top)
	r, err := readRelease(staged)
	switch {
	case err != nil:
		err = fmt.Errorf("the update has no release.json: %w", err)
	case r.Version != want:
		err = fmt.Errorf("the update is version %s, not %s", r.Version, want)
	case r.Platform != Platform():
		err = fmt.Errorf("the update is for %s, not %s", r.Platform, Platform())
	}
	if err != nil {
		os.RemoveAll(dir)
		return "", err
	}
	return staged, nil
}

// Swap puts the staged root in root's place. The old one moves aside
// (Cleanup removes it at the next start); if the new one can't go in, the
// old one comes back.
func Swap(root, staged string) error {
	old := side(root, "old") + time.Now().Format("20060102-150405")
	if err := swap(root, staged, old); err != nil {
		return err
	}
	os.Remove(filepath.Dir(staged)) // the emptied staging folder
	return nil
}

// RelaunchCommand starts the app at root again, as a new process.
func RelaunchCommand(root string) *exec.Cmd {
	switch runtime.GOOS {
	case "darwin":
		// open starts it through LaunchServices, without this process's
		// environment: agentyard's own settings (AGENTYARD_HOME…) go along.
		args := []string{"-n"}
		for _, kv := range os.Environ() {
			if strings.HasPrefix(kv, "AGENTYARD_") {
				args = append(args, "--env", kv)
			}
		}
		return proc.Command("/usr/bin/open", append(args, root)...)
	case "windows":
		return proc.Command(filepath.Join(root, "agentyard-gui.exe"))
	}
	return proc.Command(filepath.Join(root, "agentyard-gui"))
}

// maxUnpacked caps what an archive may unpack to.
const maxUnpacked = 2 << 30

// unzip unpacks archive into dir and returns its one top-level name. Every
// path must stay inside dir; symlinks must be relative and stay inside too.
func unzip(archive, dir string) (string, error) {
	zr, err := zip.OpenReader(archive)
	if err != nil {
		return "", err
	}
	defer zr.Close()
	top := ""
	var total int64
	for _, f := range zr.File {
		name := filepath.FromSlash(f.Name)
		if name == "" || filepath.IsAbs(name) || !filepath.IsLocal(name) {
			return "", fmt.Errorf("the update archive has a bad path: %q", f.Name)
		}
		first, _, _ := strings.Cut(filepath.ToSlash(name), "/")
		if top == "" {
			top = first
		} else if first != top {
			return "", errors.New("the update archive has more than one top-level folder")
		}
		dst := filepath.Join(dir, name)
		mode := f.Mode()
		switch {
		case mode.IsDir():
			if err := os.MkdirAll(dst, 0o755); err != nil {
				return "", err
			}
			continue
		case mode&os.ModeSymlink != 0:
			rc, err := f.Open()
			if err != nil {
				return "", err
			}
			target, err := io.ReadAll(io.LimitReader(rc, 4096))
			rc.Close()
			if err != nil {
				return "", err
			}
			t := string(target)
			if filepath.IsAbs(t) || !filepath.IsLocal(filepath.Join(filepath.Dir(name), t)) {
				return "", fmt.Errorf("the update archive has a symlink leaving it: %q", f.Name)
			}
			if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
				return "", err
			}
			if err := os.Symlink(t, dst); err != nil {
				return "", err
			}
			continue
		case !mode.IsRegular():
			return "", fmt.Errorf("the update archive has an odd file: %q", f.Name)
		}
		total += int64(f.UncompressedSize64)
		if total > maxUnpacked {
			return "", errors.New("the update archive unpacks to too much")
		}
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return "", err
		}
		if err := extract(f, dst, mode.Perm()|0o600); err != nil {
			return "", err
		}
	}
	if top == "" {
		return "", errors.New("the update archive is empty")
	}
	return top, nil
}

func extract(f *zip.File, dst string, perm os.FileMode) error {
	rc, err := f.Open()
	if err != nil {
		return err
	}
	defer rc.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, io.LimitReader(rc, int64(f.UncompressedSize64)+1))
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	return err
}

// Pack writes the folder root as a release archive (zip, its one top
// folder named as root is), for the release workflow.
func Pack(root, out string) error {
	f, err := os.Create(out)
	if err != nil {
		return err
	}
	zw := zip.NewWriter(f)
	base := filepath.Dir(root)
	err = filepath.Walk(root, func(p string, fi os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(base, p)
		if err != nil {
			return err
		}
		h, err := zip.FileInfoHeader(fi)
		if err != nil {
			return err
		}
		h.Name = filepath.ToSlash(rel)
		if fi.IsDir() {
			h.Name += "/"
			_, err = zw.CreateHeader(h)
			return err
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			t, err := os.Readlink(p)
			if err != nil {
				return err
			}
			w, err := zw.CreateHeader(h)
			if err != nil {
				return err
			}
			_, err = io.WriteString(w, t)
			return err
		}
		h.Method = zip.Deflate
		w, err := zw.CreateHeader(h)
		if err != nil {
			return err
		}
		in, err := os.Open(p)
		if err != nil {
			return err
		}
		defer in.Close()
		_, err = io.Copy(w, in)
		return err
	})
	if cerr := zw.Close(); err == nil {
		err = cerr
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}
