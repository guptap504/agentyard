package library

import (
	"crypto/sha256"
	"debug/macho"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func sum(b []byte) string { s := sha256.Sum256(b); return hex.EncodeToString(s[:]) }

func manifest(name, sum, unsigned string) []byte {
	return fmt.Appendf(nil, `{"libraries":[{"name":"libghostty-vt","files":{%q:{"name":%q,"sha256":%q,"unsigned":%q,"url":"http://127.0.0.1:1/never"}}}]}`,
		runtime.GOOS+"-"+runtime.GOARCH, name, sum, unsigned)
}

// TestFind: the library beside the executable or in the cache is found,
// one that isn't the manifest's is refused wherever it is, and none is
// downloaded.
func TestFind(t *testing.T) {
	good := []byte("the library")
	man := manifest("lib.test", sum(good), "")
	cache := t.TempDir()
	t.Setenv("HOME", cache) // os.UserCacheDir
	t.Setenv("XDG_CACHE_HOME", cache)
	t.Setenv("LocalAppData", cache)
	t.Setenv("MYGO_GHOSTTY_VT", "")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	beside := filepath.Join(filepath.Dir(exe), "lib.test")
	t.Cleanup(func() { os.Remove(beside) })
	put := func(p string, b []byte) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want := func(when, path, fails string) {
		t.Helper()
		p, err := Find(man)
		if fails == "" && (err != nil || p != path) || fails != "" && (err == nil || !strings.Contains(err.Error(), fails)) {
			t.Errorf("%s: %q, %v", when, p, err)
		}
	}
	want("none", "", "go run ./term/natives")
	f, err := library(man)
	if err != nil {
		t.Fatal(err)
	}
	cached, err := cachePath(f)
	if err != nil {
		t.Fatal(err)
	}
	put(cached, good)
	want("in the cache", cached, "")
	put(beside, []byte("another"))
	want("a wrong one beside the executable", "", "refused")
	put(beside, good)
	want("beside the executable", beside, "")
	other := filepath.Join(cache, "other")
	put(other, []byte("another"))
	t.Setenv("MYGO_GHOSTTY_VT", other)
	want("a wrong one in $MYGO_GHOSTTY_VT", "", "refused")
}

// thin is a small 64-bit library with code, a __LINKEDIT segment, and a
// signature of sig bytes unless nil.
func thin(code string, sig []byte) []byte {
	le := binary.LittleEndian
	linkedit := 512
	n, size := uint32(1), uint32(72)
	if sig != nil {
		n, size = 2, 72+16
	}
	b := make([]byte, linkedit)
	copy(b[300:], code)
	le.PutUint32(b[0:], macho.Magic64)
	le.PutUint32(b[4:], uint32(macho.CpuArm64))
	le.PutUint32(b[12:], 6)
	le.PutUint32(b[16:], n)
	le.PutUint32(b[20:], size)
	seg := b[32:]
	le.PutUint32(seg[0:], 0x19)
	le.PutUint32(seg[4:], 72)
	copy(seg[8:], "__LINKEDIT")
	b = append(b, "symbols."...)
	for len(b)%16 != 0 && sig != nil {
		b = append(b, 0)
	}
	if sig != nil {
		cs := b[32+72:]
		le.PutUint32(cs[0:], 0x1d)
		le.PutUint32(cs[4:], 16)
		le.PutUint32(cs[8:], uint32(len(b)))
		le.PutUint32(cs[12:], uint32(len(sig)))
		b = append(b, sig...)
	}
	le.PutUint64(b[32+32:], uint64(len(b)-linkedit)) // vmsize
	le.PutUint64(b[32+48:], uint64(len(b)-linkedit)) // filesize
	return b
}

// TestUnsigned: another signature, or none, is the same library; other
// code isn't.
func TestUnsigned(t *testing.T) {
	of := func(b []byte) string {
		t.Helper()
		s, err := Unsigned(b, "arm64")
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	want := of(thin("code", nil))
	if got := of(thin("code", []byte("a signature"))); got != want {
		t.Error("signed, it is another library")
	}
	if got := of(thin("code", []byte("a longer signature than that one"))); got != want {
		t.Error("signed again, it is another library")
	}
	if got := of(thin("cods", []byte("a signature"))); got == want {
		t.Error("other code is the same library")
	}
	b := thin("code", []byte("a signature"))
	for i := range b { // broken files are errors, not panics
		c := append([]byte(nil), b[:i]...)
		Unsigned(c, "arm64")
		c = append([]byte(nil), b...)
		c[i] ^= 0xff
		Unsigned(c, "arm64")
	}
}
