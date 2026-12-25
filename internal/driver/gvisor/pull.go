package gvisor

import (
	"archive/tar"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/google/go-containerregistry/pkg/name"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/mutate"
	"github.com/google/go-containerregistry/pkg/v1/remote"

	"github.com/guptap504/agentyard/internal/progress"
)

// Pull writes image's flattened filesystem (for linux/arch, whiteouts
// applied) into dir, replacing it, as this user: no docker, no root.
//
// Every write goes through an os.Root on dir, so an image's symlinks
// can't send a later entry outside it. Files keep their modes (setuid
// included: in the sandbox it's setuid to the one mapped user, this one)
// but not their owners, which this user can't set: in rootless gVisor
// every file is root's. Device nodes and fifos are skipped.
func Pull(ctx context.Context, image, arch, dir string, log func(string)) error {
	ref, err := name.ParseReference(image)
	if err != nil {
		return err
	}
	// The layers' bytes are counted as they arrive, against their sizes in
	// the manifest (the progress reporter in ctx shows them).
	ct := &countingTransport{base: remote.DefaultTransport}
	img, err := remote.Image(ref, remote.WithContext(ctx), remote.WithPlatform(v1.Platform{OS: "linux", Architecture: arch}), remote.WithTransport(ct))
	if err != nil {
		return fmt.Errorf("pulling %s: %w", image, err)
	}
	dg, _ := img.Digest()
	ls, _ := img.Layers()
	var size int64
	for _, l := range ls {
		n, _ := l.Size()
		size += n
	}
	if log != nil {
		log(fmt.Sprintf("pulling %s (%s, %d layers, %d MB)", image, dg, len(ls), size>>20))
	}
	cnt := progress.From(ctx).Bytes(progress.StepTemplateStep, "pulling "+image, size, nil)
	ct.count.Store(cnt)
	defer cnt.Done()
	if err := os.RemoveAll(dir); err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	rc := mutate.Extract(img)
	defer rc.Close()
	n, skipped, err := extract(ctx, tar.NewReader(rc), root)
	if err == nil {
		// A layer that couldn't be had ends the archive like any other end;
		// its error comes after it.
		_, err = io.Copy(io.Discard, rc)
	}
	if err != nil {
		return fmt.Errorf("unpacking %s: %w", image, err)
	}
	if log != nil {
		log(fmt.Sprintf("unpacked %d entries (%d device nodes and fifos skipped)", n, skipped))
	}
	return nil
}

// countingTransport counts the response bytes of the requests it makes,
// once count is set (the layers: the manifests come before).
type countingTransport struct {
	base  http.RoundTripper
	count atomic.Pointer[progress.Counter]
}

func (t *countingTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	resp, err := t.base.RoundTrip(r)
	if err != nil || resp.Body == nil {
		return resp, err
	}
	if c := t.count.Load(); c != nil {
		resp.Body = countingBody{resp.Body, c}
	}
	return resp, nil
}

type countingBody struct {
	io.ReadCloser
	c *progress.Counter
}

func (b countingBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	b.c.Add(int64(n))
	return n, err
}

func extract(ctx context.Context, tr *tar.Reader, root *os.Root) (n, skipped int, err error) {
	type dirMode struct {
		p string
		m fs.FileMode
		t time.Time
	}
	var dirs []dirMode
	for {
		if err := ctx.Err(); err != nil {
			return n, skipped, err
		}
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return n, skipped, err
		}
		p := strings.TrimPrefix(path.Clean("/"+h.Name), "/")
		if p == "" {
			continue
		}
		mode := fs.FileMode(h.Mode & 0o777)
		if h.Mode&0o4000 != 0 {
			mode |= fs.ModeSetuid
		}
		if h.Mode&0o2000 != 0 {
			mode |= fs.ModeSetgid
		}
		if h.Mode&0o1000 != 0 {
			mode |= fs.ModeSticky
		}
		parent := path.Dir(p)
		if parent != "." {
			if err := root.MkdirAll(parent, 0o755); err != nil {
				return n, skipped, err
			}
		}
		switch h.Typeflag {
		case tar.TypeDir:
			if err := root.MkdirAll(p, 0o755); err != nil {
				return n, skipped, err
			}
			dirs = append(dirs, dirMode{p, mode | 0o700, h.ModTime}) // stays ours to change and delete
		case tar.TypeReg:
			_ = root.Remove(p)
			f, err := root.OpenFile(p, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
			if err != nil {
				return n, skipped, err
			}
			_, err = io.Copy(f, tr)
			if cerr := f.Close(); err == nil {
				err = cerr
			}
			if err != nil {
				return n, skipped, err
			}
			if err := root.Chmod(p, mode|0o200); err != nil {
				return n, skipped, err
			}
			// apt asks the mirror for package lists newer than the image's:
			// as new as this pull, they'd be used however old they are.
			if err := root.Chtimes(p, h.ModTime, h.ModTime); err != nil {
				return n, skipped, err
			}
		case tar.TypeSymlink:
			_ = root.Remove(p)
			if err := root.Symlink(h.Linkname, p); err != nil {
				return n, skipped, err
			}
		case tar.TypeLink:
			_ = root.Remove(p)
			if err := root.Link(strings.TrimPrefix(path.Clean("/"+h.Linkname), "/"), p); err != nil {
				return n, skipped, err
			}
		default:
			skipped++
			continue
		}
		n++
	}
	for _, dir := range slices.Backward(dirs) {
		_ = root.Chtimes(dir.p, dir.t, dir.t)
		_ = root.Chmod(dir.p, dir.m)
	}
	return n, skipped, nil
}
