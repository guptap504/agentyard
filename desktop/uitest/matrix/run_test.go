package matrix

import (
	"errors"
	"fmt"
	"os"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/guptap504/agentyard/internal/config"
)

// row is what became of a cell: a word for each thing checked.
type row struct {
	cell
	Did []did
}

type did struct {
	What string
	Err  error
	Note string // what was seen, for the table's notes
	Skip bool   // it can't be, and Note says why
}

// ran does one step of a cell; a step that others need stops it.
type ran struct {
	w       *world
	row     row
	asked   bool   // the form asked for a login, as none was found
	unknown string // what the form says when it can\'t know of a login
	bad     bool   // a step before failed, so the ones that need it are left out
}

func (r *ran) do(what string, needed bool, fn func() (string, error)) {
	if r.bad {
		return
	}
	r.w.s.mark(r.row.title() + ": " + what)
	note, err := fn()
	r.row.Did = append(r.row.Did, did{What: what, Err: err, Note: note})
	if err != nil {
		r.w.t.Errorf("%s: %s: %v", r.row.title(), what, err)
		r.w.picture(r.row.Name + "-" + what)
		r.w.clear()
		r.bad = r.bad || needed
		return
	}
	r.w.t.Logf("%s: %s: ok %s", r.row.title(), what, note)
}

func (c cell) title() string {
	or := func(s, d string) string {
		if s == "" {
			return d
		}
		return s
	}
	login := or(c.Login, "reuse")
	if c.NoLogin {
		login = "none found, then " + login
	}
	s := fmt.Sprintf("%s %s/%s/%s", c.Name, or(c.Harness, "default"), or(c.Isolation, "automatic"), login)
	if c.Host != "" {
		s += " on " + c.Host
	}
	return s
}

// palette does what an agent's menu has, by the command palette: the menu
// itself is the system's, which draws nothing on the fake desktop.
func (w *world) palette(name, title string) error {
	if err := w.show(name); err != nil {
		return err
	}
	return w.palettePick(title)
}

// palettePick picks a command of the palette.
func (w *world) palettePick(title string) error {
	keys := "Ctrl+Shift+K" // plain Ctrl+K is the terminal's
	if goos == "darwin" {
		keys = "Cmd+K"
	}
	if err := w.c.Key(keys); err != nil {
		return err
	}
	if _, err := w.find(want{Role: "listItem", Label: title}, 10*time.Second); err != nil {
		return err
	}
	if err := w.c.Input(map[string]any{"type": "text", "text": title}); err != nil {
		return err
	}
	w.c.Idle(time.Second)
	return w.click(want{Role: "listItem", Label: title})
}

// show puts an agent's page on screen, by its line in the sidebar: the one
// at that address, since another machine may have an agent of the same name.
func (w *world) show(addr string) error {
	if w.has(want{Role: "heading", Label: addr}) { // the page is headed with the address
		return nil
	}
	if err := w.click(sideLine(addr)); err != nil {
		return err
	}
	_, err := w.find(want{Role: "heading", Label: addr}, 10*time.Second)
	return err
}

// sideLine is an agent's line in the sidebar: its name, under its machine's.
func sideLine(addr string) want {
	name, host, far := strings.Cut(addr, "@")
	if !far {
		host = "This computer"
	}
	return want{Role: "button", Label: name, In: host}
}

// types clicks an agent's terminal and types there.
func (w *world) types(name string, text string, keys ...string) error {
	if err := w.show(name); err != nil {
		return err
	}
	if err := w.click(want{Role: "textField", Label: "Terminal"}); err != nil {
		return err
	}
	if text != "" {
		if err := w.c.Input(map[string]any{"type": "text", "text": text}); err != nil {
			return err
		}
		time.Sleep(300 * time.Millisecond) // a harness takes a burst with Enter in it for a paste
	}
	for _, k := range keys {
		if err := w.c.Key(k); err != nil {
			return err
		}
		time.Sleep(150 * time.Millisecond)
	}
	return nil
}

