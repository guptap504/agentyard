package agent

import (
	"slices"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/ui/icon"
	"github.com/guptap504/agentyard/desktop/ui/kit"
)

// toolchains are the ones an agent can be given (internal/detect
// Toolchains): each a shared tool layer or a Debian package, at the version
// the folder's files name, else agentyard's pinned one.
var toolchains = []kit.Option{
	{Value: "go", Label: "Go", Detail: "go.mod's version, else the latest"},
	{Value: "node", Label: "Node.js", Detail: "with the project's npm, pnpm, yarn or bun"},
	{Value: "python", Label: "Python", Detail: "uv, pyenv or conda: choose below"},
	{Value: "rust", Label: "Rust", Detail: "rustup, cargo, clippy, rustfmt"},
	{Value: "ruby", Label: "Ruby", Detail: "Debian's, with bundler"},
	{Value: "java", Label: "Java", Detail: "JDK 21, Maven for a pom.xml"},
	{Value: "cmake", Label: "CMake", Detail: "CMake for C and C++"},
}

// pythons are where a Python project's Python comes from: each a shared,
// read-only tool layer.
var pythons = []kit.Option{
	{Label: "Automatic", Detail: "conda for an environment.yml, else uv", Icon: icon.Sparkles},
	{Value: "uv", Label: "uv", Detail: "a standalone CPython at the project's version, and uv for venvs and installs", Icon: icon.Zap},
	{Value: "pyenv", Label: "pyenv", Detail: "CPython built by pyenv, which .python-version files steer", Icon: icon.Layers},
	{Value: "conda", Label: "conda", Detail: "Miniforge (conda and mamba, conda-forge); environments go in the agent's home", Icon: icon.Boxes},
}

// toolchainPicker is a box per toolchain. found marks the ones the folder's
// files call for (its key → the file, such as go.mod); it may be nil.
func toolchainPicker(v *ui.Signal[[]string], found func() map[string]string) {
	ui.Column().Role(ui.RoleGroup).Label("Toolchains").Style(kit.Wide, s.Gap(6)).Children(func() {
		for two := range slices.Chunk(toolchains, 2) {
			ui.Row().Style(kit.Wide, s.Align(s.Stretch), s.Gap(6)).Children(func() {
				for _, t := range two {
					on := follow(func() bool { return slices.Contains(v.Get(), t.Value) }, func(yes bool) {
						left := without(v.Peek(), t.Value)
						if yes {
							left = append(left, t.Value)
						}
						if left == nil {
							left = []string{} // none, where nil would leave them as they are
						}
						v.Set(left)
					})
					ui.Column().Style(s.Grow(1), s.Basis(0), s.MinWidth(0), s.Padding(8, 10), s.Radius(8), s.BorderWidth(1), s.Gap(2), s.Dynamic(func() s.Attr {
						if on.Get() {
							return s.Of(s.BorderColor(s.Hex("#0ea5e999")), s.Background(s.Hex("#0ea5e91a")))
						}
						return s.BorderColor(s.Palette.Border)
					})).Children(func() {
						kit.Checkbox(on, t.Label, t.Detail).Style(kit.Wide)
						if found != nil {
							ui.DynamicOn(func() string { return found()[t.Value] }, func(file string) {
								if file != "" {
									ui.Text("in "+file).Style(kit.Mono, s.FontSize(10), s.TextColor(kit.Green), s.PaddingLeft(24))
								}
							})
						}
					})
				}
				if len(two) == 1 {
					ui.Box().Style(s.Grow(1), s.Basis(0), s.Padding(0, 11)) // a box's own
				}
			})
		}
	})
}
