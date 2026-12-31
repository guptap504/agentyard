// Package keys is the app's shortcuts: one table says what a key press does,
// what a terminal, an editor or a page must not see, and how each shortcut
// reads in menus and hints on this platform. On macOS they're ⌘ chords;
// elsewhere Ctrl+Shift ones (plain Ctrl+letters belong to the program in the
// terminal).
package keys

import (
	"runtime"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
)

// Action is something a key does.
type Action string

const (
	Palette       Action = "palette"
	Agents        Action = "agents"
	GoFile        Action = "go-file"
	FindInFiles   Action = "find-in-files"
	Shortcuts     Action = "shortcuts"
	Settings      Action = "settings"
	Attention     Action = "attention"
	Notices       Action = "notices"
	Controls      Action = "controls"
	NextAgent     Action = "next-agent"
	PrevAgent     Action = "prev-agent"
	NextWindow    Action = "next-window"
	PrevWindow    Action = "prev-window"
	NewShell      Action = "new-shell"
	CloseWindow   Action = "close-window"
	Find          Action = "find"
	Back          Action = "back"
	ToggleSidebar Action = "toggle-sidebar"
	AddProject    Action = "add-project"
	ViewHome      Action = "view-home"
	ViewMessages  Action = "view-messages"
	ViewActivity  Action = "view-activity"
	ViewPeers     Action = "view-peers"
	ViewMachines  Action = "view-machines"
	ViewResults   Action = "view-results"
	TextLarger    Action = "text-larger"
	TextSmaller   Action = "text-smaller"
	TextUsual     Action = "text-usual"
	// The browser pane's own, while it's on screen (PageActionOf).
	PageNew       Action = "page-new"
	PageClose     Action = "page-close"
	PageReopen    Action = "page-reopen"
	PageNext      Action = "page-next"
	PagePrev      Action = "page-prev"
	PageAddress   Action = "page-address"
	PageReload    Action = "page-reload"
	PageReloadAll Action = "page-reload-all"
	PageBack      Action = "page-back"
	PageForward   Action = "page-forward"
	PageFind      Action = "page-find"
	PageLarger    Action = "page-larger"
	PageSmaller   Action = "page-smaller"
	PageUsual     Action = "page-usual"
	PageTools     Action = "page-tools"
	// Window0 to window-8 are WindowAt(0) to WindowAt(8).
	Window0 Action = "window-0"
)

// WindowAt is the shortcut of a tab by its place, 0 to 8.
func WindowAt(i int) Action { return Action("window-" + strconv.Itoa(i)) }

// Place is a WindowAt action's place, or -1.
func (a Action) Place() int {
	if len(a) == len(Window0) && a[:7] == Window0[:7] {
		return int(a[7] - '0')
	}
	return -1
}

type chord struct {
	action Action
	shift  bool // ⌘⇧ on macOS; elsewhere every chord is Ctrl+Shift
	key    ui.Key
	name   string // as it's written; an accelerator's name for it is accel
	accel  string
}

// table is every shortcut. The first chord of an action is the one shown.
var table = func() []chord {
	t := []chord{
		{Palette, false, ui.KeyK, "K", "K"},
		{Agents, false, ui.KeyL, "L", "L"},
		{Shortcuts, false, ui.KeySlash, "/", "/"},
		{Settings, false, ui.KeyComma, ",", ","},
		{Attention, false, ui.KeyJ, "J", "J"},
		{Notices, true, ui.KeyO, "O", "O"},
		{Controls, true, ui.KeyS, "S", "S"},
		{NextAgent, false, ui.KeyDown, "↓", "Down"},
		{PrevAgent, false, ui.KeyUp, "↑", "Up"},
		{NextWindow, false, ui.KeyRight, "→", "Right"},
		{PrevWindow, false, ui.KeyLeft, "←", "Left"},
		{NewShell, false, ui.KeyT, "T", "T"},
		{CloseWindow, false, ui.KeyW, "W", "W"},
		{Find, false, ui.KeyF, "F", "F"},
		{ToggleSidebar, false, ui.KeyB, "B", "B"},
		{AddProject, false, ui.KeyN, "N", "N"},
		{ViewHome, true, ui.KeyA, "A", "A"},
		{ViewResults, true, ui.KeyD, "D", "D"},
		{ViewMessages, true, ui.KeyM, "M", "M"},
		{ViewActivity, true, ui.KeyE, "E", "E"},
		{ViewPeers, true, ui.KeyP, "P", "P"},
		{ViewMachines, true, ui.KeyH, "H", "H"},
	}
	for i := range 9 {
		n := strconv.Itoa(i + 1)
		t = append(t, chord{WindowAt(i), false, ui.Key1 + ui.Key(i), n, n})
	}
	return t
}()

