package kit

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/ui/icon"
)

// fileHues are the colours of the files' icons, in light and in dark: a
// kind's own, and the muted text's for those that have none.
var fileHues = [icon.FileKinds][2]string{
	icon.FileOther:      {"#737373", "#a1a1a1"},
	icon.FileGo:         {"#0891b2", "#22d3ee"},
	icon.FilePython:     {"#2563eb", "#60a5fa"},
	icon.FileJavaScript: {"#a16207", "#facc15"},
	icon.FileTypeScript: {"#4f46e5", "#818cf8"},
	icon.FileJSON:       {"#b45309", "#fbbf24"},
	icon.FileConfig:     {"#a21caf", "#e879f9"},
	icon.FileMarkdown:   {"#0369a1", "#7dd3fc"},
	icon.FileHTML:       {"#c2410c", "#fb923c"},
	icon.FileCSS:        {"#7c3aed", "#a78bfa"},
	icon.FileShell:      {"#15803d", "#4ade80"},
	icon.FileRust:       {"#9a3412", "#fdba74"},
	icon.FileDocker:     {"#0284c7", "#38bdf8"},
	icon.FileGit:        {"#ea580c", "#f97316"},
	icon.FileImage:      {"#0f766e", "#2dd4bf"},
	icon.FileLock:       {"#737373", "#a1a1a1"},
}

var fileTints = func() (out [icon.FileKinds]s.Color) {
	for k, h := range fileHues {
		out[k] = ld(h[0], h[1])
	}
	return out
}()

// FileIcon is the icon of the file with this name, or path, in its kind's
// colour: 14 wide. Only the name says which (icon.FileKindOf).
func FileIcon(name string) ui.Element {
	k := icon.FileKindOf(name)
	return ui.Icon(k.Icon()).Style(I14, s.NoShrink(true), s.TextColor(fileTints[k]))
}
