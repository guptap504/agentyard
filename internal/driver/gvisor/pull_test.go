package gvisor

import (
	"archive/tar"
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/testpath"
)

func tarOf(t *testing.T, entries []tar.Header, bodies map[string]string) *tar.Reader {
	t.Helper()
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for _, h := range entries {
		body := bodies[h.Name]
		h.Size = int64(len(body))
		if err := tw.WriteHeader(&h); err != nil {
			t.Fatal(err)
		}
		tw.Write([]byte(body))
	}
	tw.Close()
	return tar.NewReader(&buf)
}

// An image's files land in the rootfs with their modes, links and
// symlinks; a symlink can't send a later entry outside it.
func TestExtractStaysInTheRootfs(t *testing.T) {
	testpath.NeedSymlinks(t)
	base := t.TempDir()
	dir := filepath.Join(base, "rootfs")
	outside := filepath.Join(base, "outside")
	os.MkdirAll(dir, 0o755)
	os.MkdirAll(outside, 0o755)
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	ok := []tar.Header{
		{Name: "usr/bin/", Typeflag: tar.TypeDir, Mode: 0o755},
		{Name: "usr/bin/tool", Typeflag: tar.TypeReg, Mode: 0o4755},
		{Name: "bin", Typeflag: tar.TypeSymlink, Linkname: "usr/bin"},
		{Name: "usr/bin/tool2", Typeflag: tar.TypeLink, Linkname: "usr/bin/tool"},
		{Name: "dev/null", Typeflag: tar.TypeChar},
	}
	n, skipped, err := extract(context.Background(), tarOf(t, ok, map[string]string{"usr/bin/tool": "#!/bin/sh\n"}), root)
	if err != nil || n != 4 || skipped != 1 {
		t.Fatalf("n=%d skipped=%d err=%v", n, skipped, err)
	}
	if fi, err := os.Stat(filepath.Join(dir, "bin", "tool")); err != nil || (testpath.UnixModes && fi.Mode()&os.ModeSetuid == 0) {
		t.Errorf("bin/tool through the symlink: %v %v", fi, err)
	}
	for _, evil := range [][]tar.Header{
		{{Name: "esc", Typeflag: tar.TypeSymlink, Linkname: outside}, {Name: "esc/pwned", Typeflag: tar.TypeReg, Mode: 0o644}},
		{{Name: "up", Typeflag: tar.TypeSymlink, Linkname: "../outside"}, {Name: "up/pwned", Typeflag: tar.TypeReg, Mode: 0o644}},
		{{Name: "../outside/pwned", Typeflag: tar.TypeReg, Mode: 0o644}},
	} {
		_, _, _ = extract(context.Background(), tarOf(t, evil, map[string]string{"esc/pwned": "x", "up/pwned": "x", "../outside/pwned": "x"}), root)
		if _, err := os.Stat(filepath.Join(outside, "pwned")); err == nil {
			t.Fatalf("%v wrote outside the rootfs", evil)
		}
	}
}

// Files and folders keep their times: apt compares the image's package lists
// with the mirror's by them, and took an image's stale ones for new.
func TestExtractKeepsTimes(t *testing.T) {
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	at := time.Date(2026, 12, 17, 20, 14, 57, 0, time.UTC)
	if _, _, err := extract(context.Background(), tarOf(t, []tar.Header{
		{Name: "lists/", Typeflag: tar.TypeDir, Mode: 0o755, ModTime: at},
		{Name: "lists/InRelease", Typeflag: tar.TypeReg, Mode: 0o444, ModTime: at},
	}, map[string]string{"lists/InRelease": "Suite: trixie\n"}), root); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"lists", "lists/InRelease"} {
		if fi, err := os.Stat(filepath.Join(dir, p)); err != nil || !fi.ModTime().Equal(at) {
			t.Errorf("%s: %v %v, want %v", p, fi.ModTime(), err, at)
		}
	}
}
