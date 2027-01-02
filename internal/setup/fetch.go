package setup

import (
	"archive/tar"
	"archive/zip"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/ulikunitz/xz"

	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/sys"
)

// fetch downloads a into a temporary file in dir and checks its
// checksum (SHA-256 or SHA-512), counting its bytes on cnt (nil: not counted), which it
// ends. The caller removes the file.
func fetch(ctx context.Context, c *http.Client, a asset, dir string, cnt *progress.Counter) (string, error) {
	if cnt == nil {
		cnt = (*progress.Reporter)(nil).Bytes("", "", 0, nil)
	}
	defer cnt.Done()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.URL, nil)
	if err != nil {
		return "", err
	}
	resp, err := c.Do(req)
	if err != nil {
		return "", fmt.Errorf("downloading %s: %w", a.URL, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("downloading %s: %s", a.URL, resp.Status)
	}
	if resp.ContentLength > 0 {
		cnt.SetTotal(resp.ContentLength) // the server's word over the pin's rounded size
	}
	f, err := os.CreateTemp(dir, "download-*")
	if err != nil {
		return "", err
	}
	h, algo := sha256.New(), "SHA-256"
	if len(a.SHA) == 128 {
		h, algo = sha512.New(), "SHA-512"
	}
	_, err = io.Copy(io.MultiWriter(f, h, cnt), resp.Body)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(f.Name())
		return "", fmt.Errorf("downloading %s: %w", a.URL, err)
	}
	cnt.SetTotal(cnt.Progress().Done) // all of it: whatever size was expected
	if got := hex.EncodeToString(h.Sum(nil)); got != a.SHA {
		os.Remove(f.Name())
		return "", fmt.Errorf("%s isn't the file agentyard pins: its %s is %s, not %s", a.URL, algo, got, a.SHA)
	}
	return f.Name(), nil
}

// untarGz unpacks a .tar.gz into dst (replacing it), dropping the first
// strip path elements. Links stay inside dst.
func untarGz(file, dst string, strip int) error {
	return untarGzWith(file, dst, func(name string) string {
		parts := strings.Split(strings.TrimPrefix(name, "./"), "/")
		if len(parts) <= strip {
			return ""
		}
		return filepath.Join(parts[strip:]...)
	})
}

// unzip unpacks a .zip into dst (replacing it), dropping the first strip
// path elements: the Windows releases are zips of plain files.
func unzip(file, dst string, strip int) error {
	zr, err := zip.OpenReader(file)
	if err != nil {
		return err
	}
	defer zr.Close()
	tmp := dst + ".new"
	if err := os.RemoveAll(tmp); err != nil {
		return err
	}
	write := func(f *zip.File) error {
		parts := strings.Split(strings.TrimPrefix(f.Name, "./"), "/")
		if len(parts) <= strip || f.FileInfo().IsDir() {
			return nil
		}
		p, err := inside(tmp, filepath.Join(parts[strip:]...))
		if err != nil {
			return err
		}
		if !f.Mode().IsRegular() {
			return nil // links, devices: nothing a release needs
		}
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return err
		}
		r, err := f.Open()
		if err != nil {
			return err
		}
		defer r.Close()
		w, err := os.OpenFile(p, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, f.Mode()&0o755|0o600)
		if err != nil {
			return err
		}
		_, err = io.Copy(w, r)
		if cerr := w.Close(); err == nil {
			err = cerr
		}
		return err
	}
	for _, f := range zr.File {
		if err := write(f); err != nil {
			os.RemoveAll(tmp)
			return err
		}
	}
	if err := os.RemoveAll(dst); err != nil {
		return err
	}
	return sys.MoveNew(tmp, dst)
}

// untarGzWith unpacks the entries rename maps to a path into dst
// (replacing it).
func untarGzWith(file, dst string, rename func(string) string) error {
	f, err := os.Open(file)
	if err != nil {
		return err
	}
	defer f.Close()
	zr, err := gzip.NewReader(bufio.NewReader(f))
	if err != nil {
		return err
	}
	return untarTo(zr, dst, rename, nil)
}

// untarXzWith is untarGzWith for a .tar.xz. part, unless nil, picks what's written
// of a file, by its path under dst.
func untarXzWith(file, dst string, rename func(string) string, part func(rel string, r io.Reader) io.Reader) error {
	f, err := os.Open(file)
	if err != nil {
		return err
	}
	defer f.Close()
	zr, err := xz.NewReader(bufio.NewReaderSize(f, 1<<20))
	if err != nil {
		return err
	}
	return untarTo(zr, dst, rename, part)
}

func untarTo(r io.Reader, dst string, rename func(string) string, part func(rel string, r io.Reader) io.Reader) error {
	tmp := dst + ".new"
	if err := os.RemoveAll(tmp); err != nil {
		return err
	}
	if err := untar(tar.NewReader(r), rename, tmp, part); err != nil {
		os.RemoveAll(tmp)
		return err
	}
	if err := os.RemoveAll(dst); err != nil {
		return err
	}
	return sys.MoveNew(tmp, dst)
}

