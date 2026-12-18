package main

import (
	"archive/tar"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/go-containerregistry/pkg/name"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/mutate"
	"github.com/google/go-containerregistry/pkg/v1/remote"
)

// cmdPull pulls IMAGE for linux/arm64 and writes its flattened filesystem
// (whiteouts applied by mutate.Extract) into DIR as the calling user. No
// chown (an unprivileged user can't), no device nodes; modes, symlinks and
// hard links are kept. Inside rootless runsc, uid 0 maps to this user, so
// every file looks root-owned in the sandbox.
func cmdPull(args []string) error {
	if len(args) != 2 {
		return fmt.Errorf("pull IMAGE DIR")
	}
	start := time.Now()
	ref, err := name.ParseReference(args[0])
	if err != nil {
		return err
	}
	arch := os.Getenv("G16_ARCH")
	if arch == "" {
		arch = "arm64"
	}
	img, err := remote.Image(ref, remote.WithPlatform(v1.Platform{OS: "linux", Architecture: arch}))
	if err != nil {
		return err
	}
	dg, _ := img.Digest()
	layers, _ := img.Layers()
	var csize int64
	for _, l := range layers {
		s, _ := l.Size()
		csize += s
	}
	fmt.Printf("image %s digest %s layers %d compressed %d bytes\n", args[0], dg, len(layers), csize)
	dir := args[1]
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	rc := mutate.Extract(img)
	defer rc.Close()
	n, skipped, err := untar(rc, dir)
	if err != nil {
		return err
	}
	fmt.Printf("extracted %d entries (%d device/fifo skipped) into %s in %s\n", n, skipped, dir, time.Since(start).Round(time.Millisecond))
	return nil
}

func untar(r io.Reader, dir string) (n, skipped int, err error) {
	tr := tar.NewReader(r)
	type dirMode struct {
		p string
		m os.FileMode
	}
	var dirs []dirMode
	root := filepath.Clean(dir)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return n, skipped, err
		}
		p := filepath.Join(root, filepath.Clean("/"+h.Name))
		if p != root && !strings.HasPrefix(p, root+string(os.PathSeparator)) {
			return n, skipped, fmt.Errorf("bad path %q", h.Name)
		}
		mode := os.FileMode(h.Mode & 0o777)
		if h.Mode&0o4000 != 0 {
			mode |= os.ModeSetuid
		}
		if h.Mode&0o2000 != 0 {
			mode |= os.ModeSetgid
		}
		if h.Mode&0o1000 != 0 {
			mode |= os.ModeSticky
		}
		switch h.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(p, 0o755); err != nil {
				return n, skipped, err
			}
			dirs = append(dirs, dirMode{p, mode | 0o700}) // keep it writable for us
		case tar.TypeReg:
			os.MkdirAll(filepath.Dir(p), 0o755)
			os.Remove(p)
			f, err := os.OpenFile(p, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
			if err != nil {
				return n, skipped, err
			}
			if _, err := io.Copy(f, tr); err != nil {
				f.Close()
				return n, skipped, err
			}
			f.Close()
			if err := os.Chmod(p, mode|0o200); err != nil { // owner-writable so we can delete it later
				return n, skipped, err
			}
		case tar.TypeSymlink:
			os.MkdirAll(filepath.Dir(p), 0o755)
			os.Remove(p)
			if err := os.Symlink(h.Linkname, p); err != nil {
				return n, skipped, err
			}
		case tar.TypeLink:
			target := filepath.Join(root, filepath.Clean("/"+h.Linkname))
			os.Remove(p)
			if err := os.Link(target, p); err != nil {
				return n, skipped, err
			}
		default:
			skipped++
			continue
		}
		n++
	}
	for i := len(dirs) - 1; i >= 0; i-- {
		os.Chmod(dirs[i].p, dirs[i].m)
	}
	return n, skipped, nil
}
