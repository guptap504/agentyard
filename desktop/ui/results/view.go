package results

import (
	"bytes"
	"context"
	"errors"
	"image"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/egoist/mygo/ui/markdown"
	"github.com/guptap504/agentyard/desktop/core"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/code"
	"github.com/guptap504/agentyard/desktop/ui/icon"
	"github.com/guptap504/agentyard/desktop/ui/kit"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/results"
)

// Policy is a published page's: its own files, what it makes itself, and
// nothing of the network. Its scripts may do as they like in there; a chart
// library may need eval.
const Policy = "default-src 'none'; script-src 'self' 'unsafe-inline' 'unsafe-eval' blob:; style-src 'self' 'unsafe-inline'; font-src 'self' data:; img-src 'self' data: blob:; " +
	"media-src 'self' data: blob:; connect-src 'self' data: blob:; worker-src 'self' blob:; frame-src 'self' data: blob:; object-src 'none'; base-uri 'none'; form-action 'none'; webrtc 'block'"

// maxPixels bounds a picture: 4 bytes each are held while it shows.
const maxPixels = 60_000_000

// place is a version of a result, on screen.
type place struct {
	id string
	n  int
}

// shows is the name of the file that shows.
func shows(v results.Version) string {
	if v.Main < 0 || v.Main >= len(v.Files) {
		return ""
	}
	return v.Files[v.Main].Name
}

// main is the result chosen.
func (f *feature) main(x *shelf) {
	at := func() (p place) {
		if r, ok := f.chosen(x); ok {
			if v, ok := r.Version(x.version.Get()); ok {
				p = place{r.ID, v.N}
			} else {
				p = place{r.ID, r.Last().N} // it was too old to keep
			}
		}
		return p
	}
	ui.DynamicOn(at, func(p place) {
		r := ui.Untrack(func() core.Result { r, _ := f.chosen(x); return r })
		v, ok := r.Version(p.n)
		if p.id == "" || !ok {
			kit.Empty("", "Choose a result", "")
			return
		}
		ui.Column().Style(kit.Fill).Children(func() {
			f.bar(x, r, v)
			ui.Column().Role(ui.RoleGroup).Label("The result").Style(kit.Wide, s.Grow(1), s.MinHeight(0)).Children(func() { f.body(r, v) })
			f.reply(x, r, v)
		})
	})
}

// bar is its title, which version it is, and what can be done with it.
func (f *feature) bar(x *shelf, r core.Result, v results.Version) {
	a := f.a
	ui.Row().Style(kit.Wide, s.NoShrink(true), s.Align(s.Center), s.Gap(8), s.Padding(8, 12), s.BorderWidth(0, 0, 1, 0), s.BorderColor(kit.Hairline)).Children(func() {
		ui.Column().Style(kit.Grow, s.Gap(2)).Children(func() {
			ui.Text(func() string { r, _ := f.chosen(x); return kit.Calm(r.Title) }).Role(ui.RoleHeading).Style(kit.One, s.FontSize(14), s.FontWeight(s.Semibold)).TooltipTruncated().Selectable()
			about := []string{kit.FullTime(v.At)}
			if v.Note != "" {
				about = append(about, kit.Calm(v.Note))
			}
			ui.Text(strings.Join(about, " · ")).Style(kit.Small, kit.One).TooltipTruncated().Selectable()
		})
		if len(r.Versions) > 1 {
			which := kit.Bind(func() string { return strconv.Itoa(v.N) }, func(to string) {
				n, _ := strconv.Atoi(to)
				if n == r.Last().N {
					n = 0
				}
				x.version.Set(n)
			})
			kit.Select(which, "Version", func() []kit.Option {
				var out []kit.Option
				for _, v := range slices.Backward(r.Versions) {
					label := "Version " + strconv.Itoa(v.N)
					if v.N == r.Last().N {
						label += " (newest)"
					}
					out = append(out, kit.Option{Value: strconv.Itoa(v.N), Label: label})
				}
				return out
			}).Style(s.Width(160), s.Shrink(1), s.MinWidth(72), s.Height(28), s.FontSize(12))
		}
		ui.Row().Style(kit.Row, s.NoShrink(true), s.Gap(4)).Children(func() {
			if x.agent == "" {
				ui.Show(func() bool { return a.Agent(r.Agent) != nil }, func() {
					kit.IconButton(kit.SM, icon.Agent, "Go to "+r.Agent, "", func() { a.ShowAgent(r.Agent) })
				})
			}
			kit.IconButton(kit.SM, icon.Download, "Save a copy", "", func() { f.save(r, v) })
			kit.IconButton(kit.SM, icon.Trash2, "Delete this result", "", func() { f.remove(r) })
		})
	})
}