// The file finder is ⌘P on macOS, as in editors, and elsewhere Ctrl+Shift+G
// (go): there Ctrl+P belongs to the program in the terminal, and
// Ctrl+Shift+P is Peers.
//
// Finding text in the files is ⌘⇧F on macOS, as in editors, and elsewhere
// Ctrl+Shift+R: there Ctrl+Shift+F is Find, and Ctrl+R is what searches in
// every shell, its history. No editor key is lost to it.
//
// The text's size is ⌘+, ⌘- and ⌘0 on macOS, as in every terminal and
// editor: ⌘= is ⌘+ without Shift, which nobody holds for it, and both are
// taken. Elsewhere they're Ctrl+Shift+=, Ctrl+Shift+- and Ctrl+Shift+0, by
// the rule of this table: plain Ctrl+- and Ctrl+/ type what undoes in a
// shell and in Emacs and goes to a line in nano (Ctrl+_), and stay the
// program's. Ctrl+Shift+- types it too: it's the one of the three taken. The
// keypad's + and - aren't keys the window is told of by name.
//
// back is ⌘⌫ on macOS, and elsewhere Ctrl+Shift+` as Ctrl+Shift+Backspace
// is taken on some desktops (it works where it isn't).
func (m Map) chords() []chord {
	if m.Mac {
		return append(table[:len(table):len(table)], chord{Back, false, ui.KeyBackspace, "⌫", "Backspace"}, chord{GoFile, false, ui.KeyP, "P", "P"}, chord{FindInFiles, true, ui.KeyF, "F", "F"},
			chord{TextLarger, false, ui.KeyEqual, "+", "Plus"}, chord{TextLarger, true, ui.KeyEqual, "+", "Plus"}, chord{TextSmaller, false, ui.KeyMinus, "-", "-"}, chord{TextUsual, false, ui.Key0, "0", "0"})
	}
	return append(table[:len(table):len(table)], chord{Back, false, ui.KeyBackquote, "`", "`"}, chord{Back, false, ui.KeyBackspace, "Backspace", "Backspace"}, chord{GoFile, false, ui.KeyG, "G", "G"}, chord{FindInFiles, false, ui.KeyR, "R", "R"},
		chord{TextLarger, false, ui.KeyEqual, "=", "="}, chord{TextSmaller, false, ui.KeyMinus, "-", "-"}, chord{TextUsual, false, ui.Key0, "0", "0"})
}

// pageChord is a key of the browser pane's.
type pageChord struct {
	action Action
	mods   ui.Modifiers
	key    ui.Key
	label  string
}

