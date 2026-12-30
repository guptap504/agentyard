//go:build darwin || windows || linux

package browser

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"github.com/guptap504/agentyard/desktop/browser/wire"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/internal/browsercheck"
	"github.com/guptap504/agentyard/internal/crash"
	"github.com/guptap504/agentyard/internal/sys"
)

// New is the browser's engine, or nil on a computer that can't have it.
func New(o Options) app.Engine {
	return &engine{o: o, pages: map[int]*page{}}
}

// engine's fields are the main thread's.
type engine struct {
	o     Options
	pages map[int]*page
	last  int // the last page's number
	run   *process
	old   *process // the one before, while it ends
	idle  *time.Timer
	dark  bool
	ended bool
	clip  clip

	keep   []string // the profiles that are somebody's, once the app said (KeepProfiles)
	keeps  bool
	sweeps chan struct{} // the last sweep; closed once it's done

	asked int           // the number of the last change to what the ad blocker allows
	told  []func(error) // who waits for it
}

func (e *engine) Ready() error {
	if _, ok := e.o.Framework(); !ok {
		return app.ErrNoEngine
	}
	return nil
}

func (e *engine) Install(ctx context.Context, say func(string)) error { return e.o.Install(ctx, say) }

func (e *engine) NewPage(o app.PageOptions) (app.Page, error) {
	if e.ended {
		return nil, errors.New("agentyard is quitting")
	}
	if o.Profile != "" && !wire.ProfileOK(o.Profile) {
		return nil, errors.New("there's no such profile")
	}
	if o.Dark != e.dark {
		e.SetDark(o.Dark)
	}
	if err := e.start(); err != nil {
		return nil, err
	}
	e.last++
	p := e.page(e.last, o)
	k := p.shape(wire.Open)
	k.URL, k.Own, k.Proxy, k.Profile = o.URL, o.Own, o.Proxy, o.Profile
	e.run.send(k)
	return p, nil
}

func (e *engine) page(id int, o app.PageOptions) *page {
	p := &page{e: e, id: id, o: o, on: e.run}
	p.state.URL = o.URL
	p.view = newView(p)
	p.view.bare(e.dark)
	e.pages[id] = p
	return p
}

// SetDark tells pages, those open too, which look the user prefers.
func (e *engine) SetDark(dark bool) {
	e.dark = dark
	for _, p := range e.pages {
		p.view.bare(dark)
	}
	if e.run != nil {
		e.run.send(wire.Command{Do: wire.Dark, On: dark})
	}
}

func (e *engine) Restart() {
	if e.idle != nil {
		e.idle.Stop()
		e.idle = nil
	}
	if e.run != nil {
		e.stop()
	}
}

func (e *engine) AllowAds(sites []string, done func(error)) {
	if e.run == nil || !e.run.ads {
		done(nil)
		return
	}
	e.asked++
	e.told = append(e.told, done)
	e.run.send(wire.Command{Do: wire.Allow, ID: e.asked, Files: sites})
}

// KeepProfiles says which profiles are still somebody's. The others are
// deleted, now or as soon as Chromium has ended, which has them open.
func (e *engine) KeepProfiles(names []string) {
	e.keep, e.keeps = slices.Clone(names), true
	e.sweep()
}

// sweep deletes the profiles that are nobody's, off the main thread. A name is
// never used again, so an engine that starts meanwhile has none of them.
func (e *engine) sweep() {
	if !e.keeps || e.run != nil || e.old != nil || e.o.Data == "" {
		return
	}
	dir, keep, before, done := filepath.Join(e.o.Data, "profile"), e.keep, e.sweeps, make(chan struct{})
	e.sweeps = done
	crash.Go(func() {
		defer close(done)
		if before != nil {
			<-before
		}
		list, _ := os.ReadDir(dir)
		for _, x := range list {
			if name, ok := strings.CutPrefix(x.Name(), wire.Own); ok && x.IsDir() && wire.ProfileOK(name) && !slices.Contains(keep, name) {
				_ = os.RemoveAll(filepath.Join(dir, x.Name())) // what can't be now goes the next time
			}
		}
	})
}

// allowed is that the ad blocker did as it was told.
func (e *engine) allowed(id int, why string) {
	if id != e.asked {
		return // it answers the last
	}
	told := e.told
	e.told = nil
	var err error
	if why != "" {
		err = errors.New(why)
	}
	for _, done := range told {
		done(err)
	}
}

// Close ends the engine as the app quits.
func (e *engine) Close() {
	e.ended = true
	for _, p := range e.pages {
		p.Close()
	}
	if e.run != nil {
		e.stop()
	}
	if e.old != nil {
		select {
		case <-e.old.done: // so that what the pages kept is on the disk
			e.old = nil
		case <-time.After(2 * time.Second):
		}
	}
	if e.sweep(); e.sweeps != nil {
		select {
		case <-e.sweeps:
		case <-time.After(2 * time.Second): // the rest goes as the app starts
		}
	}
}

