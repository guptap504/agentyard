// Package wire is what the app and its browser engine tell each other: lines
// of JSON on the engine's stdin and stdout, and, for what the pages look like,
// messages between the two processes that hand over pictures without copying
// them (frame_*.go).
package wire

import "strings"

// Own begins the name of a folder with such a profile, in Chromium's own.
const Own = "own-"

// ProfileOK says that a profile has a name that the app makes.
func ProfileOK(name string) bool {
	return len(name) == 32 && strings.Trim(name, "0123456789abcdef") == ""
}

// Command is one from the app. Do says which; the fields are its own.
type Command struct {
	Do   string
	Page int `json:",omitempty"`

	// open: a new page. size: it's shown at another. Points, not pixels.
	URL   string  `json:",omitempty"` // load has it too
	W     int     `json:",omitempty"`
	H     int     `json:",omitempty"`
	Scale float64 `json:",omitempty"` // pixels in a point
	Hz    int     `json:",omitempty"` // tick
	// open: Own names whose page it is, if not the user's: it shares cookies
	// and sign-ins with that one's others alone, until the engine ends, and
	// reaches everything, this computer too, through Proxy
	// (name:secret@host:port).
	// Profile, of a page of the user's, is where its cookies and sign-ins are
	// kept if not with the others': a name that the app made (ProfileOK).
	Own     string `json:",omitempty"`
	Profile string `json:",omitempty"`
	Proxy   string `json:",omitempty"`

	// move, click, wheel, leave
	X      int     `json:",omitempty"`
	Y      int     `json:",omitempty"`
	DX     int     `json:",omitempty"`
	DY     int     `json:",omitempty"`
	Mods   uint32  `json:",omitempty"` // CEF's flags; key has them too
	Button int     `json:",omitempty"` // 0 left, 1 middle, 2 right
	Clicks int     `json:",omitempty"`
	Zoom   float64 `json:",omitempty"` // zoom: 1 is as made. pinch: by how much since the last

	// key: Char and Plain are what it types, with and without modifiers.
	// Windows says a key as VK and, in Native, its scan code (0xe0.. for an extended one),
	// and the text it types comes after it, a UTF-16 unit at a time (type).
	Native int    `json:",omitempty"`
	VK     int    `json:",omitempty"`
	Char   uint16 `json:",omitempty"`
	Plain  uint16 `json:",omitempty"`
	Typed  bool   `json:",omitempty"` // it types text, not only presses
	// Commands are what the system has the key do in a text ("moveWordLeft").
	Commands []string `json:",omitempty"`

	// compose (Text so far, Start and Len the selection in it), commit,
	// find, answer (Text and Secret), edit (Text is the command), file (Text
	// is a dropped one's), tool (Text is a call of the DevTools protocol,
	// {"method":…,"params":…}, answered with ID; only of a page with Own)
	Text   string   `json:",omitempty"`
	HTML   string   `json:",omitempty"`
	PNG    []byte   `json:",omitempty"`
	Secret string   `json:",omitempty"`
	Start  int      `json:",omitempty"`
	Len    int      `json:",omitempty"`
	ID     int      `json:",omitempty"` // of what's answered, cancelled or done with
	Files  []string `json:",omitempty"`

	// On: a button or key is down, a page is shown or has the keyboard, an
	// answer is yes, the look is dark, fingers pinch. Back: find and reload the other way.
	On   bool `json:",omitempty"`
	Back bool `json:",omitempty"`
}

