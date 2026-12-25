package icon

import (
	"strings"

	"github.com/egoist/mygo/ui"
)

// FileKind is what a file is by its name: which icon stands for it. Only
// the name says it, never what's in the file: an agent names its files.
type FileKind uint8

const (
	FileOther FileKind = iota
	FileGo
	FilePython
	FileJavaScript
	FileTypeScript
	FileJSON
	FileConfig // YAML, TOML
	FileMarkdown
	FileHTML
	FileCSS
	FileShell
	FileRust
	FileDocker
	FileGit
	FileImage
	FileLock
	FileKinds // how many there are
)

// The files' own icons, agentyard's, drawn as Lucide draws: letters and
// signs, no language's logo.
var files = [FileKinds]*ui.SVG{
	FileOther:      File,
	FileGo:         parse(`<path d="M10.5 8.6A4.3 4.3 0 0 0 6.8 6C4.1 6 2 8.6 2 12s2.1 6 4.8 6c2.2 0 3.8-1.6 3.8-3.8V12H7"/><circle cx="18" cy="14" r="4"/>`),
	FilePython:     parse(`<path d="M3.5 18V6h3.7a3.6 3.6 0 0 1 0 7.2H3.5"/><path d="m14 10 3.6 8"/><path d="m21.5 10-5.2 11.5"/>`),
	FileJavaScript: parse(`<path d="M9.5 6v8.5a3.25 3.25 0 0 1-6.5 0"/>` + letterS),
	FileTypeScript: parse(`<path d="M2 6h9"/><path d="M6.5 6v12"/>` + letterS),
	FileJSON:       parse(`<path d="M8.5 4h-1a2 2 0 0 0-2 2v4a2 2 0 0 1-2 2 2 2 0 0 1 2 2v4a2 2 0 0 0 2 2h1"/><path d="M15.5 4h1a2 2 0 0 1 2 2v4a2 2 0 0 0 2 2 2 2 0 0 0-2 2v4a2 2 0 0 1-2 2h-1"/>`),
	FileConfig:     parse(`<path d="M4 7h3"/><path d="M11 7h9"/><path d="M4 12h3"/><path d="M11 12h6"/><path d="M4 17h3"/><path d="M11 17h9"/>`),
	FileMarkdown:   parse(`<path d="M2.5 17V7l4.25 5L11 7v10"/><path d="M18 7v10"/><path d="m14.5 13.5 3.5 3.5 3.5-3.5"/>`),
	FileHTML:       parse(`<path d="m7.5 7-5 5 5 5"/><path d="m16.5 7 5 5-5 5"/><path d="m13.5 5-3 14"/>`),
	FileCSS:        parse(`<path d="M5 9h15"/><path d="M4 15h15"/><path d="M10.5 4 8 20"/><path d="M16 4l-2.5 16"/>`),
	FileShell:      parse(`<path d="m4 6 6 6-6 6"/><path d="M13 18h7"/>`),
	FileRust:       parse(`<path d="M3.5 18V6h3.7a3.6 3.6 0 0 1 0 7.2H3.5"/><path d="m7.5 13.2 3 4.8"/><path d="M20.5 11.6c-.5-1-1.6-1.6-3-1.6-1.7 0-2.9.8-2.9 2s1.2 1.7 2.9 2 3 .8 3 2-1.3 2-3 2c-1.5 0-2.7-.6-3.1-1.6"/>`),
	FileDocker:     DevContainer,
	FileGit:        GitBranch,
	FileImage:      parse(`<rect x="3" y="4" width="18" height="16" rx="2"/><circle cx="8.5" cy="9.5" r="1.5"/><path d="m21 15-4.6-4.6a1.5 1.5 0 0 0-2.1 0L6 19.5"/>`),
	FileLock:       parse(`<rect x="5" y="11" width="14" height="10" rx="2"/><path d="M8 11V7.5a4 4 0 0 1 8 0V11"/>`),
}

const letterS = `<path d="M20.5 8.7C20 7.1 18.7 6 17 6c-2 0-3.5 1.2-3.5 3s1.5 2.6 3.5 3 3.5 1.2 3.5 3-1.5 3-3.5 3c-1.7 0-3-1.1-3.5-2.7"/>`

// Icon is the kind's icon.
func (k FileKind) Icon() *ui.SVG {
	if k >= FileKinds {
		k = FileOther
	}
	return files[k]
}

// byBase are the files known by their whole name, exactly as written.
var byBase = map[string]FileKind{
	"go.mod": FileGo, "go.work": FileGo,
	"Dockerfile": FileDocker, "Containerfile": FileDocker, ".dockerignore": FileDocker,
	"docker-compose.yml": FileDocker, "docker-compose.yaml": FileDocker, "compose.yml": FileDocker, "compose.yaml": FileDocker,
	".gitignore": FileGit, ".gitattributes": FileGit, ".gitmodules": FileGit, ".gitkeep": FileGit, ".mailmap": FileGit,
	"go.sum": FileLock, "go.work.sum": FileLock, "package-lock.json": FileLock, "pnpm-lock.yaml": FileLock, "bun.lockb": FileLock,
	"npm-shrinkwrap.json": FileLock,
	".bashrc":             FileShell, ".zshrc": FileShell, ".profile": FileShell, ".bash_profile": FileShell,
}

// byExt are the others, by what follows the name's last dot, in small letters.
var byExt = map[string]FileKind{
	"go": FileGo,
	"py": FilePython, "pyi": FilePython, "pyw": FilePython,
	"js": FileJavaScript, "jsx": FileJavaScript, "mjs": FileJavaScript, "cjs": FileJavaScript,
	"ts": FileTypeScript, "tsx": FileTypeScript, "mts": FileTypeScript, "cts": FileTypeScript,
	"json": FileJSON, "jsonc": FileJSON, "json5": FileJSON, "jsonl": FileJSON,
	"yaml": FileConfig, "yml": FileConfig, "toml": FileConfig,
	"md": FileMarkdown, "markdown": FileMarkdown, "mdx": FileMarkdown,
	"html": FileHTML, "htm": FileHTML,
	"css": FileCSS, "scss": FileCSS, "sass": FileCSS, "less": FileCSS,
	"sh": FileShell, "bash": FileShell, "zsh": FileShell, "fish": FileShell, "ps1": FileShell, "bat": FileShell, "cmd": FileShell,
	"rs":         FileRust,
	"dockerfile": FileDocker,
	"png":        FileImage, "jpg": FileImage, "jpeg": FileImage, "gif": FileImage, "webp": FileImage, "bmp": FileImage, "ico": FileImage,
	"svg": FileImage, "avif": FileImage, "tiff": FileImage, "tif": FileImage, "heic": FileImage,
	"lock": FileLock,
}

// longestExt is the longest extension known: a longer one is none of them.
const longestExt = len("dockerfile")

// FileKindOf is the kind of the file with this name, or path: by its whole
// name, else by its extension. A name it doesn't know, and any that isn't
// plainly one it knows, is FileOther.
func FileKindOf(name string) FileKind {
	if i := strings.LastIndexByte(name, '/'); i >= 0 {
		name = name[i+1:]
	}
	if k, ok := byBase[name]; ok {
		return k
	}
	i := strings.LastIndexByte(name, '.')
	if i <= 0 || len(name)-i-1 > longestExt {
		return FileOther
	}
	ext := name[i+1:]
	for j := 0; j < len(ext); j++ {
		if c := ext[j]; c >= 'A' && c <= 'Z' {
			ext = strings.ToLower(ext)
			break
		}
	}
	return byExt[ext]
}
