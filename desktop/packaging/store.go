package main

import (
	"errors"
	"flag"
	"fmt"
	"image"
	"image/png"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"golang.org/x/image/draw"

	"github.com/guptap504/agentyard/internal/update"
)

// The Microsoft Store's package holds what the Windows setup installs, with a
// manifest and logos. Here goes its folder, which any system can make;
// windows/store/pack.ps1 makes the .msix of it, with Windows' own tools. The
// Store signs it. internal/store is what the app does differently in one.

const (
	storeDir  = "packaging/windows/store"
	storeArch = "windows-amd64"
)

func storePackage(args []string) error {
	fs := flag.NewFlagSet("store", flag.ContinueOnError)
	v := fs.String("version", "", "the version, as 0.9.0 or its tag")
	out := fs.String("out", filepath.Join(dist, "store"), "the folder to make")
	if err := fs.Parse(args); err != nil {
		return err
	}
	ver := strings.TrimPrefix(*v, "v")
	of, err := storeVersion(ver)
	if err != nil {
		return err
	}
	if err := writeChangelog("..", ver, filepath.Join(dist, "CHANGELOG.md")); err != nil {
		return err
	}
	if err := buildOne(ver, "windows/amd64", ""); err != nil {
		return err
	}
	return layOut(filepath.Join(dist, storeArch), *out, of)
}

// storeVersion is the package's version for a release's. The Store wants four
// numbers, the last 0 and the first not, and only ever takes a higher one. So
// it's the release's with one more in front: 0.9.8 is 1.9.8.0, and 1.0.0 will
// be 2.0.0.0. A pre-release has none: its number is the release's to come.
func storeVersion(ver string) (string, error) {
	if !update.IsRelease(ver) || strings.Contains(ver, "-") {
		return "", fmt.Errorf("the Microsoft Store takes no version %q: only a release's, as 0.9.0", ver)
	}
	var n [3]int
	for i, p := range strings.Split(ver, ".") {
		n[i], _ = strconv.Atoi(p)
	}
	n[0]++
	for _, x := range n {
		if x > 65535 {
			return "", fmt.Errorf("version %s: the Microsoft Store takes numbers up to 65535", ver)
		}
	}
	return fmt.Sprintf("%d.%d.%d.0", n[0], n[1], n[2]), nil
}

// layOut makes the package's folder of the app's files in app.
func layOut(app, out, ver string) error {
	if _, err := os.Stat(out); err == nil {
		if _, err := os.Stat(filepath.Join(out, "AppxManifest.xml")); err != nil {
			return fmt.Errorf("%s is there, and isn't a package's folder", out)
		}
		if err := os.RemoveAll(out); err != nil {
			return err
		}
	}
	err := filepath.WalkDir(app, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || strings.HasPrefix(d.Name(), ".") || strings.HasSuffix(d.Name(), "-setup.exe") || strings.HasPrefix(d.Name(), "agentyard-setup-") {
			return err // MyGo's own list of files, and an installer beside them
		}
		rel, err := filepath.Rel(app, p)
		if err != nil {
			return err
		}
		return place(p, filepath.Join(out, rel))
	})
	if err != nil {
		return err
	}
	for _, f := range []string{"agentyard-gui.exe", "agentyard.exe"} {
		if _, err := os.Stat(filepath.Join(out, f)); err != nil {
			return err
		}
	}
	m, err := os.ReadFile(filepath.Join(storeDir, "AppxManifest.xml"))
	if err != nil {
		return err
	}
	const none = ` Version="0.0.0.0" `
	if strings.Count(string(m), none) != 1 {
		return errors.New("AppxManifest.xml: no" + none + "to replace")
	}
	if err := os.WriteFile(filepath.Join(out, "AppxManifest.xml"), []byte(strings.Replace(string(m), none, ` Version="`+ver+`" `, 1)), 0o644); err != nil {
		return err
	}
	return logos(filepath.Join(out, "Assets"))
}

// logos draws the manifest's from the app's icon, each in the sizes Windows
// asks for by name, and once by the name that the manifest has: the Store
// looks for that file. Unplated ones are the taskbar's, which otherwise puts the
// icon on a square of its own.
func logos(dir string) error {
	f, err := os.Open("packaging/icon.png")
	if err != nil {
		return err
	}
	defer f.Close()
	icon, err := png.Decode(f)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	for _, l := range []struct {
		name string
		size int
		fill float64 // how much of it the icon takes
	}{{"StoreLogo", 50, 1}, {"Square44x44Logo", 44, 1}, {"Square150x150Logo", 150, 2. / 3}} {
		if err := logo(icon, filepath.Join(dir, l.name+".png"), l.size, l.fill); err != nil {
			return err
		}
		for _, scale := range []int{100, 125, 150, 200, 400} {
			if err := logo(icon, filepath.Join(dir, fmt.Sprintf("%s.scale-%d.png", l.name, scale)), (l.size*scale+50)/100, l.fill); err != nil {
				return err
			}
		}
	}
	for _, size := range []int{16, 20, 24, 30, 32, 36, 40, 48, 60, 64, 72, 80, 96, 256} {
		for _, form := range []string{"", "_altform-unplated", "_altform-lightunplated"} {
			if err := logo(icon, filepath.Join(dir, fmt.Sprintf("Square44x44Logo.targetsize-%d%s.png", size, form)), size, 1); err != nil {
				return err
			}
		}
	}
	return nil
}

func logo(icon image.Image, path string, size int, fill float64) error {
	to := image.NewNRGBA(image.Rect(0, 0, size, size))
	in := int(float64(size)*fill + .5)
	at := (size - in) / 2
	draw.CatmullRom.Scale(to, image.Rect(at, at, at+in, at+in), icon, icon.Bounds(), draw.Src, nil)
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	return errors.Join(png.Encode(f, to), f.Close())
}
