package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"unsafe"

	c "github.com/guptap504/agentyard/desktop/browser/cef"
	"github.com/guptap504/agentyard/desktop/browser/wire"
)

func TestShutOut(t *testing.T) {
	const self = "/home/a b/agentyard-browser"
	for name, x := range map[string]struct{ value, says string }{
		"kernel/apparmor_restrict_unprivileged_userns": {"1", `"` + self + `"`},
		"kernel/unprivileged_userns_clone":             {"0", "echo kernel.unprivileged_userns_clone=1 | sudo tee"},
		"user/max_user_namespaces":                     {"0", "echo user.max_user_namespaces=10000 | sudo tee"},
		"none":                                         {"", "In a container"},
	} {
		s := shutOut(self, errors.New("operation not permitted"), func(n string) string {
			if n == name {
				return x.value
			}
			return ""
		})
		if name == "kernel/apparmor_restrict_unprivileged_userns" { // the path is printf's own word, so that nothing in it is its to read
			x.says = `profile agentyard-browser "%s"`
			if !strings.Contains(s, "' '"+self+"' |") {
				t.Error(s)
			}
		}
		if !strings.Contains(s, x.says) || strings.Contains(strings.ReplaceAll(s, `\n`, ""), "\n") || !strings.Contains(s, "shows no page without it") {
			t.Errorf("%s: %s", name, s)
		}
	}
}

func TestLacks(t *testing.T) {
	missing := []string{"libnss3.so", "libnssutil3.so", "libasound.so.2", "libX11.so.6"}
	for release, want := range map[string]string{
		"ID=ubuntu\nVERSION_ID=\"24.04\"\nID_LIKE=debian":       "sudo apt install libnss3 libasound2t64 libx11-6",
		"ID=ubuntu\nVERSION_ID=\"22.04\"\nID_LIKE=debian":       "sudo apt install libnss3 libasound2 libx11-6",
		"ID=debian\nVERSION_ID=\"12\"":                          "sudo apt install libnss3 libasound2 libx11-6",
		"ID=debian\n":                                           "sudo apt install libnss3 libasound2t64 libx11-6",
		"ID=fedora\nVERSION_ID=43":                              "sudo dnf install nss alsa-lib libX11",
		"ID=endeavouros\nID_LIKE='arch'":                        "sudo pacman -S nss alsa-lib libx11",
		"ID=\"opensuse-tumbleweed\"\nID_LIKE=\"opensuse suse\"": "sudo zypper install mozilla-nss libasound2 libX11-6",
		"ID=nixos": "An administrator can install them.",
		"":         "An administrator can install them.",
	} {
		s := lacks(missing, release)
		if !strings.HasSuffix(s, want) || !strings.Contains(s, "libnss3.so, libnssutil3.so, libasound.so.2, libX11.so.6") {
			t.Errorf("%q: %s", release, s)
		}
	}
	if s := lacks([]string{"libnew.so.1"}, "ID=debian"); !strings.HasSuffix(s, "libnew.so.1. An administrator can install them.") {
		t.Error(s)
	}
}

func TestNeeds(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	got, err := needs(self)
	if err != nil || !slices.Contains(got, "libc.so.6") {
		t.Errorf("%q %v", got, err)
	}
	b, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	cut := filepath.Join(t.TempDir(), "libcef.so")
	for _, n := range []int{0, 10, 100, 5000} {
		if err := os.WriteFile(cut, b[:n], 0o600); err != nil {
			t.Fatal(err)
		}
		if got, err := needs(cut); err == nil && len(got) > 0 {
			t.Errorf("%d bytes: %q", n, got)
		}
	}
	if err := libraries(filepath.Dir(cut)); err == nil {
		t.Error("a library that's cut off opens")
	}
}

func TestLanguages(t *testing.T) {
	for _, n := range []string{"LANGUAGE", "LC_ALL", "LC_MESSAGES", "LANG"} {
		t.Setenv(n, "")
	}
	for _, x := range []struct{ language, all, lang, want string }{
		{"", "", "de_DE.UTF-8", "de-DE"}, {"de_AT:de", "", "de_AT.UTF-8", "de-AT,de"}, {"", "C.UTF-8", "fr_FR", ""}, {"", "", "", ""},
		{"", "", "ca_ES.UTF-8@valencia", "ca-ES"}, {"a:b:c:d:e:f", "", "g", "a,b,c,d,e"},
	} {
		t.Setenv("LANGUAGE", x.language)
		t.Setenv("LC_ALL", x.all)
		t.Setenv("LANG", x.lang)
		if got := languages(); got != x.want {
			t.Errorf("%+v: %q", x, got)
		}
	}
}

