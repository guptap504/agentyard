// Package kit is the app's design system: the colours, type and parts of
// the web app before it (gui/, removed in 0.9.0) on MyGo's own
// behaviour (focus, keys, accessibility), which it only gives a look.
//
// Everything here is used inside a view, on the main thread. Confirmations,
// file pickers and menus are the system's: app.Confirm, native.System, and
// Menu here.
package kit

import (
	"embed"
	"image"
	"image/color"
	"image/png"
	"log"
	"sync"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

//go:embed fonts/*.ttf art/*.png
var files embed.FS

// RegisterFonts makes Geist and Geist Mono (OFL, fonts/LICENSE) known. Call
// it before the first window.
var RegisterFonts = sync.OnceFunc(func() {
	for _, f := range []struct{ file, family string }{
		{"Geist-Regular", "Geist"}, {"Geist-Medium", "Geist"}, {"Geist-SemiBold", "Geist"}, {"Geist-Bold", "Geist"},
		{"GeistMono-Regular", MonoFamily}, {"GeistMono-Bold", MonoFamily}, {"GeistMono-Italic", MonoFamily},
	} {
		data, err := files.ReadFile("fonts/" + f.file + ".ttf")
		if err == nil {
			err = ui.RegisterFont(data, f.family)
		}
		if err != nil {
			log.Println("font:", f.file, err)
		}
	}
})

// MonoFamily is the font of code and terminals.
const MonoFamily = "Geist Mono"

type tokens struct {
	bg, fg, primary, primaryFg, muted, mutedFg, accentHover, border, input, ring, destructive, selection string
}

// shadcn's neutral theme.
var (
	lightTokens = tokens{
		bg: "#ffffff", fg: "#0a0a0a", primary: "#171717", primaryFg: "#fafafa",
		muted: "#f5f5f5", mutedFg: "#737373", accentHover: "#ebebeb", border: "#e5e5e5",
		input: "#e5e5e5", ring: "#a1a1a1", destructive: "#e7000b", selection: "#c8d7f0",
	}
	darkTokens = tokens{
		bg: "#0a0a0a", fg: "#fafafa", primary: "#e5e5e5", primaryFg: "#171717",
		muted: "#262626", mutedFg: "#a1a1a1", accentHover: "#303030", border: "#ffffff1a",
		input: "#ffffff26", ring: "#737373", destructive: "#ff6467", selection: "#3a4256",
	}
)

func (k tokens) theme(base *ui.Theme) *ui.Theme {
	t := *base
	t.Background = s.Hex(k.bg)
	t.Surface = s.Hex(k.muted)
	t.SurfaceHover = s.Hex(k.accentHover)
	t.SurfacePressed = s.Hex(k.accentHover)
	t.Border = s.Hex(k.border)
	t.BorderStrong = s.Hex(k.input)
	t.Text = s.Hex(k.fg)
	t.TextMuted = s.Hex(k.mutedFg)
	t.Accent = s.Hex(k.primary)
	t.AccentHover = s.Hex(k.primary).Alpha(0.9)
	t.AccentPressed = s.Hex(k.primary).Alpha(0.8)
	t.AccentText = s.Hex(k.primaryFg)
	t.Danger = s.Hex(k.destructive)
	t.Focus = s.Hex(k.ring).Alpha(0.5)
	t.FocusRingWidth = 3
	t.FocusRingOffset = 0
	t.DisabledOpacity = 0.5
	t.Selection = s.Hex(k.selection)
	t.Radius = 8 // rounded-md
	t.FontSize = 14
	t.Font = "Geist"
	return &t
}

// Light and Dark are the window's themes (Context.SetThemes).
var (
	Light = lightTokens.theme(ui.LightTheme())
	Dark  = darkTokens.theme(ui.DarkTheme())
)

// The backgrounds a window has before its first frame.
var (
	LightBackground = s.Hex("#ffffff")
	DarkBackground  = s.Hex("#0b0b0e")
)

func ld(light, dark string) s.Color { return s.LightDark(s.Hex(light), s.Hex(dark)) }

// The colours beside the theme's own (s.Palette.Text, TextMuted, Background,
// Border, Danger). Each follows the theme by itself.
var (
	Sidebar    = ld("#fafafa", "#171717") // behind the sidebar where the window shows no material
	Popover    = ld("#ffffff", "#171717") // dialogs, popovers, cards
	Accent     = ld("#f5f5f5", "#262626") // the row chosen, the pointer's button
	AccentHalf = ld("#f5f5f580", "#26262680")
	// Over the sidebar's material the plain accent would hardly show.
	SidebarAccent = ld("#0000000f", "#ffffff17")
	Scrim         = ld("#00000040", "#00000080") // over the window behind a dialog, which is blurred too
	Hairline      = ld("#e5e5e599", "#ffffff10") // border-border/60
	Ring          = ld("#0a0a0a1a", "#fafafa1a") // ring-foreground/10
	Input         = ld("#e5e5e5", "#ffffff26")
	InputFill     = ld("#ffffff00", "#ffffff0b")
	InputRing     = ld("#a1a1a1", "#737373")
	Faint         = ld("#0a0a0a26", "#fafafa26") // foreground/15
	Muted70       = ld("#737373b3", "#a1a1a1b3")
	Green         = ld("#047857", "#34d399")
	Red           = ld("#b91c1c", "#fca5a5")
	Sky           = ld("#0369a1", "#38bdf8")
	Amber         = ld("#b45309", "#fbbf24")
	Violet        = ld("#7c3aed", "#a78bfa")
	Pill          = s.Hex("#fbbf24e6") // needs you: black text on it
	Black         = s.Hex("#000000")
	Primary       = ld("#171717", "#e5e5e5")
	PrimaryText   = ld("#fafafa", "#171717")
)

// Attributes most views use.
var (
	Row   = s.Of(s.Direction(s.Horizontal), s.Align(s.Center))
	Grow  = s.Of(s.Grow(1), s.MinWidth(0))
	Fill  = s.Of(s.Width(s.Fill), s.Height(s.Fill))
	Wide  = s.Width(s.Fill)
	One   = s.Of(s.SingleLine(true), s.MinWidth(0)) // one line, cut with …
	Muted = s.TextColor(s.Palette.TextMuted)
	Small = s.Of(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
	Mono  = s.Font(MonoFamily)
	// Icon sizes.
	I12, I14, I16 = s.Of(s.Size(12, 12), s.NoShrink(true)), s.Of(s.Size(14, 14), s.NoShrink(true)), s.Of(s.Size(16, 16), s.NoShrink(true))
)

// Square is size wide and high.
func Square(size float32) s.Attr { return s.Of(s.Width(size), s.Height(size)) }

// TermColors are a terminal's: term/theme.json and theme-light.json. The
// editor has colours of its own (package code).
type TermColors struct {
	Background, Foreground, Cursor, CursorText, Selection s.Color
	ANSI                                                  [16]s.Color
}

// Terminal is the terminal's colours, dark or light.
func Terminal(dark bool) TermColors {
	j := termLight
	if dark {
		j = termDark
	}
	c := TermColors{s.Hex(j[0]), s.Hex(j[1]), s.Hex(j[2]), s.Hex(j[3]), s.Hex(j[4]), [16]s.Color{}}
	for i := range c.ANSI {
		c.ANSI[i] = s.Hex(j[5+i])
	}
	return c
}

// background, foreground, cursor, cursor's text, selection, then the 16.
var termDark = [21]string{"#0b0b0e", "#d8dae0", "#e6e6e6", "#0b0b0e", "#3a4256",
	"#1c1f26", "#f2777a", "#99cc99", "#ffcc66", "#6699cc", "#cc99cc", "#66cccc", "#d3d0c8",
	"#5c6370", "#ff8c8f", "#b5e8b5", "#ffe08a", "#8cb4ff", "#e0b0e0", "#8ae6e6", "#ffffff"}
var termLight = [21]string{"#ffffff", "#24292f", "#24292f", "#ffffff", "#c8d7f0",
	"#24292f", "#c4302b", "#1f7a35", "#8a6100", "#0a58ca", "#8a3fb0", "#0b7285", "#6e7781",
	"#57606a", "#a4261f", "#17672b", "#735200", "#0848a8", "#722e95", "#085e6e", "#8c959f"}

// Art shows an illustration (yard, resting, messages, activity, peers,
// machines), size wide. They're drawn for the dark theme; in the light one
// they're inverted with the hue turned back, so that their orange stays.
func Art(name string, size float32) ui.Element {
	w, h := art(name, true).Size()
	fit := s.Of(s.Width(size), s.Height(size*float32(h)/float32(w)))
	return ui.Column().Style(fit, s.NoShrink(true)).AccessHidden(true).Children(func() {
		c := ui.Current()
		ui.DynamicOn(func() bool { return c.Theme().Dark }, func(dark bool) {
			ui.Image(art(name, dark)).Style(fit)
		})
	})
}

type artKey struct {
	name string
	dark bool
}

var arts sync.Map

func art(name string, dark bool) *ui.Bitmap {
	k := artKey{name, dark}
	if b, ok := arts.Load(k); ok {
		return b.(*ui.Bitmap)
	}
	f, err := files.Open("art/" + name + ".png")
	if err != nil {
		panic(err) // a name that isn't one of ours
	}
	defer f.Close()
	img, err := png.Decode(f)
	if err != nil {
		panic(err)
	}
	if !dark {
		img = inverted(img)
	}
	b := ui.NewBitmap(img)
	arts.Store(k, b)
	return b
}

// inverted is CSS's invert(1) hue-rotate(180deg).
func inverted(src image.Image) image.Image {
	r := src.Bounds()
	out := image.NewNRGBA(r)
	to := func(v float64) uint8 { return uint8(min(255, max(0, v+0.5))) }
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := r.Min.X; x < r.Max.X; x++ {
			c := color.NRGBAModel.Convert(src.At(x, y)).(color.NRGBA)
			r, g, b := 255-float64(c.R), 255-float64(c.G), 255-float64(c.B)
			out.SetNRGBA(x, y, color.NRGBA{A: c.A,
				R: to(-0.574*r + 1.430*g + 0.144*b),
				G: to(0.426*r + 0.430*g + 0.144*b),
				B: to(0.426*r + 1.430*g - 0.856*b)})
		}
	}
	return out
}

// TabLook is a terminal's tab.
var TabLook = s.Of(Row, s.Height(28), s.NoShrink(true), s.Padding(0, 10), s.Gap(6), s.Radius(8), s.FontSize(12), Muted,
	s.Hover(s.Background(AccentHalf), s.TextColor(s.Palette.Text)), s.Checked(s.Background(Accent), s.TextColor(s.Palette.Text)))