func (f *feature) remove(r core.Result) {
	body := "agentyard's copy goes, for good. What " + r.Agent + " has in its own folder stays."
	if len(r.Versions) > 1 {
		body = "All " + strconv.Itoa(len(r.Versions)) + " versions of agentyard's copy go, for good. What " + r.Agent + " has in its own folder stays."
	}
	f.a.Confirm(app.Confirm{Title: "Delete “" + kit.Calm(r.Title) + "”?", Body: body, Action: "Delete", Danger: true, Run: func() {
		f.a.Act("Deleting the result", func() error { return f.a.Core.DeleteResult(r.ID) }, f.list.Reload)
	}})
}

// reply is where the user says what to change.
func (f *feature) reply(x *shelf, r core.Result, v results.Version) {
	a := f.a
	bar := ui.Column().Style(kit.Wide, s.NoShrink(true), s.Padding(8, 12), s.Gap(8), s.BorderWidth(1, 0, 0, 0), s.BorderColor(kit.Hairline))
	kit.Foot(bar, func() bool { return f.onScreen(x) })
	bar.Children(func() {
		ui.Show(func() bool { return a.Agent(r.Agent) != nil }, func() {
			ui.Show(func() bool { return x.send.Err.Get() != "" }, func() { kit.ErrorBox(x.send.Err.Get) })
			ui.Row().Style(kit.Wide, s.Align(s.Center), s.Gap(8)).Children(func() {
				send := func() {
					text := strings.TrimSpace(x.ask.Peek())
					if text == "" || x.send.Busy.Peek() {
						return
					}
					x.send.Run(func() error { _, err := a.Core.AskOfResult(r.ID, v.N, text); return err }, func() {
						if x.ask.Peek() != "" && x.at.Peek() == r.ID {
							x.ask.Set("")
						}
						a.Toast(ui.Toast{ID: "result-asked", Type: "success", Title: "Sent to " + r.Agent, Description: "The new version shows here once it's published."})
					})
				}
				kit.TextField(x.ask, "Ask "+r.Agent+" to change it", "Ask "+r.Agent+" to change it…").OnSubmit(send).Style(kit.Grow, s.Height(32))
				kit.BusyButton(kit.Outline, kit.SM, icon.Send, "Send", x.send.Busy, send).Disabled(func() bool { return strings.TrimSpace(x.ask.Get()) == "" })
			})
		}, func() {
			ui.Text(r.Agent + " isn't here any more, so it can't change this.").Style(kit.Small)
		})
	})
}

// ---- what it shows

func (f *feature) body(r core.Result, v results.Version) {
	switch v.Kind {
	case results.Page:
		f.page(r, v)
	case results.PDF:
		if pdfs {
			f.page(r, v)
		} else {
			f.closed(r, v, "PDFs don't show here on this system")
		}
	case results.Markdown, results.Text, results.Table, results.Picture:
		file := app.NewLoad(f.a, func() ([]byte, error) { return f.a.Core.ResultFile(r.ID, v.N, v.Main) })
		f.a.Post(file.Reload)
		ui.DynamicOn(func() string {
			switch {
			case file.Ready.Get():
				return "ready"
			case file.Err.Get() != "":
				return "err " + file.Err.Get()
			}
			return ""
		}, func(at string) {
			switch {
			case at == "":
				ui.Column().Style(kit.Fill, s.Align(s.Center), s.Justify(s.Center)).Children(func() { kit.Spinner(20) })
			case at != "ready":
				kit.Empty("", "It couldn't be read", strings.TrimPrefix(at, "err "), func() {
					kit.Button(kit.Outline, kit.SM, icon.RefreshCw, "Try again", file.Reload)
				})
			default:
				f.show(r, v, file.Value.Peek())
			}
		})
	default:
		f.closed(r, v, "This kind of file doesn't show here")
	}
}