// closed is when a page was closed.
func (e *engine) closed(p *page) {
	delete(e.pages, p.id)
	if len(e.pages) > 0 || e.run == nil || e.idle != nil || e.ended {
		return
	}
	e.idle = crash.AfterFunc(linger, func() {
		e.o.Post(func() {
			if e.idle = nil; len(e.pages) == 0 && e.run != nil {
				e.stop()
			}
		})
	})
}

func (e *engine) stop() {
	r := e.run
	e.run, e.old = nil, r
	r.leaving = true
	r.send(wire.Command{Do: wire.Quit})
	crash.AfterFunc(leave, r.kill)
}

// start runs the engine unless it runs. It returns before it's up: what it's
// told waits.
func (e *engine) start() error {
	if e.idle != nil {
		e.idle.Stop()
		e.idle = nil
	}
	if e.run != nil {
		return nil
	}
	framework, ok := e.o.Framework()
	if !ok {
		return app.ErrNoEngine
	}
	program, err := e.o.Program()
	if err != nil {
		return err
	}
	r := &process{e: e, more: make(chan struct{}, 1), came: make(chan painted, 8), done: make(chan struct{})}
	before := e.old
	args, env := e.starts()
	if e.dark {
		args = append(args, "--dark")
	}
	ads, sites := "", []string(nil)
	if e.o.Ads != nil {
		ads, sites = e.o.Ads()
	}
	e.run = r
	if ads != "" { // before any page
		r.ads = true
		args = append(args, "--ads", ads)
		e.asked++
		r.send(wire.Command{Do: wire.Allow, ID: e.asked, Files: sites})
	}
	r.send(wire.Command{Do: wire.Dark, On: e.dark})
	crash.Go(func() {
		defer close(r.done)
		if before != nil { // two can't have one profile
			<-before.done
		}
		why := r.life(program, framework, e.o.Data, args, env)
		e.o.Post(func() { e.over(r, why) })
	})
	return nil
}

// over is when an engine ended.
func (e *engine) over(r *process, why error) {
	if e.old == r {
		e.old = nil
	}
	if e.run == r {
		e.run = nil
		e.allowed(e.asked, "the browser stopped")
	}
	text := "The browser stopped."
	if why != nil {
		text = "The browser stopped: " + why.Error()
	}
	for _, p := range e.pages {
		if p.on == r {
			p.gone(text)
		}
	}
	e.sweep()
}

// process is an engine that runs.
type process struct {
	e       *engine
	leaving bool // main thread
	ads     bool // it has an ad blocker

	mu    sync.Mutex
	queue []wire.Command
	more  chan struct{} // holds one: there's something in queue
	cmd   *exec.Cmd
	dead  bool

	came chan painted // for the main thread
	done chan struct{}
}

// send never blocks: an engine that hangs mustn't hold the window.
func (r *process) send(k wire.Command) {
	r.mu.Lock()
	if r.dead {
		r.mu.Unlock()
		return
	}
	// Of moves in a row only the last matters.
	if n := len(r.queue); n > 0 && k.Do == wire.Move && r.queue[n-1].Do == wire.Move && r.queue[n-1].Page == k.Page {
		r.queue[n-1] = k
	} else {
		r.queue = append(r.queue, k)
	}
	r.mu.Unlock()
	select {
	case r.more <- struct{}{}:
	default:
	}
}

func (r *process) kill() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.cmd != nil && !r.dead {
		_ = r.cmd.Process.Kill()
	}
}

// kept is what the engine gets of the app's environment, on any system: nothing
// it has no use for, as keys the app was started with.
var kept = []string{"HOME", "USER", "LOGNAME", "TMPDIR", "PATH", "LANG", "LC_ALL", "LC_CTYPE", "TZ", "__CF_USER_TEXT_ENCODING",
	"SYSTEMROOT", "SYSTEMDRIVE", "WINDIR", "COMSPEC", "USERPROFILE", "USERNAME", "HOMEDRIVE", "HOMEPATH", "APPDATA", "LOCALAPPDATA", "PROGRAMDATA",
	"PROGRAMFILES", "PROGRAMFILES(X86)", "COMMONPROGRAMFILES", "TEMP", "TMP", "NUMBER_OF_PROCESSORS", "PROCESSOR_ARCHITECTURE",
	"LANGUAGE", "LC_MESSAGES", "XDG_RUNTIME_DIR", "XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_DATA_DIRS", "XDG_CURRENT_DESKTOP", "XDG_SESSION_TYPE", "XAUTHORITY", "DBUS_SESSION_BUS_ADDRESS",
	"PULSE_SERVER", "FONTCONFIG_FILE", "FONTCONFIG_PATH", "LD_LIBRARY_PATH", "XCURSOR_THEME", "XCURSOR_SIZE",
	"DRI_PRIME", "LIBGL_ALWAYS_SOFTWARE", "MESA_LOADER_DRIVER_OVERRIDE", "__EGL_VENDOR_LIBRARY_FILENAMES", "__GLX_VENDOR_LIBRARY_NAME", "__NV_PRIME_RENDER_OFFLOAD"}

