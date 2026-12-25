package matrix

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/harness"
)

// TestSettings changes an agent's settings by clicks, one after another, and
// checks each outside the app after a restart: when it runs, its harness,
// its login, and with AGENTYARD_MATRIX_VM=1 its isolation, hosts and ports.
// Then the always-on agents after agentyard was stopped, and an orchestrator.
func TestSettings(t *testing.T) {
	w := newWorld(t, []string{mate, "s1", "s2", "lead"})
	vms := os.Getenv("AGENTYARD_MATRIX_VM") != ""
	w.vms = vms
	w.open()
	own, other := harness.DefaultName(), "" // the default, and one that needs no more than a key
	for _, h := range harness.Names() {
		if h != own && w.about[h].Model != "" && w.about[h].SilentOn != goos {
			other = h
		}
	}
	c := cell{Name: "s1", Harness: own, Isolation: "none", Login: "api_key", Model: w.about[own].Model}
	for _, x := range []cell{{Name: mate, Harness: own, Isolation: "none", Login: "api_key"}, c} {
		if err := w.start(x); err != nil {
			w.picture(x.Name)
			t.Fatal(err)
		}
	}
	dir := w.in("w", c.Name)
	r := &ran{w: w, row: row{cell: c}}
	r.row.Name = "settings"

	r.do("resident", false, func() (string, error) {
		if err := w.changes(c, func(in string) error { return w.choose(want{Role: "popUpButton", Label: "Runs", In: in}, "Always on") }); err != nil {
			return "", err
		}
		return "", w.entryHas(c.Name, "lifecycle: resident")
	})
	r.do("harness", false, func() (string, error) {
		next := c
		next.Harness, next.Model = other, w.about[other].Model
		w.logins(own, other)
		if err := w.changes(next, func(in string) error {
			if err := w.choose(want{Role: "popUpButton", Label: "Agent", In: in}, harnessLabel(other)); err != nil {
				return err
			}
			if err := w.fill(want{Role: "comboBox", Label: "Model", In: in}, next.Model); err != nil {
				return err
			}
			return w.isolationAndLogin(next, in)
		}); err != nil {
			return "", err
		}
		if err := w.runsStill(c, dir); err != nil { // nothing changes before the restart
			return "", err
		}
		c = next
		return other, w.again(c, dir, 5*time.Minute)
	})
	r.do("login", false, func() (string, error) {
		next := c
		next.Login = "reuse"
		if err := w.changes(next, func(in string) error { return w.isolationAndLogin(next, in) }); err != nil {
			return "", err
		}
		c = next
		if err := w.again(c, dir, 5*time.Minute); err != nil {
			return "", err
		}
		return w.asksAs(c)
	})
	if vms {
		r.do("isolation, hosts and ports", false, func() (string, error) {
			next := c
			next.Isolation, next.Memory = "vm", "2048"
			if err := w.changes(next, func(in string) error {
				if err := w.isolationAndLogin(next, in); err != nil {
					return err
				}
				if err := w.click(want{Role: "tab", Label: "Access", In: in}); err != nil {
					return err
				}
				for label, v := range map[string]string{"Allowed hosts": "one.example.com", "Ports": "18080:8080"} {
					if err := w.click(want{Role: "textField", Label: label, In: in}); err != nil {
						return err
					}
					if err := w.c.Input(map[string]any{"type": "text", "text": v}); err != nil {
						return err
					}
					if err := w.c.Key("Enter"); err != nil {
						return err
					}
				}
				if err := w.click(want{Role: "tab", Label: "Advanced", In: in}); err != nil {
					return err
				}
				return w.fill(want{Role: "comboBox", Label: "Memory", In: in}, next.Memory)
			}); err != nil {
				return "", err
			}
			if err := w.runsStill(c, dir); err != nil {
				return "", err
			}
			c = next
			w.pass.Store(true)
			defer w.pass.Store(false)
			if err := w.again(c, dir, 25*time.Minute); err != nil {
				return "", err
			}
			b, _ := os.ReadFile(w.in("m", "e2e-vm"))
			if !strings.Contains(string(b), "--allow-host one.example.com\n") {
				return "", errors.New("its VM wasn't given the host: " + tail(string(b), 400))
			}
			return "port 18080 answers from the VM", w.port(c, 18080, 8080, true)
		})
		r.do("no isolation again", false, func() (string, error) {
			next := c
			next.Isolation = "none"
			if err := w.changes(next, func(in string) error { return w.isolationAndLogin(next, in) }); err != nil {
				return "", err
			}
			c = next
			if err := w.again(c, dir, 5*time.Minute); err != nil {
				return "", err
			}
			if x, err := w.vm(c); err != nil || x.State == "running" {
				return "", fmt.Errorf("its VM %s is %s %v", x.Name, x.State, err)
			}
			return "", w.port(c, 18080, 8080, false)
		})
	}
	r.do("residents after a stop", true, func() (string, error) {
		if err := w.stopAll(); err != nil {
			return "", err
		}
		w.c.Close()
		w.nothingRuns()
		w.open()
		if err := w.palettePick("Start the always-on agents"); err != nil {
			return "", err
		}
		if _, err := w.ready(c, 3*time.Minute); err != nil {
			return "", err
		}
		if x, err := w.card(mate); err != nil || x.State != "stopped" {
			return "", fmt.Errorf("%s runs on demand, and is %s %v", mate, x.State, err)
		}
		return c.Name + " runs, " + mate + " (on demand) doesn't", nil
	})
	r.do("on demand", false, func() (string, error) { // a task starts it
		if _, err := w.ay("send", mate, "say hello"); err != nil {
			return "", err
		}
		return w.ready(cell{Name: mate, Harness: own}, 3*time.Minute)
	})
	r.do("orchestrator", false, func() (string, error) { return w.orchestrator(c) })
	t.Log("\n" + table([]row{r.row}))
}

