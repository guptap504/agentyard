// Package rexcheck tries a new Rex on this machine before agentyard uses
// it: everything agentyard does with one, through agentyard's own driver,
// supervisor and terminal client, on servers of its own in a folder made for
// it, so no session of the user's is touched. A server holds every agent, so
// it isn't replaced while it has any: the new commands have to work with a
// server of the version before, and the other way round. A new version is
// used only if going back from it works too, with the sessions kept.
//
// It takes 15 to 20 seconds.
package rexcheck

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/guptap504/agentyard/internal/driver"
	"github.com/guptap504/agentyard/internal/driver/rex"
	"github.com/guptap504/agentyard/internal/rexattach"
	"github.com/guptap504/agentyard/internal/rexhome"
	"github.com/guptap504/agentyard/internal/versions"
)

// Options say what to try.
type Options struct {
	New, Working string // the programs: the one to try, and the one in use
	// Server is the program agentyard's server runs, when that's another
	// one still ("": it's Working).
	Server string
	Dir    string // an empty folder for all of it, its path short: sockets are in it
	Log    func(string)
}

// Result is what trying it found.
type Result = versions.Result

const (
	stepIn = 20 * time.Second // for one step: the slowest takes 2 seconds
	soon   = 10 * time.Second // for what a step waits for
)

// Run tries o.New. An error means that it couldn't be tried: the Rex that
// works now doesn't pass here either. A failure counts only if it happens
// twice, with the working one passing in between.
func Run(ctx context.Context, o Options) (Result, error) {
	start := time.Now()
	if err := os.WriteFile(filepath.Join(o.Dir, ranFile), []byte(o.Working), 0o600); err != nil {
		return Result{}, err
	}
	res, err := run(ctx, o, "1")
	if err == nil && res.Failed != "" {
		was := o
		was.New, was.Server = o.Working, ""
		if r, werr := run(ctx, was, "2"); werr != nil || r.Failed != "" {
			return Result{}, fmt.Errorf("the check that %s fails with the Rex in use too: %s", res.Failed, res.Why)
		}
		res, err = run(ctx, o, "3")
	}
	res.Took = time.Since(start)
	return res, err
}

// ranFile, in the folder of a try, names the Rex that can stop its servers.
const ranFile = "rex.ran"

// End stops the servers that a try in dir left, one that was killed. dir may
// be another check's.
func End(ctx context.Context, dir string) {
	bin, err := os.ReadFile(filepath.Join(dir, ranFile))
	if err != nil {
		return
	}
	for _, sub := range []string{"1", "2", "3"} {
		home := filepath.Join(dir, sub)
		if _, err := os.Stat(rexhome.Dir(home)); err == nil {
			_, _ = drive(home, string(bin)).Own(home).StopAll(ctx)
		}
	}
}

// check is a failed check.
type check struct{ what, why string }

func (c *check) Error() string { return c.what + ": " + c.why }

func run(ctx context.Context, o Options, sub string) (Result, error) {
	t := &try{Options: o, ctx: ctx, home: filepath.Join(o.Dir, sub)}
	if err := os.MkdirAll(t.home, 0o700); err != nil {
		return Result{}, err
	}
	err := t.all()
	if cerr := t.close(); err == nil {
		err = cerr
	}
	var c *check
	switch {
	case ctx.Err() != nil:
		return Result{}, context.Cause(ctx)
	case errors.As(err, &c):
		return Result{Failed: c.what, Why: c.why}, nil
	}
	return Result{}, err
}

type try struct {
	Options
	ctx  context.Context
	home string // an agentyard home of its own, for its Rex server
	n    int    // names what's made
}

// drive is agentyard's own driver with program bin, on home's server.
func drive(home, bin string) *rex.Driver {
	return rex.New(rex.WithServer(rexhome.Server(home, "")), rex.WithBinary(bin))
}

func (t *try) close() error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(t.ctx), stepIn)
	defer cancel()
	var err error
	for _, bin := range []string{t.Working, t.New} {
		if _, err = drive(t.home, bin).Own(t.home).StopAll(ctx); err == nil {
			break
		}
	}
	if err != nil {
		return &check{"a server can be stopped", err.Error()}
	}
	return os.RemoveAll(t.home)
}