// ready waits until an agent takes work, and answers what its harness asks
// in its window meanwhile.
func (w *world) ready(c cell, long time.Duration) (string, error) {
	answered := map[int]time.Time{}
	var said []string
	var failed error
	err := w.until(long, c.addr()+" ready", func() (bool, string) {
		card, err := w.card(c.addr())
		if err != nil {
			if t := w.texts(); strings.Contains(t, "daemon didn't start") {
				failed = errors.New("the app says that the daemon didn't start: " + tail(t, 500))
				return true, ""
			}
			return false, err.Error()
		}
		now := string(card.State)
		if card.StateReason != nil {
			now += " (" + *card.StateReason + ")"
		}
		if card.StartError != "" {
			now += " " + card.StartError
		}
		if card.State == "idle" {
			return true, ""
		}
		s, err := w.screenOf(c)
		if err != nil {
			s = "not to be read: " + err.Error()
		}
		if card.State == "error" && card.StartError != "" {
			failed = fmt.Errorf("%s; its window: %s", now, tail(s, 400))
			return true, ""
		}
		for i, a := range w.about[c.Harness].Asks {
			if a.Person && strings.Contains(s, a.Sees) {
				failed = fmt.Errorf("its window asks %q, which is for a person to answer", a.Sees)
				return true, ""
			}
			if strings.Contains(s, a.Sees) && time.Since(answered[i]) > 10*time.Second {
				if err := w.replies(c, a); err != nil {
					return false, now + "; answering: " + err.Error()
				}
				answered[i] = time.Now()
				said = append(said, a.Sees)
			}
		}
		return false, now + "; its window: " + tail(s, 400)
	})
	err = errors.Join(err, failed)
	if len(said) > 0 {
		return "asked: " + strings.Join(said, "; "), err
	}
	return "", err
}

// replies answers a question in an agent's window: key by key, and the next
// only once the window shows that the one before did something. The app drops
// what's typed before its terminal shows the window or in its first moment, and this test, which
// reads the window from Rex, may see the question sooner than the app does.
// That may still be drawing it, so any change isn't enough where the question
// has its answers to choose from (ask.Chosen).
func (w *world) replies(c cell, a ask) error {
	keys := a.Keys
	for i, k := range keys {
		was, _ := w.screenOf(c)
		for try := 0; ; try++ {
			if err := w.types(c.addr(), "", k); err != nil {
				return err
			}
			moved := false
			for end := time.Now().Add(2 * time.Second); !moved && time.Now().Before(end); time.Sleep(100 * time.Millisecond) {
				now, _ := w.screenOf(c)
				moved = now != was
				if a.Chosen != "" && i == len(keys)-2 {
					moved = regexp.MustCompile(a.Chosen).MatchString(now)
				}
				if i == len(keys)-1 {
					moved = !strings.Contains(now, a.Sees)
				}
			}
			if moved {
				break
			}
			if try == 4 {
				return errors.New(k + " did nothing in its window")
			}
		}
	}
	return nil
}

func tail(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > n {
		return "…" + string(r[len(r)-n:])
	}
	return s
}

// screenOf is the screen of a cell's agent.
func (w *world) screenOf(c cell) (string, error) {
	if c.Host != "" {
		return w.far.screen(c.Name)
	}
	card, err := w.card(c.addr())
	if err != nil {
		return "", err
	}
	return w.screen(card.RexSession)
}

// hello types a question in the agent's terminal and waits for the
// stand-in's answer there.
func (w *world) hello(c cell) (string, error) {
	from := w.logAt()
	had, _ := w.screenOf(c) // with older ones on it, perhaps
	if err := w.types(c.addr(), "ping-one", "Enter"); err != nil {
		return "", err
	}
	note, start := "", time.Now()
	err := w.until(90*time.Second, "an answer to ping-one", func() (bool, string) {
		s, err := w.screenOf(c)
		if err != nil {
			return false, err.Error()
		}
		// A harness that isn't quite ready may refuse a prompt and leave it in
		// its box: a person presses Enter again.
		typed := strings.Count(s, "ping-one") > strings.Count(had, "ping-one")
		if note == "" && time.Since(start) > 8*time.Second && typed && w.askedModel(from, " key=") == "" {
			note = "Enter had to be pressed twice"
			_ = w.types(c.addr(), "", "Enter")
		}
		// The app drops what's typed before its terminal shows the window,
		// which it says when that takes long: a person types it again.
		if note == "" && time.Since(start) > 8*time.Second && !typed && w.askedModel(from, " key=") == "" {
			note = "typed again: its window wasn't on screen yet"
			_ = w.types(c.addr(), "ping-one", "Enter")
		}
		// What looked typed was an older one's, drawn late.
		if note == "Enter had to be pressed twice" && time.Since(start) > 20*time.Second && w.askedModel(from, " key=") == "" {
			note = "typed again: the first got lost"
			_ = w.types(c.addr(), "ping-one", "Enter")
		}
		// A restarted one shows its old answers too, so it must have asked.
		return strings.Contains(s, "pong one") && w.askedModel(from, " key=") != "", tail(s, 500) + "; providers were asked:\n" + tail(w.log(from), 800)
	})
	return note, err
}