// The commands.
const (
	Open     = "open"
	Close    = "close"
	Size     = "size"
	Show     = "show"
	Tick     = "tick" // the screen refreshes now, and Hz times a second
	Focus    = "focus"
	Move     = "move"
	Leave    = "leave"
	Click    = "click"
	Lost     = "lost" // another window took the mouse while a button was down
	Wheel    = "wheel"
	Pinch    = "pinch"
	Magnify  = "magnify" // a double tap with two fingers
	Key      = "key"
	Type     = "type"
	Compose  = "compose"
	Commit   = "commit"
	Edit     = "edit"
	Load     = "load"
	Go       = "go" // back or forward
	Reload   = "reload"
	Stop     = "stop"
	Find     = "find"
	Zoom     = "zoom"
	DevTools = "devtools"
	Answer   = "answer"
	Cancel   = "cancel" // a download
	Dark     = "dark"
	Drag     = "drag" // files over the page: Text enter, over, leave, drop
	Tool     = "tool"
	Clip     = "clip"   // Linux: what the user's clipboard has (Text, HTML, PNG), before a paste
	Done     = "done"   // Linux: the picture ID isn't shown any more
	Allow    = "allow"  // the ad blocker is to leave alone the sites Files, and no others
	Memory   = "memory" // Linux: the app can't show pictures of the GPU's
	Quit     = "quit"
)

// Event is one from the engine.
type Event struct {
	Ev   string
	Page int `json:",omitempty"`

	State *State `json:",omitempty"`

	ID   int    `json:",omitempty"` // of a question or a download
	New  int    `json:",omitempty"` // popup: the page it made, 0 if none
	URL  string `json:",omitempty"`
	Text string `json:",omitempty"`
	PNG  []byte `json:",omitempty"`

	// ask
	Kind, From, First string `json:",omitempty"`

	// found
	Active int  `json:",omitempty"`
	Count  int  `json:",omitempty"`
	Done   bool `json:",omitempty"`

	// pick: files to upload. popup: Behind.
	Multiple bool `json:",omitempty"`
	Folder   bool `json:",omitempty"`
	Behind   bool `json:",omitempty"`

	Click    *Clicked  `json:",omitempty"`
	Download *Download `json:",omitempty"`

	Clip *Clipping `json:",omitempty"` // copied

	Cursor int   `json:",omitempty"` // CEF's cef_cursor_type_t
	Boxes  []Box `json:",omitempty"` // composed: where each character is
}

// The events.
const (
	Ready      = "ready" // Text is Chromium's version
	Failed     = "failed"
	Changed    = "state"
	Icon       = "icon"
	Hover      = "hover"
	Tip        = "tip"
	Pointer    = "pointer"
	Found      = "found"
	Popup      = "popup"
	Gone       = "gone"
	Closed     = "closed"
	Asks       = "ask"
	Pick       = "pick"
	Menu       = "menu"
	Downloaded = "download"
	Composed   = "composed"
	Edge       = "edge"    // nothing scrolls on to the side the wheel turned to
	Zoomed     = "zoomed"  // Ctrl and the wheel, by Count steps, which the page has no use for
	Copied     = "copied"  // Linux: a page put something in the clipboard, which the user's doesn't have
	Allowed    = "allowed" // it does, or Text is why not
	Told       = "told"    // what tool gave: Text is its result, or with Kind "error" that
)

// Console is a call that the engine answers itself: what the console of the
// page has, as {"Lines", "Lost", "Wrong"}.
const Console = "agentyard.console"

// MaxTold is how large a call's result may be, in bytes; a larger one is an
// error. As JSON in a line of JSON it's up to twice as long.
const MaxTold = 24 << 20

// State is what a page is at.
type State struct {
	URL, Title      string
	Loading         bool
	Back, Forward   bool
	Audible, Edited bool
	InText          bool
	Error           string
	Secure          bool
}

// Clicked is what a right click was on.
type Clicked struct {
	Link, Image, Selection                                string
	Editable, CanUndo, CanRedo, CanCut, CanCopy, CanPaste bool
}

// Download is how one goes.
type Download struct {
	ID         int
	Name, Path string
	Got, All   int64
	Done       bool
	Err        string
}

// Clipping is what a clipboard has.
type Clipping struct {
	Text, HTML string `json:",omitempty"`
	PNG        []byte `json:",omitempty"`
}

// Box is a rectangle in points.
type Box struct{ X, Y, W, H int }