// untar writes the entries rename maps to a path ("" skips one) under dst.
func untar(tr *tar.Reader, rename func(string) string, dst string, part func(rel string, r io.Reader) io.Reader) error {
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		rel := rename(h.Name)
		if rel == "" {
			continue
		}
		p, err := inside(dst, rel)
		if err != nil {
			return err
		}
		if err := noLinkIn(dst, filepath.Dir(p)); err != nil {
			return err
		}
		switch h.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(p, 0o755); err != nil {
				return err
			}
		case tar.TypeReg:
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				return err
			}
			w, err := os.OpenFile(p, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, os.FileMode(h.Mode)&0o755|0o600)
			if err != nil {
				return err
			}
			from := io.Reader(tr)
			if part != nil {
				from = part(rel, tr)
			}
			_, err = io.Copy(w, from)
			if cerr := w.Close(); err == nil {
				err = cerr
			}
			if err != nil {
				return err
			}
		case tar.TypeSymlink:
			// Any target is kept as it is (a guest filesystem links to its own
			// /etc): nothing is ever written through a link (noLinkIn).
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				return err
			}
			if err := os.Symlink(h.Linkname, p); err != nil {
				return err
			}
		case tar.TypeLink:
			src, err := inside(dst, rename(h.Linkname))
			if err != nil {
				return err
			}
			if err := os.Link(src, p); err != nil {
				return err
			}
		default: // devices, fifos: nothing a release needs
		}
	}
}

// noLinkIn refuses dir when it, or a directory between root and it, is a
// symlink: an archive's own links never redirect where it writes.
func noLinkIn(root, dir string) error {
	rel, err := filepath.Rel(root, dir)
	if err != nil || rel == "." {
		return err
	}
	p := root
	for part := range strings.SplitSeq(rel, string(filepath.Separator)) {
		p = filepath.Join(p, part)
		fi, err := os.Lstat(p)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("the archive writes through its own link %s", p)
		}
	}
	return nil
}

// inside joins rel to dir, refusing paths that leave it.
func inside(dir, rel string) (string, error) {
	p := filepath.Join(dir, rel)
	if p != dir && !strings.HasPrefix(p, dir+string(filepath.Separator)) {
		return "", fmt.Errorf("%q leaves the archive", rel)
	}
	return p, nil
}

// unpackRexDeb takes rex out of Rex's .deb (an ar archive holding
// data.tar.xz) into dir, and its terminfo entries into terminfo (without
// replacing any there): no dpkg, ar or xz needed on the machine.
func unpackRexDeb(file, dir, terminfo string) error {
	data, err := arMember(file, "data.tar.xz")
	if err != nil {
		return err
	}
	xr, err := xz.NewReader(bytes.NewReader(data))
	if err != nil {
		return err
	}
	tmp := dir + ".new"
	if err := os.RemoveAll(tmp); err != nil {
		return err
	}
	var infos []string
	err = untar(tar.NewReader(xr), func(name string) string {
		name = strings.TrimPrefix(name, "./")
		switch {
		case name == "usr/bin/rex":
			return "rex"
		case strings.HasPrefix(name, "usr/share/terminfo/") && !strings.HasSuffix(name, "/"):
			infos = append(infos, strings.TrimPrefix(name, "usr/share/terminfo/"))
			return filepath.Join("terminfo", strings.TrimPrefix(name, "usr/share/terminfo/"))
		}
		return ""
	}, tmp, nil)
	if err != nil {
		os.RemoveAll(tmp)
		return err
	}
	if _, err := os.Stat(filepath.Join(tmp, "rex")); err != nil {
		os.RemoveAll(tmp)
		return errors.New("the package has no usr/bin/rex")
	}
	if err := os.RemoveAll(dir); err != nil {
		return err
	}
	if err := os.Rename(tmp, dir); err != nil {
		return err
	}
	// Rex's terminals say TERM=xterm-rex: programs in them need its entry.
	for _, rel := range infos {
		dst := filepath.Join(terminfo, rel)
		if _, err := os.Stat(dst); err == nil {
			continue
		}
		b, err := os.ReadFile(filepath.Join(dir, "terminfo", rel))
		if err != nil {
			return err
		}
		if err := writeFile(dst, b, 0o644); err != nil {
			return err
		}
	}
	return nil
}

// arMember reads one member of an ar archive (a .deb).
func arMember(file, name string) ([]byte, error) {
	f, err := os.Open(file)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	r := bufio.NewReader(f)
	magic := make([]byte, 8)
	if _, err := io.ReadFull(r, magic); err != nil || string(magic) != "!<arch>\n" {
		return nil, errors.New("not an ar archive")
	}
	hdr := make([]byte, 60)
	for {
		if _, err := io.ReadFull(r, hdr); err != nil {
			return nil, fmt.Errorf("no %s in the package", name)
		}
		n := strings.TrimRight(strings.TrimSpace(string(hdr[:16])), "/")
		size, err := strconv.ParseInt(strings.TrimSpace(string(hdr[48:58])), 10, 64)
		if err != nil || size < 0 || size > 1<<30 {
			return nil, errors.New("a bad ar header")
		}
		if n == name {
			b := make([]byte, size)
			if _, err := io.ReadFull(r, b); err != nil {
				return nil, err
			}
			return b, nil
		}
		if _, err := r.Discard(int(size + size%2)); err != nil {
			return nil, err
		}
	}
}