// do runs f, one step, within its time; what says the check it's part of.
func (t *try) do(what string, f func(ctx context.Context) error) error {
	ctx, cancel := context.WithTimeout(t.ctx, stepIn)
	defer cancel()
	start := time.Now()
	err := f(ctx)
	if t.Log != nil {
		t.Log(fmt.Sprintf("%s (%v)", what, time.Since(start).Round(time.Millisecond)))
	}
	if err == nil {
		return nil
	}
	why := err.Error()
	if ctx.Err() != nil {
		why = "no end after " + stepIn.String()
	}
	return &check{what, why}
}

// until asks f again until it's happy, for a while.
func until(ctx context.Context, f func() error) error {
	end := time.Now().Add(soon)
	for {
		err := f()
		if err == nil || ctx.Err() != nil || time.Now().After(end) {
			return err
		}
		time.Sleep(30 * time.Millisecond)
	}
}

func steps(fs ...func() error) error {
	for _, f := range fs {
		if err := f(); err != nil {
			return err
		}
	}
	return nil
}

const kept = "ck-kept"

// all is the life of a server's sessions across a change of versions.
func (t *try) all() error {
	server := t.Working
	if t.Server != "" {
		server = t.Server
	}
	var first, second string
	return steps(
		// The new commands get a server that runs, with a session in it.
		t.starts(server), t.session(server, kept, &first), t.use(t.New, "the new commands work with the server that runs: "),
		// The server is replaced: when it's started anyway.
		t.stops(t.New), t.starts(t.New), t.restored(t.New, kept, &first), t.use(t.New, ""), t.session(t.New, kept+"2", &second),
		t.use(t.Working, "the commands before it work with a new server: "),
		// And back.
		t.stops(t.Working), t.starts(t.Working),
		t.back(t.restored(t.Working, kept, &first)), t.back(t.restored(t.Working, kept+"2", &second)), t.back(t.use(t.Working, "")),
	)
}

func (t *try) back(f func() error) func() error {
	return named("the Rex before it can take over again: ", f)
}

func named(before string, f func() error) func() error {
	return func() error {
		err := f()
		if c, ok := errors.AsType[*check](err); ok {
			return &check{before + c.what, c.why}
		}
		return err
	}
}

func (t *try) starts(bin string) func() error {
	return func() error {
		return t.do("a server starts", func(ctx context.Context) error {
			own := drive(t.home, bin).Own(t.home)
			if started, err := own.Ensure(ctx); err != nil || !started {
				return fmt.Errorf("started %v: %w", started, err)
			}
			in := own.Info()
			if in.PID <= 0 || in.Instance == "" || !rexhome.Alive(in.PID) {
				return fmt.Errorf("it says %+v of itself", in)
			}
			return nil
		})
	}
}

func (t *try) stops(bin string) func() error {
	return func() error {
		return steps(
			func() error {
				return t.do("a server with sessions isn't stopped as an idle one", func(ctx context.Context) error {
					if err := drive(t.home, bin).Own(t.home).Stop(ctx, true); !errors.Is(err, rex.ErrInUse) {
						return fmt.Errorf("it said %v", err)
					}
					return nil
				})
			},
			func() error {
				return t.do("a server can be stopped", func(ctx context.Context) error {
					own := drive(t.home, bin).Own(t.home)
					ran, err := own.StopAll(ctx)
					if err == nil && !ran {
						err = errors.New("it said that none ran")
					}
					return err
				})
			},
		)
	}
}

// session starts one that stays, with a window's program in it.
func (t *try) session(bin, label string, id *string) func() error {
	return func() error {
		return t.do("a session starts", func(ctx context.Context) error {
			b, err := newSession(ctx, drive(t.home, bin), label, "echo READY; exec sleep 600")
			*id = b.SessionID
			return err
		})
	}
}