// changes opens an agent's settings, does what's asked there and saves.
func (w *world) changes(c cell, do func(in string) error) error {
	const sheet = "Agent settings"
	if err := w.palette(c.addr(), "Settings "+c.addr()); err != nil {
		return err
	}
	if _, err := w.find(want{Role: "button", Label: "Save", In: sheet}, 20*time.Second); err != nil {
		return err
	}
	if err := do(sheet); err != nil {
		return err
	}
	if err := w.click(want{Role: "button", Label: "Save", In: sheet}); err != nil {
		return errors.Join(err, errors.New(w.said()))
	}
	return w.gone(want{Role: "dialog", Label: sheet}, 20*time.Second)
}

// entryHas says whether an agent's entry in mesh.yaml has these lines.
func (w *world) entryHas(name string, lines ...string) error {
	b, _ := os.ReadFile(w.in("m", "mesh.yaml"))
	_, entry, _ := strings.Cut(string(b), "\n  "+name+":")
	for _, l := range lines {
		if !strings.Contains(entry, l) {
			return fmt.Errorf("no %q in its entry:\n%s", l, tail(entry, 600))
		}
	}
	return nil
}

// runsStill checks that saving restarted nothing.
func (w *world) runsStill(c cell, dir string) error {
	was, err := w.pids(c, dir)
	if err != nil || len(was) == 0 {
		return fmt.Errorf("%s has no process %v", c.Name, err)
	}
	time.Sleep(3 * time.Second)
	now, err := w.pids(c, dir)
	if err != nil || !overlap(was, now) {
		return fmt.Errorf("saving restarted it: %v, now %v %v", was, now, err)
	}
	return nil
}

// again restarts an agent by clicks and checks that it is what was chosen.
func (w *world) again(c cell, dir string, long time.Duration) error {
	was, err := w.pids(c, dir)
	if err != nil {
		return err
	}
	if marker := w.in("h", ".has-"+c.Harness); c.Isolation == "none" && !exists(marker) {
		w.pass.Store(true)
		defer w.pass.Store(false)
	}
	_ = os.WriteFile(w.in("t", "answer"), []byte("0"), 0o600) // "Restart with a new VM?", if it asks
	defer os.Remove(w.in("t", "answer"))
	if err := w.palette(c.addr(), "Restart "+c.addr()); err != nil {
		w.clear()
		if err2 := w.palette(c.addr(), "Restart with a new VM "+c.addr()); err2 != nil {
			return errors.Join(err, err2)
		}
	}
	if err := w.until(long, "another process", func() (bool, string) {
		now, err := w.pids(c, dir)
		card, _ := w.card(c.Name)
		if card.StartError != "" {
			return true, ""
		}
		return err == nil && len(now) > 0 && !overlap(was, now), fmt.Sprint("was ", was, ", is ", now)
	}); err != nil {
		return err
	}
	if _, err := w.ready(c, long); err != nil {
		return err
	}
	if err := w.inMesh(c, dir); err != nil {
		return err
	}
	if _, err := w.isolated(c, dir); err != nil {
		return err
	}
	if _, err := w.noKey(c); err != nil {
		return err
	}
	_, err = w.hello(c)
	return err
}

