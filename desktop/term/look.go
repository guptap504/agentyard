package term

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/guptap504/agentyard/internal/rexattach"
)

// The colors, dark and light: the view draws with them, and Rex answers
// programs' color queries from them.
var (
	//go:embed theme-dark.json
	darkJSON []byte
	//go:embed theme-light.json
	lightJSON []byte

	dark, light = mustTheme(darkJSON), mustTheme(lightJSON)
)

// ansi is the theme files' names for palette colors 0 to 15.
var ansi = [16]string{"black", "red", "green", "yellow", "blue", "magenta", "cyan", "white",
	"brightBlack", "brightRed", "brightGreen", "brightYellow", "brightBlue", "brightMagenta", "brightCyan", "brightWhite"}

func mustTheme(b []byte) map[string]string {
	var m map[string]string
	if err := json.Unmarshal(b, &m); err != nil {
		panic("the terminal's theme: " + err.Error())
	}
	return m
}

func colors(isDark bool) map[string]string {
	if isDark {
		return dark
	}
	return light
}

func viewTheme(isDark bool) *terminal.Theme {
	m := colors(isDark)
	c := func(name string) style.Color { return style.Hex(m[name]) }
	th := &terminal.Theme{Foreground: c("foreground"), Background: c("background"), Cursor: c("cursor"),
		CursorText: c("cursorAccent"), Selection: c("selectionBackground")}
	for i, name := range ansi {
		th.Palette[i] = c(name)
	}
	return th
}

func rexTheme(isDark bool) *rexattach.Theme {
	m := colors(isDark)
	th := &rexattach.Theme{Background: m["background"], Foreground: m["foreground"], Cursor: m["cursor"], Scheme: "light"}
	if isDark {
		th.Scheme = "dark"
	}
	for i, name := range ansi {
		th.Palette = append(th.Palette, fmt.Sprintf("%d=%s", i, m[name]))
	}
	return th
}

// contrast is the least contrast of text: 3:1 on the light background,
// where programs written for dark terminals print light grays; on the dark
// one their colors are left be.
func contrast(isDark bool) float32 {
	if isDark {
		return 1
	}
	return 3
}

// symbolsFont draws the symbols that are text unless an emoji selector
// follows (⏺ ⏸ ▶ ✔ ⚠): the text fonts lack most of them, and the system
// would take them from its emoji font. It is Noto Sans Symbols 2 (OFL,
// fonts/symbols-OFL.txt), those characters of it only: fonts/README.md.
//
//go:embed fonts/symbols.ttf
var symbolsFont []byte

const (
	symbolsFamily = "agentyard Terminal Symbols"
	iconsFamily   = "agentyard Terminal Icons"
)

// families are the text fonts, the first installed one, then the symbols,
// then the icons programs draw from the private use area (editors' file
// icons, prompts) of a Nerd Font, if one is installed.
const families = "SF Mono, Menlo, Cascadia Mono, Consolas, DejaVu Sans Mono, Geist Mono, " +
	symbolsFamily + ", Symbols Nerd Font Mono, Symbols Nerd Font, " + iconsFamily + ", monospace"

func font(size float32) terminal.Font {
	if size <= 0 {
		size = 13
	}
	return terminal.Font{Family: families, Size: size}
}

var registerFonts = sync.OnceFunc(func() {
	if err := ui.RegisterFont(symbolsFont, symbolsFamily); err != nil {
		log.Println("the terminal's symbols font:", err)
	}
	if p := findNerdFont(fontDirs()); p != "" {
		b, err := os.ReadFile(p)
		if err == nil {
			err = ui.RegisterFont(b, iconsFamily)
		}
		if err != nil {
			log.Println("the terminal's icons font:", p, err)
		}
	}
})

// fontDirs are the places fonts are installed, the user's first.
func fontDirs() []string {
	home, _ := os.UserHomeDir()
	switch runtime.GOOS {
	case "darwin":
		return []string{filepath.Join(home, "Library", "Fonts"), "/Library/Fonts"}
	case "windows":
		return []string{filepath.Join(os.Getenv("LOCALAPPDATA"), "Microsoft", "Windows", "Fonts"), filepath.Join(os.Getenv("WINDIR"), "Fonts")}
	default:
		data := os.Getenv("XDG_DATA_HOME")
		if data == "" {
			data = filepath.Join(home, ".local", "share")
		}
		return []string{filepath.Join(data, "fonts"), filepath.Join(home, ".fonts"), "/usr/local/share/fonts", "/usr/share/fonts"}
	}
}

// findNerdFont picks an installed Nerd Font: the symbols-only one if there
// is one (it's made for this), else any patched font's regular face, the
// one-cell-wide Mono variants first.
func findNerdFont(dirs []string) string {
	best, rank, seen := "", 99, 0
	for _, d := range dirs {
		_ = filepath.WalkDir(d, func(p string, e fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if seen++; seen > 20000 || rank == 0 {
				return filepath.SkipAll
			}
			if !e.IsDir() {
				if r := nerdRank(e.Name()); r < rank {
					best, rank = p, r
				}
			}
			return nil
		})
	}
	return best
}

// nerdRank orders font files for the terminal's icons; 99 is not one.
func nerdRank(name string) int {
	n := strings.ToLower(name)
	ext := filepath.Ext(n)
	if ext != ".ttf" && ext != ".otf" {
		return 99
	}
	base := strings.TrimSuffix(n, ext)
	switch {
	case strings.HasPrefix(base, "symbolsnerdfontmono-regular"):
		return 0
	case strings.HasPrefix(base, "symbolsnerdfont-regular"):
		return 1
	case strings.Contains(base, "nerdfontmono-regular"), strings.Contains(base, "nerd font mono regular"), strings.HasSuffix(base, "nfm-regular"):
		return 2
	case strings.Contains(base, "nerdfont-regular"), strings.Contains(base, "nerd font regular"), strings.HasSuffix(base, "nf-regular"):
		return 3
	}
	return 99
}