func (t *try) restored(bin, label string, id *string) func() error {
	return func() error {
		return t.do("a server that's started again has its sessions", func(ctx context.Context) error {
			d := drive(t.home, bin)
			got, ok, err := d.FindSession(ctx, label)
			if err != nil || !ok || got != *id {
				return fmt.Errorf("session %s is %q now (%v)", *id, got, err)
			}
			ws, err := d.Layout(ctx, got)
			if err != nil || len(ws) != 1 || ws[0].Label != "agent" || len(ws[0].Blocks) != 1 {
				return fmt.Errorf("its windows are %+v (%v)", ws, err)
			}
			return nil
		})
	}
}

func newSession(ctx context.Context, d *rex.Driver, label, script string) (driver.Block, error) {
	return d.NewSession(ctx, []string{"rex", "new", label, "--window", "agent", "--json", "--keep-open", "--", "/bin/sh", "-c", script})
}

// events collects what a subscription says.
type events struct {
	mu  sync.Mutex
	all []driver.Event
}

func (e *events) add(ev driver.Event) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.all = append(e.all, ev)
}

func (e *events) wait(ctx context.Context, what string, ok func(driver.Event) bool) error {
	return until(ctx, func() error {
		e.mu.Lock()
		defer e.mu.Unlock()
		if slices.ContainsFunc(e.all, ok) {
			return nil
		}
		return errors.New("no word of " + what)
	})
}

func shows(ctx context.Context, d *rex.Driver, block, want string) error {
	return until(ctx, func() error {
		c, err := d.Capture(ctx, block)
		if err == nil && !strings.Contains(c.VT, want) {
			err = fmt.Errorf("the screen has no %q: %q", want, tail(c.VT))
		}
		return err
	})
}

func tail(s string) string { return s[max(0, len(s)-300):] }

// agent is a program that says all that agentyard hears of one, and then
// answers each line it gets.
const agent = `printf '\033]0;the title\007\033]7;file://here/usr\007\033]7501;state=working:id=agentyard:app=check\033\\'
cd /usr; i=0; while [ $i -lt 3000 ]; do echo "line $i héllo ✓"; i=$((i+1)); done; echo READY
while read -r l; do case $l in size) stty size;; end) exit 3;; *) echo "got $l";; esac; done`

// use is what agentyard does with a session.
func (t *try) use(bin, before string) func() error {
	return named(before, func() error { return t.useAll(bin) })
}