// askedModel is the stand-in's first line, since from, of a question with
// text in it: the agent's own, not one a harness asks on the side for a title.
func (w *world) askedModel(from int, text string) (line string) {
	for l := range strings.Lines(w.log(from)) {
		if strings.Contains(l, " MODEL ") && !strings.Contains(l, " turn=-") && strings.Contains(l, text) {
			return strings.TrimSpace(l)
		}
	}
	return ""
}

func field(line, name string) string {
	_, v, ok := strings.Cut(line, " "+name+"=")
	if !ok {
		return ""
	}
	v, _, _ = strings.Cut(v, " ")
	return v
}

// make is a cell from the first click to the last: added, started, checked
// from outside, stopped, restarted and removed.
func (w *world) try(c cell) row {
	r := &ran{w: w, row: row{cell: c}}
	about := w.about[c.Harness]
	here, there := []string{c.Harness}, []string{c.Harness}
	if c.NoLogin {
		here, there = nil, nil
	}
	if c.Host != "" && c.Login == "forward" {
		there = nil
	} else if c.Host != "" {
		here = nil
	}
	w.logins(here...)
	if c.Host != "" {
		if err := w.far.logins(there...); err != nil {
			w.t.Fatal(err)
		}
	}
	dir, had, err := w.project(c)
	if err != nil {
		w.t.Fatal(err)
	}
	marker := w.in("m", ".has-"+c.Harness)
	first := 5 * time.Minute
	if c.boxed() {
		first = 25 * time.Minute // its template is built
		marker = w.in("m", ".has-"+c.Isolation+"-"+c.Harness)
	}
	if c.Host != "" {
		marker = w.in("t", ".far-has-"+c.Harness)
	}
	if _, err := os.Stat(marker); err != nil {
		w.pass.Store(true)
		defer w.pass.Store(false)
	}
	addr := c.addr()
	if c.Host != "" && c.Login == "reuse" && len(about.Env) > 0 {
		time.Sleep(62 * time.Second) // a daemon reads the login shell's variables once a minute
	}
	if c.Login == "forward" {
		r.do("nothing to sign in to", true, func() (string, error) { return "", w.standsIn(c) })
	}
	if c.Login == "login" || c.Login == "forward" {
		if why := w.cantLogin(c); why != "" {
			r.row.Did = append(r.row.Did, did{What: "add", Skip: true, Note: "the form doesn't offer it: " + why})
			return r.row
		}
	}
	r.do("add", true, func() (string, error) {
		if c.NoLogin {
			before := c
			before.Login = "" // nobody has chosen yet
			// The daemon looks for logins once a minute, so the one that's gone
			// may be there for that long.
			for end := time.Now().Add(75 * time.Second); ; time.Sleep(5 * time.Second) {
				if err := w.form(before, dir); err != nil {
					return "", err
				}
				// Its start opens the sign-in: the first tab sums it up.
				if err := w.click(want{Role: "tab", Label: "Agent", In: dialog}); err != nil {
					return "", err
				}
				err := w.until(3*time.Second, "it says so", func() (bool, string) {
					return strings.Contains(w.texts(), "Login: none yet, you sign in to "), ""
				})
				r.asked = err == nil
				if t := w.texts(); !r.asked && strings.Contains(t, "not checked yet") {
					_, t, _ = strings.Cut(t, "not checked yet") // it says that it doesn't know
					r.asked, r.unknown = true, "the form says: not checked yet"+strings.SplitN(t, "\n", 2)[0]
				}
				if r.asked || time.Now().After(end) {
					break
				}
				w.clear()
			}
			if err := w.isolationAndLogin(c, dialog); err != nil {
				return "", err
			}
		} else if err := w.form(c, dir); err != nil {
			return "", err
		}
		if err := w.add(c); err != nil {
			return "", err
		}
		return "", w.gone(want{Role: "dialog", Label: dialog}, 30*time.Second)
	})
	if c.NoLogin {
		r.do("the form asks", false, func() (string, error) {
			if !r.asked {
				return "", errors.New("the form didn't say that there's no login")
			}
			return r.unknown, nil
		})
	}
	r.do("mesh.yaml", false, func() (string, error) { return "", w.inMesh(c, dir) })
	if c.Login == "login" {
		r.do("start", true, func() (string, error) { return w.signsIn(c, first) })
	} else {
		r.do("start", true, func() (string, error) { return w.ready(c, first) })
	}
	if !r.bad {
		_ = os.WriteFile(marker, nil, 0o600)
		w.pass.Store(false)
	}
	r.do("process", false, func() (string, error) { return w.isolated(c, dir) })
	r.do("no raw key", false, func() (string, error) { return w.noKey(c) })
	silent := about.SilentOn == goos && (c.Host == "" || w.far.set.SSH == "") && !c.boxed()
	talk := func(what string, fn func() (string, error)) {
		if c.Login == "login" {
			return // it isn't signed in
		}
		if silent && !r.bad {
			r.row.Did = append(r.row.Did, did{What: what, Skip: true, Note: about.Why})
			return
		}
		r.do(what, false, fn)
	}
	from := w.logAt()
	talk("hello", func() (string, error) { return w.hello(c) })
	talk("model and login", func() (string, error) {
		var line string
		err := w.until(10*time.Second, "the question at the provider", func() (bool, string) {
			line = w.askedModel(from, " key=")
			return line != "", tail(w.log(from), 600)
		})
		if err != nil {
			return "", err
		}
		key, model := field(line, "key"), field(line, "model")
		wantKey := c.Harness
		if c.Login == "api_key" {
			wantKey += ".api"
		}
		if key != wantKey {
			err = fmt.Errorf("the login used is %s, not %s", key, wantKey)
		}
		_, short, _ := strings.Cut(about.Model, "/")
		if short == "" {
			short = about.Model
		}
		if c.Model != "" && !strings.Contains(model, short) {
			err = errors.Join(err, fmt.Errorf("the model asked is %q, not %q", model, c.Model))
		}
		return "model " + model + ", login " + key, err
	})
	if c.Host != "" && c.Login != "login" { // the form links none across machines
		talk("link", func() (string, error) {
			if err := w.link(c.addr(), mate); err != nil {
				return "", err
			}
			both := c.addr() + " and " + mate + " may send each other tasks"
			one := mate + " may send " + c.addr() + " tasks; " + c.Host + " doesn't allow the other way yet"
			if err := errors.Join(w.far.allow(mate, c.Name, "--one-way"), w.linked(one)); err != nil {
				return "", err
			}
			if err := w.click(want{Role: "button", Label: "Allow it on " + c.Host}); err != nil {
				return "", err
			}
			return "not allowed there at first, and it said what's written there; then one way, by hand there; then both, by its button", w.linked(both)
		})
	}
	if slices.Contains(c.Peers, mate) || c.Host != "" {
		talk("task", func() (string, error) { return w.task(c) })
	}
	if c.Login == "forward" {
		w.lent(talk, c)
	}
	r.do("stop", false, func() (string, error) {
		if err := w.palette(addr, "Stop "+addr); err != nil {
			return "", err
		}
		if err := w.becomes(addr, time.Minute, "stopped"); err != nil {
			return "", err
		}
		return "", w.noProcess(c, dir)
	})
	r.do("start again", false, func() (string, error) {
		if err := w.palette(addr, "Start "+addr); err != nil {
			return "", err
		}
		return w.back(c)
	})
	r.do("restart", false, func() (string, error) {
		was, err := w.pids(c, dir)
		if err != nil {
			return "", err
		}
		if err := w.palette(addr, "Restart "+addr); err != nil {
			return "", err
		}
		if err := w.until(time.Minute, "another process", func() (bool, string) {
			now, err := w.pids(c, dir)
			return err == nil && len(now) > 0 && !overlap(was, now), fmt.Sprint("was ", was, ", is ", now)
		}); err != nil {
			return "", err
		}
		return w.back(c)
	})
	r.bad = !w.inList(addr)
	r.do("remove", false, func() (string, error) { return "", w.remove(c, dir) })
	r.do("project untouched", false, func() (string, error) {
		if d := differ(had, w.contentsOf(c, dir)); d != "" {
			return "", errors.New(d)
		}
		return "", nil
	})
	return r.row
}