// pageChords are the browser pane's own keys. ⌘ alone is the app's, here as
// anywhere, so on macOS each has ⌥ too: with it, the arrows that go through the
// agent's tabs go through the pages. Finding and the size have the app's keys,
// which mean what's on screen, whatever it is. Elsewhere, where the app's are
// Ctrl+Shift, they're Ctrl and a letter as in every browser (the pane has them
// only while it's on screen, when no shell is), and the closed page comes back
// with Alt+Shift+T. The first of an action is the one shown.
func (m Map) pageChords() []pageChord {
	if m.Mac {
		const own = ui.Super | ui.Alt
		return []pageChord{
			{PageNew, own, ui.KeyT, "⌥⌘T"}, {PageClose, own, ui.KeyW, "⌥⌘W"}, {PageReopen, own | ui.Shift, ui.KeyT, "⌥⌘⇧T"},
			{PageNext, own, ui.KeyRight, "⌥⌘→"}, {PageNext, ui.Ctrl, ui.KeyTab, "⌃Tab"}, {PagePrev, own, ui.KeyLeft, "⌥⌘←"}, {PagePrev, ui.Ctrl | ui.Shift, ui.KeyTab, "⌃⇧Tab"},
			{PageAddress, own, ui.KeyL, "⌥⌘L"}, {PageReload, own, ui.KeyR, "⌥⌘R"}, {PageReloadAll, own | ui.Shift, ui.KeyR, "⌥⌘⇧R"},
			{PageBack, own, ui.KeyBracketLeft, "⌥⌘["}, {PageForward, own, ui.KeyBracketRight, "⌥⌘]"}, {PageFind, ui.Super, ui.KeyF, "⌘F"},
			{PageLarger, ui.Super, ui.KeyEqual, "⌘+"}, {PageLarger, ui.Super | ui.Shift, ui.KeyEqual, "⌘+"}, {PageSmaller, ui.Super, ui.KeyMinus, "⌘-"}, {PageUsual, ui.Super, ui.Key0, "⌘0"},
			{PageTools, own, ui.KeyI, "⌥⌘I"},
		}
	}
	const up = ui.Ctrl | ui.Shift
	return []pageChord{
		{PageNew, ui.Ctrl, ui.KeyT, "Ctrl+T"}, {PageClose, ui.Ctrl, ui.KeyW, "Ctrl+W"}, {PageReopen, ui.Alt | ui.Shift, ui.KeyT, "Alt+Shift+T"},
		{PageNext, ui.Ctrl, ui.KeyTab, "Ctrl+Tab"}, {PagePrev, up, ui.KeyTab, "Ctrl+Shift+Tab"},
		{PageAddress, ui.Ctrl, ui.KeyL, "Ctrl+L"}, {PageReload, ui.Ctrl, ui.KeyR, "Ctrl+R"}, {PageReload, 0, ui.KeyF5, "F5"}, {PageReloadAll, ui.Ctrl, ui.KeyF5, "Ctrl+F5"},
		{PageBack, ui.Alt, ui.KeyLeft, "Alt+←"}, {PageForward, ui.Alt, ui.KeyRight, "Alt+→"}, {PageFind, ui.Ctrl, ui.KeyF, "Ctrl+F"},
		{PageLarger, ui.Ctrl, ui.KeyEqual, "Ctrl++"}, {PageLarger, up, ui.KeyEqual, "Ctrl++"}, {PageSmaller, ui.Ctrl, ui.KeyMinus, "Ctrl+-"}, {PageUsual, ui.Ctrl, ui.Key0, "Ctrl+0"},
		{PageTools, 0, ui.KeyF12, "F12"},
	}
}

// PageActionOf is what a key press asks the browser pane for while it's on
// screen, "" when it isn't one of its own. It comes before ActionOf.
func (m Map) PageActionOf(mods ui.Modifiers, key ui.Key) Action {
	for _, c := range m.pageChords() {
		if c.key == key && c.mods == mods {
			return c.action
		}
	}
	return ""
}

// EachPage runs fn for every key of the browser pane's.
func (m Map) EachPage(fn func(a Action, mods ui.Modifiers, key ui.Key)) {
	for _, c := range m.pageChords() {
		fn(c.action, c.mods, c.key)
	}
}

// OfPage and PageLabel are Of and Label for the browser pane's keys.
func (m Map) OfPage(a Action) (ui.Modifiers, ui.Key) {
	for _, c := range m.pageChords() {
		if c.action == a {
			return c.mods, c.key
		}
	}
	return 0, 0
}

func (m Map) PageLabel(a Action) string {
	for _, c := range m.pageChords() {
		if c.action == a {
			return c.label
		}
	}
	return ""
}

// Map is the table on one platform.
type Map struct{ Mac bool }

// Here is this platform's.
var Here = Map{Mac: runtime.GOOS == "darwin"}

func (m Map) mods(c chord) ui.Modifiers {
	switch {
	case !m.Mac:
		return ui.Ctrl | ui.Shift
	case c.shift:
		return ui.Super | ui.Shift
	}
	return ui.Super
}

// ActionOf is what a key press asks the app for, "" when it isn't the app's.
func (m Map) ActionOf(mods ui.Modifiers, key ui.Key) Action {
	for _, c := range m.chords() {
		if c.key == key && m.mods(c) == mods {
			return c.action
		}
	}
	return ""
}

// Each runs fn for every chord.
func (m Map) Each(fn func(a Action, mods ui.Modifiers, key ui.Key)) {
	for _, c := range m.chords() {
		fn(c.action, m.mods(c), c.key)
	}
}

