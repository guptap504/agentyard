package browser

import (
	"fmt"
	"slices"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/icon"
	"github.com/guptap504/agentyard/desktop/ui/kit"
	"github.com/guptap504/agentyard/internal/disk"
)

// download is a file on its way to the user's Downloads folder, or there.
type download struct {
	x    *page
	n    int // a key: each page counts its own
	at   *ui.Signal[app.Download]
	stop func()
	off  bool // the user stopped it
}

// maxDownloads is how many ended ones the list keeps.
const maxDownloads = 50

func ended(d app.Download) bool { return d.Done || d.Err != "" }

func (d *download) set(now app.Download) {
	d.stop = now.Cancel
	now.Cancel = nil
	now.Name, now.Err = cut(kit.Visible(now.Name), 200), cut(kit.Calm(now.Err), 300)
	d.at.Set(now)
}

// download takes how a page's download goes.
func (b *browser) download(x *page, now app.Download) {
	if x.refused[now.ID] {
		return
	}
	all := b.downs.Peek()
	i := slices.IndexFunc(all, func(d *download) bool { return d.x == x && d.at.Peek().ID == now.ID })
	if i < 0 && x.own() && (x.visit != nil || x.t == nil || x.t != b.on) { // it's nothing the user did
		if x.refused == nil {
			x.refused = map[int]bool{}
		}
		if x.refused[now.ID] = true; x.visit != nil {
			x.visit.note(fmt.Sprintf("The page started to download %q, which was stopped: get files with a tool of your machine's.", cut(kit.Visible(now.Name), 200)))
		}
		if !ended(now) && now.Cancel != nil {
			now.Cancel()
		}
		return
	}
	if i < 0 {
		b.ids++
		d := &download{x: x, n: b.ids, at: ui.NewSignalFunc(app.Download{}, same)}
		d.set(now)
		if !ended(now) {
			x.loads++
		}
		all = append([]*download{d}, all...)
		if done := slices.DeleteFunc(slices.Clone(all), func(d *download) bool { return !ended(d.at.Peek()) }); len(done) > maxDownloads {
			drop := done[len(done)-1]
			all = slices.DeleteFunc(all, func(d *download) bool { return d == drop })
		}
		b.downs.Set(all)
		if t := x.t; t != nil && t.from != nil && x.fresh { // the tab was only opened for the file
			b.a.Post(func() {
				if x.t == t {
					t.s.close(t)
					t.s.closed = slices.DeleteFunc(t.s.closed, func(c closedTab) bool { return c.at.URL == t.at.Peek().URL })
				}
			})
		}
		b.tidy()
		return
	}
	d := all[i]
	if ended(d.at.Peek()) {
		return
	}
	d.set(now)
	if ended(now) {
		b.downloaded(x, d)
	}
}

// downloaded lets a page go that was kept for its downloads, and tells the
// user if no browser is on screen that would.
func (b *browser) downloaded(x *page, d *download) {
	x.loads--
	at := d.at.Peek()
	if b.onScreen() == nil && at.Done {
		t := ui.Toast{ID: "download", Type: "success", Title: "Downloaded " + at.Name}
		if at.Path != "" {
			t.Action, t.OnAction = "Show", func() { b.reveal(at.Path) }
		}
		b.a.Toast(t)
	} else if b.onScreen() == nil && at.Err != "" && !d.off {
		b.a.Toast(ui.Toast{ID: "download", Type: "error", Title: at.Name + " wasn't downloaded", Description: at.Err})
	}
	if x.t == nil && x.loads == 0 && !x.over {
		b.pages = slices.DeleteFunc(b.pages, func(y *page) bool { return y == x })
		b.let(x)
	}
	b.tidy()
}

// lost ends the downloads of a page that's gone.
func (b *browser) lost(x *page) {
	b.pages = slices.DeleteFunc(b.pages, func(y *page) bool { return y == x })
	x.over = true
	for _, d := range b.downs.Peek() {
		if at := d.at.Peek(); d.x == x && !ended(at) {
			at.Err = "the browser stopped"
			d.set(at)
			x.loads--
		}
	}
}