// asksAs is the login and model of the agent's last question.
func (w *world) asksAs(c cell) (string, error) {
	line := ""
	for l := range strings.Lines(w.log(0)) {
		if strings.Contains(l, " MODEL ") && strings.Contains(l, " key="+c.Harness) {
			line = l
		}
	}
	key := field(line, "key")
	if want := map[bool]string{true: c.Harness + ".api", false: c.Harness}[c.Login == "api_key"]; key != want {
		return "", fmt.Errorf("it asked with %q, not %q: %s", key, want, line)
	}
	return "login " + key, nil
}

// port serves a word on a port in the agent's VM and asks for it here.
func (w *world) port(c cell, host, guest int, open bool) error {
	if open {
		if _, err := w.inBox(c, fmt.Sprintf(`cd /tmp && echo from-the-vm > word && (command -v python3 >/dev/null && (setsid python3 -m http.server %[1]d >/dev/null 2>&1 &) || (setsid perl -MIO::Socket::INET -e '$s=IO::Socket::INET->new(LocalPort=>%[1]d,Listen=>5,ReuseAddr=>1) or die $!; while($c=$s->accept){my $x=<$c>; print $c "HTTP/1.0 200 OK\r\n\r\nfrom-the-vm\n"; close $c}' >/dev/null 2>&1 &)); sleep 1`, guest)); err != nil {
			return err
		}
	}
	client := &http.Client{Timeout: 3 * time.Second, Transport: &http.Transport{Proxy: nil}}
	return w.until(20*time.Second, fmt.Sprintf("port %d open: %v", host, open), func() (bool, string) {
		res, err := client.Get(fmt.Sprintf("http://127.0.0.1:%d/word", host))
		if err != nil {
			return !open, err.Error()
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return open && strings.Contains(string(b), "from-the-vm"), tail(string(b), 100)
	})
}

// orchestrator adds one by clicks that coordinates c. It never runs without
// isolation, so where there's none (or no VM is asked for) the form must
// offer no such thing.
func (w *world) orchestrator(c cell) (string, error) {
	const form = "Add an orchestrator"
	if err := w.palettePick("Add an orchestrator…"); err != nil {
		return "", err
	}
	defer w.clear()
	if err := w.click(want{Role: "checkBox", Label: c.Name, In: form}); err != nil {
		return "", err
	}
	if err := w.fill(want{Role: "textField", Label: "Name", In: form}, "lead"); err != nil {
		return "", err
	}
	if err := w.choose(want{Role: "popUpButton", Label: "Agent", In: form}, harnessLabel(harness.DefaultName())); err != nil {
		return "", err
	}
	nodes, err := w.c.Tree()
	if err != nil {
		return "", err
	}
	if n, ok := see(nodes, want{Role: "radio", Label: isolations["none"], In: "Isolation"}); ok && !n.Is("disabled") {
		return "", errors.New("it offers no isolation for an orchestrator")
	}
	if !w.vms {
		return "it can't run without isolation, and the form doesn't offer that; not added (AGENTYARD_MATRIX_VM isn't set)", nil
	}
	if err := w.click(want{Role: "button", Label: "Add and start", In: form}); err != nil {
		return "", errors.Join(err, errors.New(w.said()))
	}
	if err := w.gone(want{Role: "dialog", Label: form}, 30*time.Second); err != nil {
		return "", err
	}
	b, _ := os.ReadFile(w.in("m", "mesh.yaml"))
	if !strings.Contains(string(b), "lead:") || !strings.Contains(string(b), "coordinates:") {
		return "", errors.New("mesh.yaml has no orchestrator:\n" + tail(string(b), 600))
	}
	w.pass.Store(true)
	defer w.pass.Store(false)
	l := cell{Name: "lead", Harness: harness.DefaultName(), Isolation: "vm"}
	if _, err := w.ready(l, 25*time.Minute); err != nil {
		return "", err
	}
	if _, err := w.isolated(l, ""); err != nil {
		return "", err
	}
	if _, err := w.hello(l); err != nil {
		return "", err
	}
	if err := w.palette("lead", "Stop lead"); err != nil {
		return "", err
	}
	return "in a VM, answers", w.becomes("lead", time.Minute, "stopped")
}