func (m Map) find(a Action) (chord, bool) {
	for _, c := range m.chords() {
		if c.action == a {
			return c, true
		}
	}
	return chord{}, false
}

// Of is an action's chord, for kit.MenuItem; key 0 if it has none.
func (m Map) Of(a Action) (ui.Modifiers, ui.Key) {
	c, ok := m.find(a)
	if !ok {
		return 0, 0
	}
	return m.mods(c), c.key
}

// Label is how a shortcut reads in menus and hints: ⌘K, Ctrl+Shift+K.
func (m Map) Label(a Action) string {
	c, ok := m.find(a)
	switch {
	case !ok:
		return ""
	case !m.Mac:
		return "Ctrl+Shift+" + c.name
	case c.shift:
		return "⌘⇧" + c.name
	}
	return "⌘" + c.name
}

// Mod writes one of a form's or an editor's own keys: ⌘S, Ctrl+S.
func (m Map) Mod(key string) string {
	if m.Mac {
		return "⌘" + key
	}
	return "Ctrl+" + key
}

// Accelerator is an action's key for the window's menu, "" for one the menu
// mustn't take: a menu's keys go before what has the keyboard, and these a
// text field, the editor or (on macOS, where the menu is first) the canvas may
// keep.
func (m Map) Accelerator(a Action) string {
	c, ok := m.find(a)
	if !ok || TextKeeps(a) || m.EditorKeeps(a) || m.Mac && PageKeeps(a) {
		return ""
	}
	switch {
	case !m.Mac:
		return "Ctrl+Shift+" + c.accel
	case c.shift:
		return "Cmd+Shift+" + c.accel
	}
	return "Cmd+" + c.accel
}

// TextKeeps says that a text field keeps an app key while it has the
// keyboard: the arrows move or select there, and ⌘⌫ deletes the line.
func TextKeeps(a Action) bool {
	switch a {
	case NextAgent, PrevAgent, NextWindow, PrevWindow, Back:
		return true
	}
	return false
}

// EditorKeeps says it of the code editor: on macOS ⌘F is its own find and
// ⌘/ comments the line, and the arrows and ⌘⌫ are a text field's.
func (m Map) EditorKeeps(a Action) bool {
	return TextKeeps(a) || m.Mac && (a == Find || a == Shortcuts)
}

// PageKeeps says that the canvas keeps an app key while it has the keyboard:
// its own search, and its own zoom of the drawing, which are on the keys of
// Find and of the text's size.
func PageKeeps(a Action) bool {
	switch a {
	case Find, TextLarger, TextSmaller, TextUsual:
		return true
	}
	return false
}

// ProgramGets says whether a terminal's program sees a key: never the app's,
// and on macOS no ⌘ key (copy, paste and quit are the menu's).
func (m Map) ProgramGets(mods ui.Modifiers, key ui.Key) bool {
	return m.ActionOf(mods, key) == "" && !(m.Mac && mods&ui.Super != 0)
}

// Group is a part of the shortcuts sheet.
type Group struct {
	Title string
	Items []Item
}

// Item is a line of it: its keys as they're written (none: a remark).
type Item struct {
	Keys []string
	Text string
}

