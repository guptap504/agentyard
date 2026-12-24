package uitest

import (
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/ui/icon"
	"github.com/guptap504/agentyard/desktop/ui/kit"
)

// Every part of the kit in one picture (AGENTYARD_SHOTS), and that its
// controls do what they say.
func TestKit(t *testing.T) {
	kit.RegisterFonts()
	name, host, combo := ui.NewSignal(""), ui.NewSignal("vm"), ui.NewSignal("")
	check, on, open := ui.NewSignal(true), ui.NewSignal(false), ui.NewSignal(false)
	chips, picks := ui.NewSignalFunc([]string{"api.example.com"}, nil), ui.NewSignalFunc([]string{"go"}, nil)
	at, seg := ui.NewSignal(0), ui.NewSignal("a")
	clicks := 0
	opts := func() []kit.Option {
		return []kit.Option{{Value: "vm", Label: "MicroVM", Detail: "Its own kernel", Icon: icon.MicroVM}, {Value: "none", Label: "Unisolated", Detail: "As you, with your files", Icon: icon.Unisolated}, {Value: "x", Label: "gVisor", Disabled: "Linux only"}}
	}
	tt := ui.NewTester(func() {
		c := ui.Current()
		c.SetThemes(kit.Light, kit.Dark)
		ui.Row().Style(kit.Fill, s.Background(s.Palette.Background), s.Padding(20), s.Gap(24), s.Align(s.Start)).Children(func() {
			ui.Column().Style(s.Grow(1), s.Basis(0), s.MinWidth(0), s.Gap(14)).Children(func() {
				ui.Row().Style(kit.Row, s.Gap(8)).Children(func() {
					kit.Button(kit.Default, kit.MD, icon.Play, "Start", func() { clicks++ })
					kit.Button(kit.Outline, kit.MD, nil, "Outline", nil)
					kit.Button(kit.Ghost, kit.SM, nil, "Ghost", nil)
					kit.Button(kit.Danger, kit.SM, icon.Trash2, "Remove", nil)
					kit.BusyButton(kit.Default, kit.SM, nil, "Busy", ui.NewSignal(true), nil)
					kit.IconButton(kit.SM, icon.X, "Close", "⌘W", nil)
				})
				ui.Row().Style(kit.Row, s.Gap(8)).Children(func() {
					for i, x := range []string{"neutral", "info", "warn", "bad", "good"} {
						kit.Badge(kit.Tone(i), x)
					}
					kit.Count("3", true)
					kit.Kbd("⌘K")
					kit.Spinner(16)
				})
				kit.Field{Label: "Name", Hint: "What peers call it"}.Show(func() { kit.TextField(name, "Name", "web") })
				kit.Field{Label: "Isolation", Error: func() string { return "Choose one" }}.Show(func() { kit.Select(host, "Isolation", opts) })
				kit.Field{Label: "Model", Why: func() string { return "No model to choose here." }}.Show(func() { kit.Combo(combo, "Model", "Any", opts) })
				kit.Field{Label: "Hosts"}.Show(func() { kit.Chips{Values: chips, Label: "Hosts", Placeholder: "host…"}.Show() })
				kit.Field{Label: "Tools"}.Show(func() { kit.PickChips(picks, "Tools", func() []string { return []string{"go", "node", "python"} }) })
				kit.TextArea(ui.NewSignal("Several\nlines"), "Text", "", 3)
				kit.SearchField(ui.NewSignal(""), "Search", "Search…")
				kit.Checkbox(check, "Read only", "The agent can't write there")
				kit.Switch(on, "Autostart", "With the daemon")
				kit.Segments(seg, "Side", []kit.Option{{Value: "a", Label: "Split"}, {Value: "b", Label: "Unified"}})
			})
			ui.Column().Style(s.Grow(1), s.Basis(0), s.MinWidth(0), s.Gap(14)).Children(func() {
				kit.Note(kit.Warn, icon.TriangleAlert, "It runs an older spec", "Restart it to apply the new one.")
				kit.ErrorBox(func() string { return "couldn't reach devbox: timed out" })
				kit.CodeBox("sudo usermod -aG kvm $USER")
				kit.Progress("Downloading", func() float64 { return 0.4 })
				kit.Card(func() { ui.Text("A card") })
				kit.Table([]kit.Column{{Title: "Host"}, {Title: "Agents"}}, func() []string { return []string{"devbox", "gpu"} }, func(x string) string { return x },
					func(x string, col int) { ui.Text([]string{x, "2"}[col]) })
				ui.Box().Style(s.Height(150), kit.Wide).Children(func() {
					kit.Tabs(at, "Settings", []kit.Tab{{Label: "General", View: func() { ui.Text("general things") }}, {Label: "Network", Mark: func() bool { return true }, View: func() { ui.Text("network things") }}})
				})
				kit.Empty("resting", "Nothing here", "Add a project to start.")
				kit.Button(kit.Outline, kit.SM, nil, "Open the dialog", func() { open.Set(true) })
			})
		})
		kit.Dialog{Title: "A dialog", Description: "With a form.", Body: func() { ui.Text("its body") }, Footer: func() { kit.Button(kit.Default, kit.SM, nil, "Save", func() { open.Set(false) }) }}.Show(open)
	}, 1100, 900)
	defer tt.Close()
	do := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
		tt.Advance(300 * time.Millisecond)
	}
	shot := func(file string) {
		dir := os.Getenv("AGENTYARD_SHOTS")
		if dir == "" {
			return
		}
		f, err := os.Create(filepath.Join(dir, file))
		if err == nil {
			err = png.Encode(f, tt.Image())
			f.Close()
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	tt.Advance(300 * time.Millisecond)
	shot("kit-light.png")
	tt.SetDark(true)
	tt.Advance(300 * time.Millisecond)
	shot("kit-dark.png")
	do("Start")
	do("Read only")
	do("Autostart")
	do("Unified")
	do("Network")
	if clicks != 1 || check.Peek() || !on.Peek() || seg.Peek() != "b" || at.Peek() != 1 || !tt.HasText("network things") {
		t.Errorf("clicks %d, check %v, switch %v, segment %q, tab %d", clicks, check.Peek(), on.Peek(), seg.Peek(), at.Peek())
	}
	do("Isolation")
	shot("kit-select.png")
	do("Unisolated")
	if host.Peek() != "none" {
		t.Errorf("chose %q", host.Peek())
	}
	do("Open the dialog")
	if !tt.HasText("its body") {
		t.Error("the dialog didn't open")
	}
	shot("kit-dialog.png")
	do("Save")
	if open.Peek() || tt.HasText("its body") {
		t.Error("the dialog didn't close")
	}
}
