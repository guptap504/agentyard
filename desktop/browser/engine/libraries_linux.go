package main

import (
	"bytes"
	"debug/elf"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/ebitengine/purego"

	c "github.com/guptap504/agentyard/desktop/browser/cef"
)

// packages have the libraries that Chromium needs and a computer may lack, by
// the first part of their file's name: for apt, dnf, pacman and zypper.
var packages = []struct {
	library string
	by      [4]string
}{
	{"libnspr4", [4]string{"libnspr4", "nspr", "nspr", "mozilla-nspr"}},
	{"libnss3", [4]string{"libnss3", "nss", "nss", "mozilla-nss"}},
	{"libnssutil3", [4]string{"libnss3", "nss", "nss", "mozilla-nss"}},
	{"libsmime3", [4]string{"libnss3", "nss", "nss", "mozilla-nss"}},
	{"libatk-1.0", [4]string{"libatk1.0-0", "atk", "at-spi2-core", "libatk-1_0-0"}},
	{"libatk-bridge-2.0", [4]string{"libatk-bridge2.0-0", "at-spi2-atk", "at-spi2-core", "libatk-bridge-2_0-0"}},
	{"libatspi", [4]string{"libatspi2.0-0", "at-spi2-core", "at-spi2-core", "libatspi0"}},
	{"libasound", [4]string{"libasound2", "alsa-lib", "alsa-lib", "libasound2"}},
	{"libcups", [4]string{"libcups2", "cups-libs", "libcups", "libcups2"}},
	{"libdbus-1", [4]string{"libdbus-1-3", "dbus-libs", "dbus", "libdbus-1-3"}},
	{"libgbm", [4]string{"libgbm1", "mesa-libgbm", "mesa", "libgbm1"}},
	{"libexpat", [4]string{"libexpat1", "expat", "expat", "libexpat1"}},
	{"libudev", [4]string{"libudev1", "systemd-libs", "systemd-libs", "libudev1"}},
	{"libxkbcommon", [4]string{"libxkbcommon0", "libxkbcommon", "libxkbcommon", "libxkbcommon0"}},
	{"libcairo", [4]string{"libcairo2", "cairo", "cairo", "libcairo2"}},
	{"libpango-1.0", [4]string{"libpango-1.0-0", "pango", "pango", "libpango-1_0-0"}},
	{"libglib-2.0", [4]string{"libglib2.0-0", "glib2", "glib2", "libglib-2_0-0"}},
	{"libgobject-2.0", [4]string{"libglib2.0-0", "glib2", "glib2", "libgobject-2_0-0"}},
	{"libgio-2.0", [4]string{"libglib2.0-0", "glib2", "glib2", "libgio-2_0-0"}},
	{"libX11", [4]string{"libx11-6", "libX11", "libx11", "libX11-6"}},
	{"libXcomposite", [4]string{"libxcomposite1", "libXcomposite", "libxcomposite", "libXcomposite1"}},
	{"libXdamage", [4]string{"libxdamage1", "libXdamage", "libxdamage", "libXdamage1"}},
	{"libXext", [4]string{"libxext6", "libXext", "libxext", "libXext6"}},
	{"libXfixes", [4]string{"libxfixes3", "libXfixes", "libxfixes", "libXfixes3"}},
	{"libXrandr", [4]string{"libxrandr2", "libXrandr", "libxrandr", "libXrandr2"}},
	{"libxcb", [4]string{"libxcb1", "libxcb", "libxcb", "libxcb1"}},
}

// renamed are Debian's packages that got another name with a longer time_t.
var renamed = []string{"libasound2", "libatk1.0-0", "libatk-bridge2.0-0", "libatspi2.0-0", "libcups2", "libglib2.0-0"}

// libraries says which of what Chromium needs isn't on this computer: the
// system's own word is of the first one alone.
func libraries(framework string) error {
	need, err := needs(filepath.Join(framework, c.Library))
	if err != nil {
		return fmt.Errorf("Chromium can't be opened: %w", err)
	}
	var missing []string
	for _, l := range need {
		if _, err := purego.Dlopen(l, purego.RTLD_LAZY|purego.RTLD_LOCAL); err != nil {
			missing = append(missing, l)
		}
	}
	if len(missing) == 0 {
		return nil
	}
	b, err := os.ReadFile("/etc/os-release")
	if err != nil {
		b, _ = os.ReadFile("/usr/lib/os-release")
	}
	return errors.New(lacks(missing, string(b)))
}

