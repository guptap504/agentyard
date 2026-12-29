//go:build darwin || windows || linux

package browser

import (
	"encoding/json"
	"errors"
	"sync"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/browser/wire"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/kit"
)

// page is an app.Page. Everything of it is the main thread's.
type page struct {
	e      *engine
	id     int
	o      app.PageOptions
	on     *process
	view   *view
	el     ui.Element
	state  app.PageState
	find   string
	closed bool
	lost   bool // its process or the engine ended
	asked  int  // calls (Call) so far
	calls  map[int]func([]byte, error)
}

func (p *page) send(k wire.Command) {
	if !p.closed && !p.lost {
		k.Page = p.id
		p.on.send(k)
	}
}

// shape is a command with the page's size.
func (p *page) shape(do string) wire.Command {
	k := command(do, p.id)
	k.W, k.H, k.Scale = p.view.w, p.view.h, p.view.scale
	return k
}

func (p *page) View() {
	p.el = p.view.element().Style(s.Grow(1), kit.Wide, s.MinHeight(0)).Label("Web page")
	ui.OnCleanup(func() { p.el = ui.Element{} })
}

func (p *page) Focus() {
	if p.el != (ui.Element{}) {
		p.el.Focus()
	}
	p.view.focus()
}

func (p *page) Slide(by int) {
	if !p.closed {
		p.view.slide(by)
	}
}

func (p *page) Load(url string) {
	k := command(wire.Load, p.id)
	k.URL = url
	p.send(k)
}

func (p *page) Back() {
	k := command(wire.Go, p.id)
	k.Back = true
	p.send(k)
}

func (p *page) Forward() { p.send(command(wire.Go, p.id)) }
func (p *page) Stop()    { p.send(command(wire.Stop, p.id)) }

func (p *page) Reload(ignoreCache bool) {
	k := command(wire.Reload, p.id)
	k.On = ignoreCache
	p.send(k)
}

func (p *page) Edit(what app.PageEdit) {
	if what == app.Paste || what == app.PastePlain {
		p.gives()
	}
	k := command(wire.Edit, p.id)
	k.Text = string(what)
	p.send(k)
}

func (p *page) Find(text string, back bool) {
	p.find = text
	k := command(wire.Find, p.id)
	k.Text, k.Back = text, back
	p.send(k)
}

func (p *page) Zoom(factor float64) {
	k := command(wire.Zoom, p.id)
	k.Zoom = factor
	p.send(k)
}

func (p *page) DevTools() { p.send(command(wire.DevTools, p.id)) }

func (p *page) Call(method string, params []byte, done func([]byte, error)) {
	if p.closed || p.lost {
		p.e.o.Post(func() { done(nil, errGone) })
		return
	}
	p.asked++
	if p.calls == nil {
		p.calls = map[int]func([]byte, error){}
	}
	p.calls[p.asked] = done
	b, _ := json.Marshal(struct {
		Method string          `json:"method"`
		Params json.RawMessage `json:"params,omitempty"`
	}{method, params})
	k := command(wire.Tool, p.id)
	k.ID, k.Text = p.asked, string(b)
	p.send(k)
}

var errGone = errors.New("the page was closed, or its process ended")

// told ends a call.
func (p *page) told(ev wire.Event) {
	done := p.calls[ev.ID]
	if done == nil {
		return
	}
	delete(p.calls, ev.ID)
	if ev.Kind != "error" {
		done([]byte(ev.Text), nil)
		return
	}
	var why struct{ Message string }
	if json.Unmarshal([]byte(ev.Text), &why) != nil || why.Message == "" {
		why.Message = "the page refused"
	}
	done(nil, errors.New(why.Message))
}

// silent fails the calls that nothing answers any more.
func (p *page) silent() {
	calls := p.calls
	p.calls = nil
	for _, done := range calls {
		p.e.o.Post(func() { done(nil, errGone) })
	}
}

func (p *page) Awake(on bool) {
	if p.view.awake != on && !p.closed {
		p.view.awake = on
		p.view.look()
	}
}

func (p *page) Close() {
	if p.closed {
		return
	}
	p.send(command(wire.Close, p.id))
	p.closed = true
	p.silent()
	p.view.close()
	p.e.closed(p)
}