func environment() []string {
	var out []string
	for _, n := range kept {
		if v, ok := os.LookupEnv(n); ok {
			out = append(out, n+"="+v)
		}
	}
	return out
}

// life runs the program until it ends.
func (r *process) life(program, framework, data string, more, env []string) error {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	name := "dev.agentyard.browser." + hex.EncodeToString(b) // only the two of them know it
	defer func() {
		r.mu.Lock()
		r.dead, r.queue = true, nil
		r.mu.Unlock()
	}()
	port, err := wire.Listen(name)
	if err != nil {
		return err
	}
	defer port.CloseListen()
	if program, err = browsercheck.Start(program, framework); err != nil {
		return err
	}
	for _, p := range []*string{&program, &framework, &data} { // from where the app was started, which the program isn't
		if *p, err = filepath.Abs(*p); err != nil {
			return err
		}
	}
	cmd := sys.Command(program, append([]string{"run", "--framework", framework, "--data", data, "--port", name}, more...)...)
	cmd.Env = append(environment(), env...)
	// Chromium's processes open the folder they're started in. In one that
	// macOS guards, as Documents, that waits for an answer that never comes, and
	// pages stay blank.
	cmd.Dir = data
	if err := os.MkdirAll(data, 0o700); err != nil {
		return err
	}
	in, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	said := &tail{}
	cmd.Stderr = said
	// Its helpers have stderr too, and could outlive it.
	cmd.WaitDelay = time.Second
	if err := cmd.Start(); err != nil {
		return err
	}
	r.mu.Lock()
	r.cmd = cmd
	r.mu.Unlock()
	stop := make(chan struct{})
	defer close(stop)
	crash.Go(func() { r.write(in, stop) })
	crash.Go(func() { r.frames(port) })
	lines := bufio.NewScanner(out)
	lines.Buffer(nil, longest)
	room := make(chan struct{}, events)
	for lines.Scan() {
		var ev wire.Event
		if json.Unmarshal(lines.Bytes(), &ev) != nil {
			continue
		}
		room <- struct{}{}
		r.e.o.Post(func() {
			<-room
			r.e.hear(r, ev)
		})
	}
	if err := lines.Err(); err != nil { // it would wait forever for its next line to be read
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return fmt.Errorf("it said something that can't be read: %w", err)
	}
	err = cmd.Wait()
	if err != nil && said.last() != "" {
		return errors.New(said.last())
	}
	return err
}

func (r *process) write(in io.WriteCloser, stop chan struct{}) {
	defer in.Close()
	w := bufio.NewWriter(in)
	to := json.NewEncoder(w)
	for {
		select {
		case <-stop:
			return
		case <-r.more:
		}
		r.mu.Lock()
		q := r.queue
		r.queue = nil
		r.mu.Unlock()
		for _, k := range q {
			if to.Encode(k) != nil {
				return
			}
		}
		if w.Flush() != nil {
			return
		}
	}
}

// frames shows what the engine paints as it comes. The main thread takes one
// at a time, so an engine that's faster loses some.
func (r *process) frames(port wire.Port) {
	for {
		f, picture, err := port.Receive()
		if err != nil {
			return // closed
		}
		r.came <- painted{f, picture}
		go mygo.RunOnMain(func() { // nothing if await took it
			select {
			case x := <-r.came:
				r.paint(x)
			default:
			}
		})
	}
}

type painted struct {
	f       wire.Frame
	picture uintptr
}

func (r *process) paint(x painted) {
	p := r.e.pages[int(x.f.Page)]
	if p == nil || p.on != r {
		release(x.picture)
		return
	}
	p.view.frame(x.f, x.picture)
}

// await shows what the engine paints until done, on the main thread, which
// waits for it.
func (r *process) await(most time.Duration, done func() bool) bool {
	end := time.NewTimer(most)
	defer end.Stop()
	for !done() {
		select {
		case x := <-r.came:
			r.paint(x)
		case <-end.C:
			return false
		}
	}
	return true
}

// hear is an event, on the main thread.
func (e *engine) hear(r *process, ev wire.Event) {
	if ev.Ev == wire.Allowed {
		if e.run == r {
			e.allowed(ev.ID, ev.Text)
		}
		return
	}
	p := e.pages[ev.Page]
	if p == nil || p.on != r {
		if ev.Ev == wire.Popup && ev.New != 0 { // nobody will show it
			r.send(command(wire.Close, ev.New))
		}
		return
	}
	p.hear(ev)
}

// tail keeps the end of what a program says.
type tail struct {
	mu sync.Mutex
	b  []byte
}

func (t *tail) Write(b []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.b = append(t.b, b...)
	if n := len(t.b) - 8<<10; n > 0 {
		t.b = append([]byte(nil), t.b[n:]...)
	}
	return len(b), nil
}

// last is the engine's own last line: Chromium says much more.
func (t *tail) last() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	var last string
	for l := range strings.Lines(string(t.b)) {
		if x, ok := strings.CutPrefix(strings.TrimSpace(l), "agentyard-browser: "); ok {
			last = x
		}
	}
	return last
}