// Sheet is every key the app has. Features add theirs with
// app.Feature.Sheet.
func (m Map) Sheet() []Group {
	k := func(as ...Action) []string {
		out := make([]string, len(as))
		for i, a := range as {
			out[i] = m.Label(a)
		}
		return out
	}
	return []Group{
		{"Go to", []Item{
			{k(Agents), "An agent (type to find one of its windows too)"},
			{k(NextAgent, PrevAgent), "Next, previous agent in the sidebar"},
			{k(GoFile), "Find a file of this agent's project by its name (name:12 for a line)"},
			{k(FindInFiles), "Find text in the files of this agent's project"},
			{k(Palette), "Commands: this agent's actions, views, add a project or machine"},
			{k(Attention), "The next agent that needs you"},
			{k(Notices), "The messages in the window's corner: again for the one before, Tab for their buttons, Esc closes one"},
			{k(Controls), "The sidebar and the header, from a terminal or an editor, which keep Tab: Tab and Shift+Tab go through their buttons, and the key again goes back"},
			{k(Back), "Back to the agent or page you were on before (not between an agent's tabs)"},
			{k(ToggleSidebar), "Show or hide the sidebar"},
		}},
		{"Views", []Item{
			{k(ViewHome), "Agents"},
			{k(ViewResults), "Results: what your agents published"},
			{k(ViewMessages), "Messages"},
			{k(ViewActivity), "Activity"},
			{k(ViewPeers), "Peers"},
			{k(ViewMachines), "Machines"},
			{nil, "A view's key again goes back to Agents"},
		}},
		{"Tabs", []Item{
			{k(NextWindow, PrevWindow), "Next, previous tab: the agent, its canvas and editor (once opened), its shells"},
			{[]string{m.Label(Window0) + "–9"}, "A tab of this agent, by its place in the bar"},
			{k(NewShell), "A new shell where the agent runs"},
			{k(CloseWindow), "Close the shell, the canvas (its drawing stays), or the editor's file (the agent's own window stays)"},
			{k(Find), "Find in the window, its history too (Enter, Shift+Enter: next, previous); in the editor, find and replace"},
			{k(TextLarger, TextSmaller, TextUsual), "Larger and smaller text in the terminals and the editor, and the usual size again (on the canvas they zoom the drawing)"},
			{[]string{map[bool]string{true: "⌘-click", false: "Ctrl-click"}[m.Mac]}, "Open a link in the browser"},
		}},
		{"Canvas and editor", []Item{
			{nil, "Open or close them, the results and the browser, from the agent's ⋯ menu, or " + m.Label(Palette) + " (Canvas: show/hide, Editor: show/hide)"},
			{nil, "The canvas opens by itself when the agent draws on it"},
		}},
		{"Agents", []Item{
			{[]string{"Enter"}, "Start a stopped agent, on its page"},
			{k(AddProject), "Add an agent"},
			{[]string{"Shift+Enter"}, "A new line in an agent's prompt"},
			{k(Settings), "The app's settings"},
			{k(Shortcuts), "This list"},
		}},
	}
}

// spelled is how the signs of a key are said, for a search.
var spelled = strings.NewReplacer("⌘", " cmd command ", "⇧", " shift ", "⌥", " option alt ", "⌃", " ctrl control ", "⌫", " backspace delete ",
	"←", " left arrow ", "→", " right arrow ", "↑", " up arrow ", "↓", " down arrow ", "–", " ", "+", " ")

// Search is the lines of a sheet with every word of q, each the start of one
// in the line's text, its group's title or its keys, which may be written
// ("⌘←") or said ("cmd+left"). A letter alone is a key if any line has it.
func Search(sheet []Group, q string) []Group {
	words := words(q)
	if len(words) == 0 {
		return sheet
	}
	var out []Group
	for _, loose := range []bool{false, true} {
		for _, g := range sheet {
			var items []Item
			for _, it := range g.Items {
				if it.has(g.Title, words, loose) {
					items = append(items, it)
				}
			}
			if len(items) > 0 {
				out = append(out, Group{g.Title, items})
			}
		}
		if len(out) > 0 {
			break
		}
	}
	return out
}

// words are those of a search: "cmd+left" is two, "⌘+" one, and so is "+".
func words(q string) []string {
	var out []string
	for _, f := range strings.Fields(strings.ToLower(q)) {
		for {
			i := strings.Index(f, "+")
			if i <= 0 || f[i-1] < 'a' || f[i-1] > 'z' {
				break
			}
			out, f = append(out, f[:i]), f[i+1:]
		}
		if f != "" {
			out = append(out, f)
		}
	}
	return out
}

func (it Item) has(group string, words []string, loose bool) bool {
	label := strings.ToLower(strings.Join(it.Keys, " "))
	said := strings.Fields(spelled.Replace(label))
	text := strings.FieldsFunc(strings.ToLower(group+" "+it.Text), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
	for _, w := range words {
		start := func(of string) bool { return strings.HasPrefix(of, w) }
		one := utf8.RuneCountInString(w) == 1
		switch {
		case one && unicode.IsLetter([]rune(w)[0]):
			if !slices.Contains(said, w) && !(loose && slices.ContainsFunc(text, start)) {
				return false
			}
		case strings.Contains(label, w) && !unicode.IsLetter([]rune(w)[0]): // signs and digits, as written
		case !slices.ContainsFunc(said, start) && !slices.ContainsFunc(text, start):
			return false
		}
	}
	return true
}
