package browser

import (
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
	k.W, k.H, k.Scale, k.Hz = p.view.w, p.view.h, p.view.scale, p.view.hz
	return k
}

func (p *page) View() {
	p.el = ui.NativeView(p.view).Style(s.Grow(1), kit.Wide, s.MinHeight(0)).Label("Web page")
	ui.OnCleanup(func() { p.el = ui.Element{} })
}

func (p *page) Focus() {
	if p.el != (ui.Element{}) {
		p.el.Focus()
	}
	p.view.focus()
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

func (p *page) Close() {
	if p.closed {
		return
	}
	p.send(command(wire.Close, p.id))
	p.closed = true
	p.view.close()
	p.e.closed(p)
}

// gone is when what showed the page ended.
func (p *page) gone(why string) {
	if p.closed || p.lost {
		return
	}
	p.lost = true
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
	case wire.Found:
		if o.OnFind != nil && p.find != "" {
			o.OnFind(app.TermFind{Query: p.find, Active: ev.Active, Count: ev.Count, Searching: !ev.Done})
		}
	case wire.Popup:
		p.popup(ev)
	case wire.Gone:
		p.gone(ev.Text)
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