// gone is when what showed the page ended.
func (p *page) gone(why string) {
	if p.closed || p.lost {
		return
	}
	p.lost = true
	p.silent()
	p.view.blank()
	if p.o.OnGone != nil {
		p.o.OnGone(why)
	}
}

func (p *page) hear(ev wire.Event) {
	o := p.o
	switch ev.Ev {
	case wire.Changed:
		p.state = app.PageState(*ev.State)
		if o.OnState != nil {
			o.OnState(p.state)
		}
	case wire.Icon:
		if o.OnIcon != nil {
			o.OnIcon(ev.PNG)
		}
	case wire.Hover:
		if o.OnHover != nil {
			o.OnHover(ev.URL)
		}
	case wire.Tip:
		p.view.tip(ev.Text)
	case wire.Pointer:
		p.view.pointer(ev.Cursor)
	case wire.Composed:
		p.view.boxes = ev.Boxes
	case wire.Copied:
		p.copied(ev.Clip)
	case wire.Edge:
		p.view.edge()
	case wire.Found:
		if o.OnFind != nil && p.find != "" {
			o.OnFind(app.TermFind{Query: p.find, Active: ev.Active, Count: ev.Count, Searching: !ev.Done})
		}
	case wire.Zoomed:
		if o.OnZoom != nil {
			o.OnZoom(ev.Count)
		}
	case wire.Popup:
		p.popup(ev)
	case wire.Gone:
		p.gone(ev.Text)
	case wire.Told:
		p.told(ev)
	case wire.Closed:
		if o.OnClose != nil {
			o.OnClose()
		}
	case wire.Downloaded:
		if o.OnDownload != nil {
			d := ev.Download
			o.OnDownload(app.Download{ID: d.ID, Name: d.Name, Path: d.Path, Got: d.Got, All: d.All, Done: d.Done, Err: d.Err, Cancel: func() {
				p.on.send(wire.Command{Do: wire.Cancel, ID: d.ID})
			}})
		}
	case wire.Asks:
		answer := p.answer(ev.ID)
		if o.Ask == nil {
			answer(ev.Kind == "alert", "", "", nil)
			return
		}
		o.Ask(app.PageQuestion{Kind: ev.Kind, From: ev.From, Text: ev.Text, First: ev.First}, func(ok bool, text, secret string) { answer(ok, text, secret, nil) })
	case wire.Pick:
		answer := p.answer(ev.ID)
		if o.Files == nil {
			answer(false, "", "", nil)
			return
		}
		o.Files(ev.Text, ev.Multiple, ev.Folder, func(paths []string) { answer(len(paths) > 0, "", "", paths) })
	case wire.Menu:
		if o.Menu != nil {
			p.view.menu(o.Menu(app.PageClick(*ev.Click)))
		}
	}
}

// answer is how a question of the page's is answered, once, from anywhere.
func (p *page) answer(id int) func(ok bool, text, secret string, files []string) {
	var once sync.Once
	return func(ok bool, text, secret string, files []string) {
		once.Do(func() {
			p.on.send(wire.Command{Do: wire.Answer, ID: id, On: ok, Text: text, Secret: secret, Files: files})
		})
	}
}

// popup is a page that this one opened. The engine made it already, unless
// it was only a click for a new tab (New is 0).
func (p *page) popup(ev wire.Event) {
	taken := false
	if p.o.OnOpen != nil {
		p.o.OnOpen(ev.URL, ev.Behind, func(o app.PageOptions) app.Page {
			taken = true
			o.URL = ev.URL
			if ev.New == 0 {
				x, err := p.e.NewPage(o)
				if err != nil {
					return nil
				}
				return x
			}
			return p.e.page(ev.New, o)
		})
	}
	if !taken && ev.New != 0 {
		p.on.send(command(wire.Close, ev.New))
	}
}

// native turns the app's menu into the system's.
func native(items []kit.MenuItem) []*mygo.MenuItem {
	var out []*mygo.MenuItem
	for _, it := range items {
		if it.Text == "" {
			out = append(out, mygo.Separator())
			continue
		}
		x := &mygo.MenuItem{Label: it.Text, Disabled: it.Disabled, Submenu: native(it.Items)}
		if it.Checked {
			x.Type, x.Checked = mygo.MenuItemCheckbox, true
		}
		if run := it.Run; run != nil {
			x.Click = func(*mygo.MenuItem, *mygo.Window) { run() }
		}
		out = append(out, x)
	}
	return out
}