func TestDownloads(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", "")
	at := filepath.Join(home, ".config")
	if err := os.Mkdir(at, 0o700); err != nil {
		t.Fatal(err)
	}
	for says, want := range map[string]string{
		"# x\nXDG_DESKTOP_DIR=\"$HOME/D\"\nXDG_DOWNLOAD_DIR=\"$HOME/Téléchargements\"\n": filepath.Join(home, "Téléchargements"),
		`XDG_DOWNLOAD_DIR="/big/my \"files\""`:                                           `/big/my "files"`,
		`XDG_DOWNLOAD_DIR="$HOME/"`:                                                      filepath.Join(home, "Downloads"),
		`XDG_DOWNLOAD_DIR="here"`:                                                        filepath.Join(home, "Downloads"),
		"":                                                                               filepath.Join(home, "Downloads"),
	} {
		if err := os.WriteFile(filepath.Join(at, "user-dirs.dirs"), []byte(says), 0o600); err != nil {
			t.Fatal(err)
		}
		if got := downloads(); got != want {
			t.Errorf("%s: %q, want %q", says, got, want)
		}
	}
}

func TestTakes(t *testing.T) {
	if node, l := takes("/dev/dri/renderD128:0,100000000000001,x"); node != "/dev/dri/renderD128" || !slices.Equal(l, []uint64{0, 1<<56 | 1}) {
		t.Error(node, l)
	}
	if node, l := takes(""); node != "" || l != nil {
		t.Error(node, l)
	}
}

func TestSwap(t *testing.T) {
	for _, n := range []int{0, 1, 2, 3, 8, 9} {
		from, to, want := make([]uint32, n), make([]uint32, n), make([]uint32, n)
		for i := range n {
			from[i], want[i] = 0xa0112233+uint32(i), 0xa0332211+uint32(i)<<16
		}
		if swap(to, from); !slices.Equal(to, want) {
			t.Errorf("%d: %x, want %x", n, to, want)
		}
	}
}

// Three pictures go round, in memory.
func TestPictures(t *testing.T) {
	var ps pictures
	t.Cleanup(ps.free)
	paint := func(w, h int) *picture {
		b := bytes.Repeat([]byte{1, 2, 3, 255}, w*h)
		return ps.draw(c.P(unsafe.Pointer(&b[0])), w, h)
	}
	var got []*picture
	for range 3 {
		p := paint(300, 7)
		if p == nil || p.w != 300 || p.h != 7 || p.wide != 512 || p.high != 256 || !bytes.Equal(p.pix[:4], []byte{3, 2, 1, 255}) || !bytes.Equal(p.pix[512*4+299*4:][:8], []byte{3, 2, 1, 255, 0, 0, 0, 0}) {
			t.Fatalf("%+v", p)
		}
		if p.give() == 0 || p.give() != 0 {
			t.Error("its file goes to the app once")
		}
		if slices.Contains(got, p) {
			t.Error("one that shows was painted over")
		}
		got = append(got, p)
	}
	if paint(300, 7) != nil || !ps.missed {
		t.Error("a fourth")
	}
	number := got[1].number
	got[1].out = false
	if p := paint(400, 100); p != got[1] || p.number != number || p.give() != 0 {
		t.Error("the same room has another file")
	}
	got[1].out = false
	if p := paint(600, 100); p != got[1] || p.number == number || p.number%3 != number%3 || p.give() == 0 {
		t.Error("more room has no other file")
	}
	if ps.next(0, 5, false) != nil {
		t.Error("of nothing")
	}
}

// Which keys a page hears of by CEF, and what's known of the others.
func TestForeign(t *testing.T) {
	e, p := &engine{}, &page{}
	for what, k := range map[string]wire.Command{
		"a": {On: true, Native: 38, Char: 'a'}, "A": {On: true, Native: 38, Char: 'A', Mods: 1 << 1}, "Caps Lock's A": {On: true, Native: 38, Char: 'A', Mods: 1},
		"!": {On: true, Native: 10, Char: '!', Mods: 1 << 1}, "an arrow": {On: true, Native: 113}, "Ctrl and C": {On: true, Native: 54, Char: 3}, "let go of": {Native: 38},
	} {
		if e.foreign(p, k) {
			t.Errorf("%s is foreign", what)
		}
	}
	for native, want := range map[int]string{38: "KeyA", 58: "KeyM", 24: "KeyQ", 10: "Digit1", 19: "Digit0", 47: "Semicolon", 94: "IntlBackslash"} {
		if got := typing[native].code; got != want {
			t.Errorf("%d is %s, want %s", native, got, want)
		}
	}
	k := strokeOf(wire.Command{On: true, Native: 24, Mods: 1<<1 | 1<<2 | 1<<13})
	if k.Type != "rawKeyDown" || k.Modifiers != 2|8 || !k.Repeat {
		t.Errorf("%+v", k)
	}
}