func same(x, y app.Download) bool {
	return x.ID == y.ID && x.Name == y.Name && x.Path == y.Path && x.Got == y.Got && x.All == y.All && x.Done == y.Done && x.Err == y.Err
}

func (b *browser) reveal(path string) {
	b.a.Act("Showing the file", func() error { return b.a.Sys.Reveal(path) })
}

// running are the downloads under way. It follows them.
func (b *browser) running() (n int) {
	for _, d := range b.downs.Get() {
		if !ended(d.at.Get()) {
			n++
		}
	}
	return n
}

// list is the downloads' popup.
func (b *browser) list() {
	ui.Row().Style(kit.Row, kit.Wide, s.Gap(8)).Children(func() {
		ui.Text("Downloads").Style(kit.Grow, s.FontSize(12), s.FontWeight(s.Medium))
		ui.Show(func() bool { return len(b.downs.Get()) > b.running() }, func() {
			kit.Button(kit.Ghost, kit.XS, nil, "Clear the list", func() {
				b.downs.Set(slices.DeleteFunc(slices.Clone(b.downs.Peek()), func(d *download) bool { return ended(d.at.Peek()) }))
			}).Tooltip("The files stay in your Downloads folder")
		})
	})
	ui.Show(func() bool { return len(b.downs.Get()) == 0 }, func() {
		ui.Text("Nothing was downloaded since agentyard started. Files go to your Downloads folder.").Style(kit.Wide, kit.Small)
	})
	ui.ScrollView().Style(kit.Wide, s.MaxHeight(340), s.Shrink(1)).Children(func() {
		ui.For(b.downs.Get, func(d *download) int { return d.n }, func(d *download) { b.line(d) })
	})
}

func (b *browser) line(d *download) {
	at := d.at.Get
	ui.Row().Role(ui.RoleGroup).Label(d.at.Peek().Name).Style(kit.Row, kit.Wide, s.Gap(8), s.Padding(6, 0)).Children(func() {
		ui.Icon(icon.File).Style(kit.I16, kit.Muted)
		ui.Column().Style(kit.Grow, s.Gap(4)).Children(func() {
			ui.Text(func() string { return at().Name }).Style(kit.One, s.FontSize(13)).TooltipTruncated()
			ui.Show(func() bool { return !ended(at()) }, func() {
				kit.Progress("Downloading", func() float64 {
					if x := at(); x.All > 0 {
						return min(1, float64(x.Got)/float64(x.All))
					}
					return -1
				})
			})
			ui.Text(func() string { return progress(at()) }).Style(s.FontSize(11), s.Dynamic(func() s.Attr {
				if at().Err != "" {
					return s.TextColor(kit.Red)
				}
				return kit.Muted
			}))
		})
		ui.DynamicOn(func() string {
			switch x := at(); {
			case !ended(x):
				return "stop"
			case x.Done && x.Path != "":
				return "show"
			}
			return ""
		}, func(what string) {
			switch what {
			case "stop":
				kit.IconButton(kit.SM, icon.X, "Stop downloading it", "", func() {
					if d.off = true; d.stop != nil {
						d.stop()
					}
				})
			case "show":
				kit.IconButton(kit.SM, icon.FolderOpen, "Show it in its folder", "", func() { b.reveal(d.at.Peek().Path) })
			}
		})
	})
}

// size keeps megabytes to a gigabyte: disk.Human's 0.1 GB says too little of
// a download.
func size(n int64) string {
	if n >= disk.GB/10 && n < disk.GB {
		return fmt.Sprintf("%d MB", n/(disk.GB/1000))
	}
	return disk.Human(n)
}

func progress(d app.Download) string {
	switch {
	case d.Err != "":
		return "Not downloaded: " + d.Err
	case d.Done:
		return size(max(d.Got, d.All))
	case d.All > 0:
		return size(d.Got) + " of " + size(d.All)
	}
	return size(d.Got) + " so far"
}