func (t *try) useAll(bin string) error {
	t.n++
	label := fmt.Sprintf("ck-%d", t.n)
	d := drive(t.home, bin)
	var a, w driver.Block
	var srv, ses events
	var stops []func()
	defer func() {
		for _, f := range stops {
			f()
		}
	}()
	// watch has a subscription go on after the step (ctx) that began it, which
	// must not wait for it longer than its time.
	watch := func(ctx context.Context, begin func(ctx context.Context) (func(), error)) error {
		on, cancel := context.WithCancel(t.ctx)
		stops = append(stops, cancel)
		late := context.AfterFunc(ctx, cancel)
		defer late()
		stop, err := begin(on)
		if err == nil {
			stops = append(stops, stop)
		}
		return err
	}
	of := func(kind driver.EventKind, b *driver.Block) func(driver.Event) bool {
		return func(e driver.Event) bool { return e.Kind == kind && e.Block == b.ID }
	}
	window := func(script string, flags ...string) func(ctx context.Context) error {
		return func(ctx context.Context) (err error) {
			argv := append([]string{"rex", "window", "new", "-s", a.SessionID, "more"}, flags...)
			w, err = d.NewWindow(ctx, append(argv, "--json", "--", "/bin/sh", "-c", script))
			if err == nil && (w.SessionID != a.SessionID || w.Window == "") {
				err = fmt.Errorf("it's %+v", w)
			}
			return err
		}
	}
	return steps(
		func() error {
			return t.do("a server says what happens in it", func(ctx context.Context) error {
				if err := watch(ctx, func(ctx context.Context) (func(), error) { return d.WatchServer(ctx, srv.add) }); err != nil {
					return err
				}
				var err error
				if a, err = newSession(ctx, d, label, agent); err != nil {
					return err
				}
				if a.Instance == "" {
					return errors.New("a new session has no server")
				}
				return srv.wait(ctx, "a new session", func(e driver.Event) bool {
					return e.Kind == driver.EventSessionCreated && e.SessionID == a.SessionID
				})
			})
		},
		func() error {
			return t.do("a session is found", func(ctx context.Context) error {
				if id, ok, err := d.FindSession(ctx, label); err != nil || !ok || id != a.SessionID {
					return fmt.Errorf("%s is %q (%v)", a.SessionID, id, err)
				}
				if _, ok, err := d.FindSession(ctx, "ck-none"); err != nil || ok {
					return fmt.Errorf("one that isn't there: %v (%v)", ok, err)
				}
				if _, err := d.Windows(ctx, "session:01a2849c-0000-7000-8000-000000000000"); !errors.Is(err, driver.ErrNoBlock) {
					return fmt.Errorf("one that isn't there: %v", err)
				}
				return nil
			})
		},
		func() error {
			return t.do("a window's screen and history are read", func(ctx context.Context) error {
				if err := shows(ctx, d, a.ID, "READY"); err != nil {
					return err
				}
				c, err := d.Capture(ctx, a.ID)
				if err != nil || c.Exited || c.Rows != 24 || c.CursorRow != 24 || c.CursorCol != 1 {
					return fmt.Errorf("the screen is %d rows, the cursor at %d;%d, exited %v (%v)", c.Rows, c.CursorRow, c.CursorCol, c.Exited, err)
				}
				lines, more, err := d.Text(ctx, a.SessionID, a.ID, 2000)
				if err != nil || !more || len(lines) != 2000 || lines[1999] != "READY" || lines[1998] != "line 2999 héllo ✓" {
					return fmt.Errorf("the history has %d lines, more %v, the last %q (%v)", len(lines), more, lines[max(0, len(lines)-2):], err)
				}
				return nil
			})
		},
		func() error {
			return t.do("a program's title, status and folder are known", func(ctx context.Context) error {
				title, err := d.Title(ctx, a.SessionID, a.ID)
				if err != nil || title != "the title" {
					return fmt.Errorf("the title is %q (%v)", title, err)
				}
				st, err := d.ProgramStatus(ctx, a.SessionID, a.ID)
				if err != nil || !slices.ContainsFunc(st, func(s driver.ProgramStatus) bool {
					return s.ID == "agentyard" && s.App == "check" && s.State == "working"
				}) {
					return fmt.Errorf("the status is %+v (%v)", st, err)
				}
				said, is, err := d.Dir(ctx, a.SessionID, a.ID)
				if err != nil || said != "/usr" || is != "/usr" {
					return fmt.Errorf("the folder is %q, %q (%v)", said, is, err)
				}
				p, err := d.Process(ctx, a.SessionID, a.ID)
				if err != nil || !p.Started || p.Exited || p.Shell || p.PID <= 0 || !p.ForegroundSelf {
					return fmt.Errorf("the program is %+v (%v)", p, err)
				}
				_, err = d.Ports(ctx, a.SessionID, a.ID)
				return err
			})
		},
		func() error {
			return t.do("text typed for a person arrives as it is", func(ctx context.Context) error {
				if err := watch(ctx, func(ctx context.Context) (func(), error) { return d.Watch(ctx, a.SessionID, ses.add) }); err != nil {
					return err
				}
				file := filepath.Join(t.home, label+".in")
				if err := window(`stty raw -echo; printf '\033[?2004hRAW\r\n'; exec cat > '`+file+`'`, "--focus=false")(ctx); err != nil {
					return err
				}
				if err := ses.wait(ctx, "a new window", func(e driver.Event) bool { return e.Kind == driver.EventWindowCreated && e.Window == w.Window }); err != nil {
					return err
				}
				if err := shows(ctx, d, w.ID, "RAW"); err != nil {
					return err
				}
				data := "\x1b[200~" + strings.Repeat("0123456789abcdef héllo ✓ 日本語\n", 3000) + "\x1b[201~\r"
				if err := d.Write(ctx, w.ID, data); err != nil {
					return err
				}
				return until(ctx, func() error {
					if got, err := os.ReadFile(file); err != nil || string(got) != data {
						return fmt.Errorf("%d bytes of %d came, or others (%v)", len(got), len(data), err)
					}
					return nil
				})
			})
		},
		func() error {
			return t.do("windows can be ordered, focused and replaced", func(ctx context.Context) error {
				ids := func(want ...string) error {
					ws, err := d.Layout(ctx, a.SessionID)
					if err != nil || len(ws) != len(want) {
						return fmt.Errorf("the windows are %+v (%v)", ws, err)
					}
					for i, x := range ws {
						if x.ID != want[i] {
							return fmt.Errorf("the windows are %+v, not %v", ws, want)
						}
					}
					return nil
				}
				v, err := d.View(ctx, a.SessionID)
				if err != nil || v.AppAttached || v.ActiveWindow != a.Window || v.FocusedBlock != a.ID {
					return fmt.Errorf("at first %+v (%v)", v, err)
				}
				if err := errors.Join(ids(a.Window, w.Window), d.MoveWindow(ctx, a.SessionID, a.Window), ids(w.Window, a.Window), d.FocusWindow(ctx, a.SessionID, w.Window)); err != nil {
					return err
				}
				if v, err = d.View(ctx, a.SessionID); err != nil || v.FocusedBlock != w.ID {
					return fmt.Errorf("after a change of focus %+v (%v)", v, err)
				}
				nb, err := d.ReplaceBlock(ctx, a.SessionID, w.ID, []string{"/bin/sh", "-c", "echo REPLACED; exec sleep 600"}, "new", true)
				if err != nil {
					return err
				}
				if err := errors.Join(shows(ctx, d, nb.ID, "REPLACED"), ids(w.Window, a.Window), ses.wait(ctx, "a closed block", of(driver.EventBlockClosed, &w))); err != nil {
					return err
				}
				return errors.Join(d.CloseBlock(ctx, a.SessionID, nb.ID), d.CloseBlock(ctx, a.SessionID, nb.ID),
					until(ctx, func() error { return ids(a.Window) }))
			})
		},
		func() error {
			return t.do("a program that ends is told from a window that's closed", func(ctx context.Context) error {
				if err := window("sleep 1; exit 3", "--focus=false")(ctx); err != nil {
					return err
				}
				if err := ses.wait(ctx, "a program's end, with its code", func(e driver.Event) bool { return of(driver.EventChildExited, &w)(e) && e.ExitCode == 3 }); err != nil {
					return err
				}
				if err := ses.wait(ctx, "its window's end", func(e driver.Event) bool { return of(driver.EventBlockClosed, &w)(e) && !e.ByUser }); err != nil {
					return err
				}
				if err := window("exec sleep 600", "--focus=false")(ctx); err != nil {
					return err
				}
				if err := rexattach.CloseWindow(ctx, rexattach.LookOptions{Addr: rexhome.Server(t.home, ""), SessionID: a.SessionID, Window: w.Window}); err != nil {
					return err
				}
				return ses.wait(ctx, "a closed window", func(e driver.Event) bool { return of(driver.EventBlockClosed, &w)(e) && e.ByUser })
			})
		},
		func() error { return t.terminal(d, a) },
		func() error {
			return t.do("a program's change of status is heard", func(ctx context.Context) error {
				if err := window(`sleep 0.3; printf '\033]7501;state=done:id=agentyard:app=check\033\\\033]0;other\007'; exec sleep 600`, "--focus=false")(ctx); err != nil {
					return err
				}
				return errors.Join(
					ses.wait(ctx, "a status", func(e driver.Event) bool { return of(driver.EventProgramStatus, &w)(e) && e.Status.State == "done" }),
					ses.wait(ctx, "a title", func(e driver.Event) bool { return of(driver.EventTitle, &w)(e) && e.Title == "other" }))
			})
		},
		func() error {
			return t.do("a session ends", func(ctx context.Context) error {
				if err := d.Write(ctx, a.ID, "end\r"); err != nil {
					return err
				}
				if err := ses.wait(ctx, "its program's end", func(e driver.Event) bool { return of(driver.EventChildExited, &a)(e) && e.ExitCode == 3 }); err != nil {
					return err
				}
				if c, err := d.Capture(ctx, a.ID); err != nil || !c.Exited || c.Code != 3 {
					return fmt.Errorf("its window says exited %v, %d (%v)", c.Exited, c.Code, err)
				}
				if err := errors.Join(d.DestroySession(ctx, a.SessionID), d.DestroySession(ctx, a.SessionID)); err != nil {
					return err
				}
				return srv.wait(ctx, "its end", func(e driver.Event) bool {
					return e.Kind == driver.EventSessionRemoved && e.SessionID == a.SessionID && e.Label == label
				})
			})
		},
	)
}