// lacks is the sentence, with what installs them on the system of release
// (/etc/os-release).
func lacks(missing []string, release string) string {
	s := "Chromium needs libraries that this computer lacks: " + strings.Join(missing, ", ") + "."
	is := map[string]string{}
	for l := range strings.Lines(release) {
		k, v, _ := strings.Cut(strings.TrimSpace(l), "=")
		is[k] = strings.Trim(v, `"'`)
	}
	kinds := append([]string{is["ID"]}, strings.Fields(is["ID_LIKE"])...)
	by, with := -1, ""
	for _, x := range []struct {
		ids     []string
		by      int
		command string
	}{
		{[]string{"debian", "ubuntu"}, 0, "sudo apt install"},
		{[]string{"fedora", "rhel"}, 1, "sudo dnf install"},
		{[]string{"arch"}, 2, "sudo pacman -S"},
		{[]string{"suse", "opensuse"}, 3, "sudo zypper install"},
	} {
		if by < 0 && slices.ContainsFunc(kinds, func(k string) bool { return slices.Contains(x.ids, k) }) {
			by, with = x.by, x.command
		}
	}
	if by < 0 {
		return s + " An administrator can install them."
	}
	var want []string
	for _, l := range missing {
		for _, p := range packages {
			if !strings.HasPrefix(l, p.library+".") && !strings.HasPrefix(l, p.library+"-") {
				continue
			}
			name := p.by[by]
			if by == 0 && slices.Contains(renamed, name) && later(is) {
				name += "t64"
			}
			if !slices.Contains(want, name) {
				want = append(want, name)
			}
			break
		}
	}
	if len(want) == 0 {
		return s + " An administrator can install them."
	}
	return s + " An administrator can install them: " + with + " " + strings.Join(want, " ")
}

// later reports whether Debian or Ubuntu is one with the new names. One that
// doesn't say is a Debian still being made.
func later(is map[string]string) bool {
	first := "13"
	if is["ID"] == "ubuntu" || strings.Contains(is["ID_LIKE"], "ubuntu") {
		first = "24.04"
	}
	v := is["VERSION_ID"]
	return v == "" || len(v) > len(first) || len(v) == len(first) && v >= first
}

var errNotWhole = errors.New("libcef.so isn't whole")

// needs are the libraries that one names. elf's own way needs a part of the
// file that agentyard doesn't keep (setup's untar).
func needs(file string) ([]string, error) {
	f, err := elf.Open(file)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	is, err := os.Stat(file)
	if err != nil {
		return nil, err
	}
	var names []uint64
	var table, size uint64
	for _, p := range f.Progs {
		if p.Off+p.Filesz > uint64(is.Size()) { // using what's missing would end the program without a word
			return nil, errNotWhole
		}
		if p.Type != elf.PT_DYNAMIC {
			continue
		}
		b := make([]byte, p.Filesz)
		if _, err := p.ReadAt(b, 0); err != nil {
			return nil, err
		}
		for ; len(b) >= 16; b = b[16:] {
			v := binary.LittleEndian.Uint64(b[8:])
			switch elf.DynTag(binary.LittleEndian.Uint64(b)) {
			case elf.DT_NEEDED:
				names = append(names, v)
			case elf.DT_STRTAB:
				table = v
			case elf.DT_STRSZ:
				size = v
			}
		}
	}
	for _, p := range f.Progs {
		if p.Type != elf.PT_LOAD || table < p.Vaddr || table+size > p.Vaddr+p.Filesz || size > 64<<20 {
			continue
		}
		b := make([]byte, size)
		if _, err := p.ReadAt(b, int64(table-p.Vaddr)); err != nil {
			return nil, err
		}
		var out []string
		for _, n := range names {
			if n < size {
				name, _, _ := bytes.Cut(b[n:], []byte{0})
				out = append(out, string(name))
			}
		}
		return out, nil
	}
	return nil, errNotWhole
}
