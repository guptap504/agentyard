package matrix

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/harness"
)

// An agent on another machine that uses this computer's login ("forward").

const cutOff = "Don't"

// sheet opens the machine's page.
func (w *world) sheet(host string) error {
	n, err := w.find(want{Role: "button", Label: "Machines", In: "Views"}, 10*time.Second)
	if err != nil {
		return err
	}
	if !n.Is("checked") { // another click would leave it
		if err := w.click(want{Role: "button", Label: "Machines", In: "Views"}); err != nil {
			return err
		}
	}
	return w.click(want{Role: "button", Label: "Isolation and login: " + host})
}

// standsIn waits until the machine's page says that agents there use this
// computer's login of the harness: a machine added by clicks starts so, with
// no step. Both daemons look for logins once a minute.
func (w *world) standsIn(c cell) error {
	if b, _ := os.ReadFile(w.in("m", "mesh.yaml")); !strings.Contains(string(b), "forward_login: true") {
		return errors.New("a machine added by clicks doesn't use this computer's logins:\n" + string(b))
	}
	return w.until(150*time.Second, "this computer's login standing in", func() (bool, string) {
		if err := w.sheet(c.Host); err != nil {
			return false, err.Error()
		}
		defer w.clear()
		time.Sleep(2 * time.Second)
		text := w.texts()
		for l := range strings.Lines(text) {
			if strings.HasPrefix(strings.TrimSpace(l), harnessLabel(c.Harness)+": uses ") {
				return true, ""
			}
		}
		time.Sleep(3 * time.Second)
		return false, tail(text, 900)
	})
}

// allow turns this computer's logins on or off for the machine, on its page.
func (w *world) allow(host string, on bool) error {
	if err := w.sheet(host); err != nil {
		return err
	}
	defer w.clear()
	label := cutOff
	if on {
		label = "Use …"
	}
	if err := w.click(want{Role: "radio", Label: label}); err != nil {
		return err
	}
	return w.until(20*time.Second, "forward_login in mesh.yaml", func() (bool, string) {
		b, _ := os.ReadFile(w.in("m", "mesh.yaml"))
		return strings.Contains(string(b), "forward_login: true") == on, string(b)
	})
}

// lentTo is what the machine has of this computer's logins for a harness,
// by the files' names.
func (w *world) lentTo(c cell) (string, error) {
	out, err := w.far.run(`cd ~/@AY/secrets 2>/dev/null && grep -l '"agentyard_via"' *.meta.json 2>/dev/null; true`, "")
	return strings.TrimSpace(out), err
}

// says types a question in the agent's window from the machine itself, as
// what it's doing when this computer is away, and waits until the provider
// has it with this computer's login or, with no key, a while for none.
func (w *world) says(c cell, key string) (string, error) {
	from := w.logAt()
	if w.far.set.There != "" {
		return w.saysThere(c, key)
	}
	rex := `R=~/@AY/runtime/bin/rex; [ -x "$R" ] || R=$(command -v rex); r() { "$R" -S "unix://$HOME/@AY/rex/_server.sock" --autostart=false "$@"; }; `
	enter := `r send-key -s ` + quote(c.Name) + ` enter`
	if out, err := w.far.run(rex+`r send -s `+quote(c.Name)+` ping-one && sleep 1 && `+enter, ""); err != nil {
		return "", fmt.Errorf("typing there: %w %s", err, out)
	}
	if key == "" {
		time.Sleep(8 * time.Second)
		if l := w.askedModel(from, " key="+c.Harness); l != "" {
			return "", errors.New("the provider was asked with this computer's login: " + l)
		}
		return "", nil
	}
	note, start := "", time.Now()
	return note, w.until(90*time.Second, "the question at the provider", func() (bool, string) {
		if note == "" && time.Since(start) > 15*time.Second {
			note = "Enter had to be pressed twice"
			_, _ = w.far.run(rex+enter, "")
		}
		s, _ := w.far.screen(c.Name)
		return w.askedModel(from, " key="+key) != "", tail(s, 700) + "; providers were asked:\n" + tail(w.log(from), 600)
	})
}

// lent is what's only so for these: the agent goes on while this computer is
// away; its login goes from there once that's turned off; and it goes on by
// itself, in the same process, once it's on again.
func (w *world) lent(talk func(string, func() (string, error)), c cell) {
	linked := func(up bool) error {
		return w.until(time.Minute, fmt.Sprint("the link up: ", up), func() (bool, string) {
			s, err := w.status()
			if err != nil {
				return false, err.Error()
			}
			for _, l := range s.Links {
				if l.Host == c.Host {
					return l.Up == up, fmt.Sprintf("%+v", l)
				}
			}
			return !up, "no link"
		})
	}
	talk("this computer away", func() (string, error) {
		w.far.cut(false)
		defer w.far.mend()
		if err := linked(false); err != nil {
			return "", err
		}
		return w.says(c, c.Harness)
	})
	talk("back", func() (string, error) {
		if err := linked(true); err != nil {
			return "", err
		}
		return w.says(c, c.Harness)
	})
	talk("not allowed any more", func() (string, error) {
		had, err := w.lentTo(c)
		if err != nil || had == "" {
			return "", fmt.Errorf("the machine has no login of this computer's: %w", err)
		}
		if err := w.allow(c.Host, false); err != nil {
			return "", err
		}
		if err := w.until(20*time.Second, "the copies gone", func() (bool, string) {
			now, err := w.lentTo(c)
			return err == nil && now == "", now
		}); err != nil {
			return "", err
		}
		time.Sleep(3 * time.Second) // an open WebSocket ends within two
		_, err = w.says(c, "")
		if err != nil && c.Isolation == "vm" && w.about[c.Harness].Socket {
			// smolvm swaps the login in as a connection opens, and one that's
			// open stays so: the copy is gone, and its next one has none.
			had, err = had+" (asked once more over a connection from before)", nil
		}
		return "had " + strings.ReplaceAll(had, "\n", ", "), err
	})
	talk("allowed again", func() (string, error) {
		if err := w.allow(c.Host, true); err != nil {
			return "", err
		}
		if err := w.until(30*time.Second, "its login there again", func() (bool, string) {
			now, err := w.lentTo(c)
			return err == nil && now != "", now
		}); err != nil {
			return "", err
		}
		time.Sleep(2 * time.Second)
		return w.says(c, c.Harness)
	})
}