// closed is a result that can only be saved.
func (f *feature) closed(r core.Result, v results.Version, why string) {
	kit.Empty("", code.Name(path.Base(shows(v))), why+". Save a copy to open it in another app.", func() {
		kit.Button(kit.Outline, kit.SM, icon.Download, "Save a copy ("+progress.Size(v.Size())+")", func() { f.save(r, v) })
	})
}

func (f *feature) show(r core.Result, v results.Version, b []byte) {
	switch v.Kind {
	case results.Markdown:
		f.markdown(r, v, string(b))
	case results.Picture:
		pic, err := picture(b)
		if err != nil {
			f.closed(r, v, "The picture can't be shown: "+err.Error())
			return
		}
		kit.Scroll(func() {
			ui.Column().Style(kit.Wide, s.MinHeight(s.Fill), s.Align(s.Center), s.Justify(s.Center), s.Padding(16)).Children(func() {
				ui.Image(pic).Fit(ui.ScaleDown).Label(kit.Calm(r.Title)).Style(s.MaxWidth(s.Fill))
			})
		}).Label("The picture")
	case results.Table:
		if head, rows, ok := table(b, path.Ext(shows(v))); ok {
			f.table(head, rows)
			return
		}
		f.text(shows(v), string(b))
	default:
		f.text(shows(v), string(b))
	}
}

// picture decodes one, unless it's far too large.
func picture(b []byte) (*ui.Bitmap, error) {
	c, _, err := image.DecodeConfig(bytes.NewReader(b))
	if err != nil {
		return nil, errors.New("it isn't a PNG, JPEG or GIF")
	}
	if c.Width <= 0 || c.Height <= 0 || c.Width > maxPixels/c.Height {
		return nil, errors.New("it's " + strconv.Itoa(c.Width) + " by " + strconv.Itoa(c.Height) + ", too large to show")
	}
	return ui.DecodeBitmap(b)
}

func (f *feature) markdown(r core.Result, v results.Version, text string) {
	var page *markdown.ViewElement
	opt := f.a.Markdown(&markdown.Options{
		LinkColor: func(string) (s.Color, bool) { return kit.Sky, true },
		// Only its own pictures: one from the network would tell its writer
		// that this was read.
		LoadImage: func(_ context.Context, link string) (ui.ImageSource, error) {
			i, ok := beside(v, link)
			if !ok {
				return nil, errors.New("not one of its files")
			}
			b, err := f.a.Core.ResultFile(r.ID, v.N, i)
			if err != nil {
				return nil, err
			}
			return picture(b)
		},
		LinkMenu: func(m *ui.Menu, link string) {
			if _, ok := beside(v, link); !ok {
				f.a.LinkMenu(core.Link{Agent: r.Agent})(m, link)
			}
		},
		OnLink: func(link string) bool {
			if frag, ok := strings.CutPrefix(link, "#"); ok {
				page.ScrollToAnchor(frag)
			} else if i, ok := beside(v, link); ok {
				f.saveFile(v.Files[i].Name, func() ([]byte, error) { return f.a.Core.ResultFile(r.ID, v.N, i) })
			} else {
				return false
			}
			return true
		},
	}, core.Link{Agent: r.Agent})
	kit.Page(func() {
		ui.Row().Style(kit.Wide, s.Justify(s.Center), s.Padding(24)).Children(func() {
			page = markdown.View(func() string { return code.Text(text) }, opt)
			page.Style(kit.Grow, s.MaxWidth(760), s.FontSize(14))
		})
	}).Label("The text")
}