// cantLogin is why the form offers a cell no login of its own, "" if it does.
func (w *world) cantLogin(c cell) string {
	defer w.clear()
	if w.click(c.addButton()) != nil ||
		w.choose(want{Role: "popUpButton", Label: "Agent", In: dialog}, harnessLabel(c.Harness)) != nil ||
		w.click(want{Role: "tab", Label: "Isolation & login", In: dialog}) != nil ||
		w.click(want{Role: "radio", Label: isolations[c.Isolation], In: "Isolation"}) != nil {
		return ""
	}
	nodes, err := w.c.Tree()
	if err != nil {
		return ""
	}
	if n, ok := see(nodes, want{Role: "radio", Label: c.loginCard(), In: "Login"}); ok && n.Is("disabled") {
		return strings.TrimSpace(n.Description)
	}
	return ""
}

// back waits for an agent that was started again.
func (w *world) back(c cell) (string, error) {
	if c.Login == "login" {
		return w.signsIn(c, 3*time.Minute)
	}
	return w.ready(c, 2*time.Minute)
}

// signsIn waits for an agent that logs in by itself: its harness runs, shows
// something, and has not taken the login this computer has.
func (w *world) signsIn(c cell, long time.Duration) (string, error) {
	from, seen := w.logAt(), ""
	err := w.until(long, "its own sign-in", func() (bool, string) {
		ps, err := w.pids(c, "")
		if err != nil || len(ps) == 0 {
			card, _ := w.card(c.addr())
			return false, fmt.Sprint("no process; ", card.State, " ", card.StartError, " ", err)
		}
		s, _ := w.screenOf(c)
		for _, a := range w.about[c.Harness].Asks {
			if strings.Contains(s, a.Sees) {
				_ = w.replies(c, a)
				return false, s
			}
		}
		for _, x := range w.about[c.Harness].Unsigned {
			if strings.Contains(s, x) {
				seen = x + ", which needs no login"
				return true, ""
			}
		}
		low := strings.ToLower(s)
		for _, x := range []string{"log in", "login", "sign in", "sign-in", "api key", "connect a provider", "/connect", "no models"} {
			if strings.Contains(low, x) {
				seen = x
				return true, ""
			}
		}
		return false, "its window: " + tail(s, 400)
	})
	if err != nil {
		return "", err
	}
	time.Sleep(3 * time.Second)
	if l := w.log(from); strings.Contains(l, "key="+c.Harness+"\n") || strings.Contains(l, "key="+c.Harness+" ") {
		return "", errors.New("it used this computer's login, not one of its own")
	}
	if how := w.about[c.Harness].How; how != "" {
		if err := w.show(c.addr()); err != nil {
			return "", err
		}
		if err := w.until(30*time.Second, "the app saying how to sign in", func() (bool, string) {
			t := w.texts()
			return strings.Contains(t, c.Name+" isn't signed in yet") && strings.Contains(t, how), tail(t, 600)
		}); err != nil {
			return "", err
		}
		seen += "; the app says: " + how
	}
	return "its window says " + seen, nil
}

