package wire

import "slices"

// Browser tools: an agent uses web pages in its own browser, which is the
// agentyard app's browser pane on the user's computer. Its pages have cookies
// of their own, never the user's sign-ins.
const (
	MethodBrowserOpen = "browser_open"
	MethodBrowserRead = "browser_read"
	MethodBrowserAct  = "browser_act"
	MethodBrowserRun  = "browser_run"
)

// BrowserMethods are the browser tools.
var BrowserMethods = []string{MethodBrowserOpen, MethodBrowserRead, MethodBrowserAct, MethodBrowserRun}

// IsBrowser reports whether method is a browser tool.
func IsBrowser(method string) bool { return slices.Contains(BrowserMethods, method) }

// BrowseParams are the browser tools' arguments, each tool's own few.
type BrowseParams struct {
	// Tab is which of the agent's pages; 0 the one used last (browser_open:
	// a new one).
	Tab int `json:"tab,omitempty"`

	URL string `json:"url,omitempty"` // browser_open

	As   string `json:"as,omitempty"`   // browser_read: outline (default), text, picture or console
	From int    `json:"from,omitempty"` // of a long one, where to read on

	// browser_act: Do is what; On the number of what it's done to, as
	// browser_read gives it, or X and Y a place.
	Do     string   `json:"do,omitempty"`
	On     int      `json:"on,omitempty"`
	X      *float64 `json:"x,omitempty"`
	Y      *float64 `json:"y,omitempty"`
	Text   string   `json:"text,omitempty"`
	Accept bool     `json:"accept,omitempty"` // the page's questions get a yes
	Read   bool     `json:"read,omitempty"`   // answer with the outline too

	Script string `json:"script,omitempty"` // browser_run
}

// The things browser_act does.
const (
	BrowseClick       = "click"
	BrowseDoubleClick = "double_click"
	BrowseRightClick  = "right_click"
	BrowseHover       = "hover"
	BrowseFill        = "fill"
	BrowseType        = "type"
	BrowsePress       = "press"
	BrowseScroll      = "scroll"
	BrowseBack        = "back"
	BrowseForward     = "forward"
	BrowseReload      = "reload"
	BrowseWait        = "wait"
	BrowseClose       = "close"
)

// BrowseActs are all of them.
var BrowseActs = []string{BrowseClick, BrowseDoubleClick, BrowseRightClick, BrowseHover, BrowseFill, BrowseType, BrowsePress,
	BrowseScroll, BrowseBack, BrowseForward, BrowseReload, BrowseWait, BrowseClose}

// BrowseCall is one of an agent's calls, on its way to the app.
type BrowseCall struct {
	ID     string       `json:"id"`
	Agent  string       `json:"agent"` // as the one it's sent to calls it
	Method string       `json:"method"`
	Params BrowseParams `json:"params"`
	// Hosts are those the agent's sandbox may reach, which its pages may too;
	// with Any it has none, and there's no limit.
	Hosts []string `json:"hosts,omitempty"`
	Any   bool     `json:"any,omitempty"`
	// Proxy is what the pages go through, filled in by the daemon the app
	// talks to: name:secret@host:port.
	Proxy string `json:"proxy,omitempty"`
}

// BrowseAnswer is what came of one.
type BrowseAnswer struct {
	ID      string `json:"id,omitempty"`
	Text    string `json:"text,omitempty"`
	Picture []byte `json:"picture,omitempty"` // a JPEG
	Error   string `json:"error,omitempty"`
}