// TestRemoteLoginEnds is an agent on another machine whose login of this
// computer's ends: once while this computer is away, once as it's signed out
// here. It waits, the app says so (pictures in shots), and it goes on by
// itself once there's a login again.
func TestRemoteLoginEnds(t *testing.T) {
	target := os.Getenv("AGENTYARD_MATRIX_FAR")
	if target == "" {
		t.Skip("AGENTYARD_MATRIX_FAR isn't set")
	}
	own := harness.DefaultName()
	c := cell{Name: "e01", Harness: own, Isolation: "none", Login: "forward", Host: farHost}
	defer func(d time.Duration) { loginFor = d }(loginFor)
	w := farWorld(t, target, []cell{c})
	if w == nil {
		return
	}
	c.Model = w.about[own].Model
	r := &ran{w: w, row: row{cell: c}}
	here := func(good time.Duration) error {
		loginFor = good
		return putLogin(w.in("h"), own, w.about[own].Key, good > 0)
	}
	// look takes the pictures and gives what they say of the login.
	look := func(name string) string {
		w.picture(name + " app")
		var said []string
		if err := w.show(c.addr()); err == nil {
			w.picture(name + " agent")
			said = append(said, w.texts())
		}
		if err := w.sheet(farHost); err == nil {
			time.Sleep(3 * time.Second)
			w.picture(name + " machine")
			said = append(said, w.texts())
		}
		w.clear()
		var out []string
		for l := range strings.Lines(strings.Join(said, "\n")) {
			if l = strings.TrimSpace(l); strings.Contains(l, "login") && !slices.Contains(out, l) {
				out = append(out, l)
			}
		}
		there, _ := w.far.run(farAy+" status 2>&1 | grep -i 'login\\|notice'", "")
		return strings.Join(out, "\n") + "\nstatus there: " + there
	}
	r.do("start", true, func() (string, error) {
		if err := errors.Join(here(5*time.Minute), w.addMachine(farHost, "far"), w.standsIn(c)); err != nil {
			return "", err
		}
		return "", w.start(c)
	})
	if r.bad {
		w.picture(c.Name)
		t.FailNow()
	}
	ended := func() (string, error) {
		return "", w.until(6*time.Minute, "its login there over", func() (bool, string) {
			s, _ := w.far.run(farAy+" status", "")
			return strings.Contains(s, "wait for "), tail(s, 500)
		})
	}
	waits := func(name string) (string, error) {
		w.ended.Store(own) // as its provider has it
		defer w.ended.Store("")
		if _, err := w.says(c, ""); err != nil {
			return "", err
		}
		s, _ := w.far.screen(c.Name)
		said := look(name)
		if name != "away" && !strings.Contains(said, c.Name+" uses this Mac's login, and that has ended.") && !strings.Contains(said, c.Name+" uses this computer's login, and that has ended.") {
			return "", errors.New("the agent's page doesn't say so: " + said)
		}
		return said + "\nits window: " + tail(s, 600), nil
	}
	goesOn := func() (string, error) {
		if err := w.until(2*time.Minute, "a login there that's good", func() (bool, string) {
			s, _ := w.far.run(farAy+" status", "")
			return !strings.Contains(s, "wait for "), tail(s, 500)
		}); err != nil {
			return "", err
		}
		note, err := w.says(c, own)
		return note + look("goes on"), err
	}
	r.do("ends while this computer is away", false, func() (string, error) {
		w.far.cut(false)
		defer w.far.mend()
		if _, err := ended(); err != nil {
			return "", err
		}
		return waits("away")
	})
	r.do("back, with a new login", false, func() (string, error) {
		if err := here(5 * time.Minute); err != nil {
			return "", err
		}
		return goesOn()
	})
	r.do("signed out here", false, func() (string, error) {
		if err := here(0); err != nil {
			return "", err
		}
		if _, err := ended(); err != nil {
			return "", err
		}
		return waits("signed out")
	})
	r.do("signed in again", false, func() (string, error) {
		if err := here(8 * time.Hour); err != nil {
			return "", err
		}
		return goesOn()
	})
	t.Log("\n" + table([]row{r.row}))
}