func overlap(a, b []int) bool {
	return slices.ContainsFunc(a, func(x int) bool { return slices.Contains(b, x) })
}

func (w *world) inList(addr string) bool {
	_, err := w.card(addr)
	return err == nil
}

const removeDialog = "Remove an agent"

// removing opens the dialog that asks before an agent is removed, waits until
// it knows what goes with it, and gives what it says.
func (w *world) removing(c cell) (string, error) {
	if err := w.palette(c.addr(), "Remove "+c.addr()+" from agentyard"); err != nil {
		return "", err
	}
	button := want{Role: "button", Label: "Remove", In: removeDialog}
	if err := w.until(30*time.Second, "the dialog knowing what goes", func() (bool, string) {
		n, err := w.find(button, time.Second)
		return err == nil && !n.Is("disabled"), fmt.Sprint(err)
	}); err != nil {
		return "", err
	}
	nodes, err := w.c.Tree()
	if err != nil {
		return "", err
	}
	if n, ok := see(nodes, want{Role: "checkBox", Label: "Also delete…", In: removeDialog}); ok && n.Is("checked") {
		return "", errors.New("deleting is chosen already")
	}
	if t := w.texts(); strings.Contains(t, "Remove "+c.addr()+"?") {
		return t, nil
	}
	return "", errors.New("the dialog is of another agent")
}

