package main

import (
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
)

// symbolsPath is where the terminal gets its icon font. The web view shows
// pages only the system's own fonts (WebKit hides the ones a user installs),
// so a Nerd Font in ~/Library/Fonts can't be named in CSS: the app serves
// the file itself, and the terminal loads it with @font-face for the
// private use area alone (nvim's file icons, prompts, powerline).
const symbolsPath = "/fonts/symbols"

// withFonts serves the icon font in front of the app's own assets.
func withFonts(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != symbolsPath {
			next.ServeHTTP(w, r)
			return
		}
		f := nerdFont()
		if f == "" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Cache-Control", "max-age=86400")
		http.ServeFile(w, r, f)
	})
}

var nerdOnce = sync.OnceValue(findNerdFont)

func nerdFont() string { return nerdOnce() }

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
func findNerdFont() string {
	return pickNerdFont(fontDirs())
}

func pickNerdFont(dirs []string) string {
	best, rank := "", 99
	seen := 0
	for _, d := range dirs {
		_ = filepath.WalkDir(d, func(p string, e fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if seen++; seen > 20000 {
				return filepath.SkipAll
			}
			if e.IsDir() {
				return nil
			}
			if r := nerdRank(e.Name()); r < rank {
				best, rank = p, r
			}
			return nil
		})
		if rank == 0 {
			break
		}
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