// terminal shows a window as the app and agentyard attach do.
func (t *try) terminal(d *rex.Driver, a driver.Block) error {
	return t.do("a window is shown, typed into and resized", func(ctx context.Context) error {
		addr := rexhome.Server(t.home, "")
		p, err := rexattach.Look(ctx, rexattach.LookOptions{Addr: addr, SessionID: a.SessionID, Lines: 5})
		if err != nil || len(p.Windows) != 1 || p.Windows[0].ID != a.Window {
			return fmt.Errorf("a look at it: %+v (%v)", p, err)
		}
		in, keys := io.Pipe()
		defer keys.Close()
		var out screen
		var mu sync.Mutex
		cols, rows, snaps := 80, 24, 0
		resized, own := make(chan struct{}, 1), make(chan bool, 1)
		actx, cancel := context.WithCancel(ctx)
		defer cancel()
		done := make(chan error, 1)
		go func() {
			_, err := rexattach.Attach(actx, rexattach.Options{Addr: addr, SessionID: a.SessionID, Block: a.ID, NoDetach: true, In: in, Out: &out,
				History: rexattach.History, Resized: resized, Own: own,
				Snapshot: func(snap []byte) (bool, error) {
					mu.Lock()
					defer mu.Unlock()
					snaps += len(snap)
					return false, errors.New("painted instead") // which the app does with one it can't read
				},
				Size: func() (int, int, error) { mu.Lock(); defer mu.Unlock(); return cols, rows, nil }})
			done <- err
		}()
		has := func(want string) error {
			return until(ctx, func() error {
				select {
				case err := <-done:
					done <- err
					return fmt.Errorf("it ended: %v", err)
				default:
				}
				if s := out.String(); !strings.Contains(s, want) {
					return fmt.Errorf("the terminal has no %q: %q", want, tail(s))
				}
				return nil
			})
		}
		watched := func(want bool) error {
			return until(ctx, func() error {
				if v, err := d.View(ctx, a.SessionID); err != nil || v.Watched(a.ID) != want {
					return fmt.Errorf("watched isn't %v: %+v (%v)", want, v, err)
				}
				return nil
			})
		}
		typed := func(s string) error { _, err := io.WriteString(keys, s); return err }
		if err := steps(
			func() error { return has("READY") }, func() error { return has("line 2990 ") },
			func() error { return watched(true) },
			func() error { return typed("héllo\r") }, func() error { return has("got héllo") },
			func() error {
				mu.Lock()
				cols, rows = 101, 31
				mu.Unlock()
				resized <- struct{}{}
				return until(ctx, func() error {
					if c, err := d.Capture(ctx, a.ID); err != nil || c.Rows != 31 {
						return fmt.Errorf("%d rows, not 31 (%v)", c.Rows, err)
					}
					return nil
				})
			},
			func() error { return typed("size\r") }, func() error { return has("31 101") },
			func() error { own <- false; return watched(false) },
			func() error { return typed("away\r") }, func() error { return has("got away") },
		); err != nil {
			return err
		}
		mu.Lock()
		n := snaps
		mu.Unlock()
		if n == 0 {
			return errors.New("it came without a snapshot")
		}
		cancel()
		select {
		case <-done:
			return nil
		case <-ctx.Done():
			return errors.New("it didn't let go")
		}
	})
}

type screen struct {
	mu sync.Mutex
	b  strings.Builder
}

func (s *screen) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *screen) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}
