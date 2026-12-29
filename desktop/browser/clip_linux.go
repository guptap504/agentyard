package browser

import (
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/transfer"

	"github.com/guptap504/agentyard/desktop/browser/wire"
)

// displays needs the app's main loop, which a test hasn't.
var displays = mygo.Screen.Displays

// starts is what the engine is told as it starts: the main screen's size, and
// whether the app's windows are on Wayland and drawn by a GPU.
func (e *engine) starts() (args, env []string) {
	e.clip.apart = wayland()
	if d := displays(); len(d) > 0 && d[0].Bounds.Width > 0 && d[0].Bounds.Height > 0 {
		args = append(args, "--screen", fmt.Sprintf("%dx%d", d[0].Bounds.Width, d[0].Bounds.Height))
	}
	if node, modifiers := layouts(); len(modifiers) > 0 {
		var all []string
		for _, m := range modifiers {
			all = append(all, strconv.FormatUint(m, 16))
		}
		args = append(args, "--gpu", node+":"+strings.Join(all, ","))
	}
	on := ""
	if e.clip.apart {
		on = os.Getenv("WAYLAND_DISPLAY")
	}
	return args, []string{"DISPLAY=" + os.Getenv("DISPLAY"), "WAYLAND_DISPLAY=" + on}
}

// clip is the user's clipboard where Chromium doesn't get at it: Wayland lets
// only the program with the keyboard, and that's the app.
type clip struct {
	apart   bool
	watched bool
	known   bool // the engine has what's in it
}

// large is how many bytes of a picture or a text the engine is given at most.
const large = 32 << 20

// gives has the engine have what the user copied, before the page may paste it.
func (p *page) gives() {
	x := &p.e.clip
	if !x.apart {
		return
	}
	if !x.watched {
		x.watched = true
		mygo.Clipboard.OnChanged(func() { x.known = false })
	}
	if x.known {
		return
	}
	x.known = true
	k := command(wire.Clip, p.id)
	for _, f := range mygo.Clipboard.Formats() {
		if f != transfer.Text && f != transfer.HTML && f != transfer.PNG {
			continue
		}
		b, err := mygo.Clipboard.ReadFormat(f)
		if err != nil || len(b) > large {
			continue
		}
		switch f {
		case transfer.Text:
			k.Text = string(b)
		case transfer.HTML:
			k.HTML = string(b)
		case transfer.PNG:
			k.PNG = b
		}
	}
	p.send(k)
}

// copied is what a page put in Chromium's clipboard.
func (p *page) copied(c *wire.Clipping) {
	if c == nil {
		return
	}
	var as []transfer.Representation
	if c.Text != "" {
		as = append(as, transfer.Bytes(transfer.Text, []byte(c.Text)))
	}
	if c.HTML != "" {
		as = append(as, transfer.Bytes(transfer.HTML, []byte(c.HTML)))
	}
	if len(c.PNG) > 0 {
		as = append(as, transfer.Bytes(transfer.PNG, c.PNG))
	}
	if len(as) == 0 {
		return
	}
	if err := mygo.Clipboard.Write(transfer.New(transfer.NewItem(as...))); err != nil {
		fmt.Fprintln(os.Stderr, "agentyard: what a page copied:", err)
	}
}