// remove takes an agent out by clicks, and checks what's left.
func (w *world) remove(c cell, dir string) error {
	open := len(w.inRex(c.Name))
	said, err := w.removing(c)
	if err != nil {
		return err
	}
	if tells := strings.Contains(said, "open terminal"); c.Host == "" && open > 1 && !tells {
		return fmt.Errorf("it has %d windows, and the dialog says nothing of its terminals: %s", open, tail(said, 800))
	}
	if err := w.click(want{Role: "button", Label: "Remove", In: removeDialog}); err != nil {
		return err
	}
	return w.removed(c, dir)
}

// removed checks that an agent is gone from everywhere.
func (w *world) removed(c cell, dir string) error {
	if err := w.until(time.Minute, "its entry gone", func() (bool, string) {
		return !w.inList(c.addr()), "it's still listed; " + w.said()
	}); err != nil {
		return err
	}
	// Its own entry, not a namesake's on another machine.
	if m, err := w.mesh(); err != nil {
		return err
	} else if m.ProjectAt(config.Address{Name: c.Name, Host: c.Host}) != nil || c.Host == "" && m.Orchestrator(c.Name) != nil {
		return errors.New("mesh.yaml still has it")
	}
	if err := w.gone(sideLine(c.addr()), 10*time.Second); err != nil {
		return err
	}
	if err := w.noProcess(c, dir); err != nil {
		return err
	}
	return w.until(10*time.Second, "nothing left of it", func() (bool, string) { // a start under way is cancelled first
		if err := w.leftovers(c); err != nil {
			return false, err.Error()
		}
		return true, ""
	})
}

const mate = "mate"

// link links two agents on the Peers page, by clicks.
func (w *world) link(a, b string) error {
	if err := w.view("Peers"); err != nil {
		return err
	}
	if err := w.click(want{Role: "button", Label: "Link " + a + " with another agent"}); err != nil {
		return err
	}
	if err := w.click(want{Role: "listItem", Label: b}); err != nil {
		return err
	}
	_, host, far := strings.Cut(a, "@")
	says := " may send each other tasks"
	if far { // until that machine allows it too
		says = " are linked here, but " + host + " doesn't allow it yet"
	}
	// The link is said by address: two machines may each have an agent of a name.
	_, err := w.find(want{Role: "menuButton", Label: a + " and " + b + says}, 15*time.Second)
	// b is listed there as "b: { host: … }", or as "b@…: {}" beside that machine's own b.
	if text := w.texts(); err == nil && far && (!strings.Contains(text, "Allowing it writes this to its mesh.yaml, there") ||
		!strings.Contains(text, "projects: { "+b+": { host: ") && !strings.Contains(text, "projects: { "+b+"@")) {
		err = errors.New("it doesn't say what to write there: " + tail(text, 900))
	}
	w.clear()
	return err
}

// linked waits until the Peers page says so of a link.
func (w *world) linked(says string) error {
	if err := w.view("Peers"); err != nil {
		return err
	}

	_, err := w.find(want{Role: "menuButton", Label: says}, 30*time.Second)
	return err
}

// task has the mate ask the cell's agent, which answers through agentyard.
func (w *world) task(c cell) (string, error) {
	had := map[string]bool{}
	s, err := w.status()
	if err != nil {
		return "", err
	}
	for _, t := range s.Tasks {
		had[t.TaskID] = true
	}
	if err := w.types(mate, "ask-"+c.addr(), "Enter"); err != nil {
		return "", err
	}
	id := ""
	err = w.until(2*time.Minute, "a task answered", func() (bool, string) {
		s, err := w.status()
		if err != nil {
			return false, err.Error()
		}
		for _, t := range s.Tasks {
			if !had[t.TaskID] && t.To == c.addr() {
				id = t.TaskID
				return t.Status == "completed", fmt.Sprintf("%s is %s", t.TaskID, t.Status)
			}
		}
		m, _ := w.screenOf(cell{Name: mate})
		return false, "no task; the mate's window: " + tail(m, 400)
	})
	return id, err
}

const (
	minute = time.Minute
	goos   = runtime.GOOS
)
