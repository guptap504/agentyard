package canvas

import (
	"encoding/json"
	"runtime"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/icon"
	"github.com/guptap504/agentyard/desktop/ui/keys"
	"github.com/guptap504/agentyard/desktop/ui/kit"
)

// key is an app shortcut for the page: by what it types, or by where it is on
// the keyboard for one that Shift changes (/, 1).
type key struct {
	Meta  bool   `json:"meta"`
	Ctrl  bool   `json:"ctrl"`
	Shift bool   `json:"shift"`
	Key   string `json:"key"`
	Code  string `json:"code"`
	Text  bool   `json:"text"` // a text field keeps it
}

// script tells the page the theme it starts in and the app's keys, which
// Excalidraw mustn't see: the page leaves them and the web view gives them to
// the window. Find and the text's size aren't: they're Excalidraw's own
// search and zoom (keys.PageKeeps).
func script(m keys.Map, dark bool) string {
	var ks []key
	m.Each(func(act keys.Action, m ui.Modifiers, k ui.Key) {
		if keys.PageKeeps(act) {
			return
		}
		x := key{Meta: m&ui.Super != 0, Ctrl: m&ui.Ctrl != 0, Shift: m&ui.Shift != 0, Text: keys.TextKeeps(act)}
		switch {
		case k >= ui.KeyA && k <= ui.KeyZ:
			x.Key = string(rune('a' + int(k-ui.KeyA)))
		case k >= ui.Key1 && k <= ui.Key9:
			x.Code = "Digit" + string(rune('1'+int(k-ui.Key1)))
		default:
			x.Key, x.Code = named[k][0], named[k][1]
		}
		ks = append(ks, x)
	})
	b, err := json.Marshal(map[string]any{"theme": theme(dark), "keys": ks})
	if err != nil {
		panic(err) // strings and bools
	}
	return "window.agentyard = " + string(b) + ";"
}

var named = map[ui.Key][2]string{
	ui.KeyUp: {"ArrowUp"}, ui.KeyDown: {"ArrowDown"}, ui.KeyLeft: {"ArrowLeft"}, ui.KeyRight: {"ArrowRight"}, ui.KeyBackspace: {"Backspace"},
	ui.KeySlash: {"", "Slash"}, ui.KeyComma: {"", "Comma"}, ui.KeyBackquote: {"", "Backquote"},
}

// OS is whose web view is missing; tests change it.
var OS = runtime.GOOS

const webView2 = "https://developer.microsoft.com/microsoft-edge/webview2/"

// missing says what to install on a computer with no web view. The app runs
// none of it: on Linux it needs root.
func missing(a *app.App, goos string) {
	what, cmds := "the system's web view", [][2]string(nil)
	switch goos {
	case "windows":
		what, cmds = "Microsoft's WebView2 Runtime", [][2]string{{"In a terminal", "winget install Microsoft.EdgeWebView2Runtime"}}
	case "linux":
		what, cmds = "WebKitGTK 6.0", [][2]string{
			{"Debian, Ubuntu", "sudo apt install libwebkitgtk-6.0-4"},
			{"Fedora", "sudo dnf install webkitgtk6.0"},
			{"Arch", "sudo pacman -S webkitgtk-6.0"},
		}
	}
	ui.Column().Style(kit.Fill, s.Align(s.Center), s.Justify(s.Center), s.Padding(24)).Children(func() {
		ui.Column().Style(kit.Wide, s.MaxWidth(420), s.Gap(12)).Children(func() {
			ui.Icon(icon.PenTool).Style(kit.Square(24), kit.Muted, s.AlignSelf(s.Start))
			ui.Text("The canvas needs a web view").Role(ui.RoleHeading).Style(s.FontSize(14), s.FontWeight(s.Medium))
			ui.Text("Only the canvas does: the rest of agentyard works without one. Install "+what+", then quit agentyard and open it again. Agents keep running meanwhile.").Style(s.FontSize(14), kit.Muted, s.LineHeight(1.6))
			for _, c := range cmds {
				ui.Column().Style(kit.Wide, s.Gap(4)).Children(func() {
					ui.Text(c[0]).Style(kit.Small)
					kit.CodeBox(c[1])
				})
			}
			if goos == "windows" {
				kit.Button(kit.Outline, kit.SM, icon.ExternalLink, "Download it from Microsoft", func() { a.OpenLink(webView2) }).Style(s.AlignSelf(s.Start))
			}
		})
	})
}