// beside is the file of v that a link in its main file means.
func beside(v results.Version, link string) (int, bool) {
	u, err := url.Parse(link)
	if err != nil || u.Scheme != "" || u.Host != "" || u.Path == "" {
		return 0, false
	}
	p := path.Join("/", path.Dir(shows(v)), u.Path)
	if strings.HasPrefix(u.Path, "/") {
		p = path.Clean(u.Path)
	}
	i := slices.IndexFunc(v.Files, func(f results.File) bool { return "/"+f.Name == p })
	return i, i >= 0
}

func (f *feature) text(name, text string) {
	a := f.a
	_, lang := code.LanguageOf(name, text)
	b := editor.NewBuffer(text)
	b.SetLanguage(lang)
	st := code.Look(&editor.State{Buffer: b, ReadOnly: true, SoftWrap: true, Bindings: code.Bindings(a.Keys), Label: code.Name(name)}, a.Dark.Peek())
	st.Font = code.FontAt(a.TermSize.Peek())
	marks, _ := code.Marks(b.Snapshot())
	st.SetReplacements(marks)
	editor.View(st).Style(kit.Fill)
	ui.Watch(a.Dark.Get, func(on, _ bool) { code.Look(st, on); st.Refresh() })
	ui.Watch(a.TermSize.Get, func(n, _ float32) { st.Font = code.FontAt(n); st.Refresh() })
}

func (f *feature) table(head []string, rows [][]string) {
	type row struct {
		n     int
		cells []string
	}
	items := make([]row, len(rows))
	for i, r := range rows {
		items[i] = row{i, r}
	}
	cols := make([]ui.TableColumn, len(head))
	for i, h := range head {
		cols[i] = ui.TableColumn{Title: kit.Calm(h), ID: strconv.Itoa(i), Width: 160, MinWidth: 48}
		if numeric(rows, i) {
			cols[i].Align = s.End
		}
	}
	ui.Column().Style(kit.Fill).Children(func() {
		ui.Table(func() []row { return items }, func(r row) int { return r.n }, cols, func(r row, c int) {
			text := ""
			if c < len(r.cells) {
				text = kit.Calm(r.cells[c])
			}
			ui.Text(text).Style(kit.One, s.FontSize(13)).TooltipTruncated().Selectable()
		}).Label("The table").VirtualColumns().Style(s.Grow(1), s.MinHeight(0), kit.Wide)
		ui.Text(kit.Thousands(len(rows))+map[bool]string{true: " row", false: " rows"}[len(rows) == 1]).Style(kit.Small, kit.Wide, s.NoShrink(true), s.Padding(4, 12), s.BorderWidth(1, 0, 0, 0), s.BorderColor(kit.Hairline))
	})
}

// page is a web view with nothing but the version's own files.
func (f *feature) page(r core.Result, v results.Version) {
	again := ui.NewSignal(0)
	retry := func() {
		kit.Button(kit.Outline, kit.SM, icon.RefreshCw, "Open it again", func() { again.Set(again.Peek() + 1) })
	}
	ui.DynamicOn(again.Get, func(int) {
		gone := ui.NewSignal("")
		var asking atomic.Bool
		web, err := f.a.NewWeb(app.WebOptions{
			Files: files{f.a.Core, r.ID, v}, Page: shows(v), Policy: Policy, Background: "#ffffff", Within: true, Handle: http.NotFoundHandler(),
			OnLink: func(link string) { f.a.PageLink(r.Agent, link, &asking) },
			OnGone: func(why string) { f.a.Post(func() { gone.Set(why) }) },
		})
		switch {
		case errors.Is(err, app.ErrNoWebView):
			f.closed(r, v, "Showing a page needs the system's web view, which this computer doesn't have")
			return
		case err != nil:
			kit.Empty("", "The page didn't open", err.Error(), retry)
			return
		}
		ui.OnCleanup(web.Close)
		ui.DynamicOn(gone.Get, func(why string) {
			if why != "" {
				kit.Empty("", "The page stopped", why, retry)
				return
			}
			web.View()
		})
	})
}
