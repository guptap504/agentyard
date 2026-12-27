package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"time"

	"github.com/guptap504/agentyard/internal/audit"
	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/creds"
	"github.com/guptap504/agentyard/internal/link"
	"github.com/guptap504/agentyard/internal/sys"
)

// Whose logins agents here use, when several computers forward theirs: for
// each harness, the first that had one, from then on. Another that links in
// changes nothing, also while the first is away and its login ends: it may
// be another account, which would be billed for agents nobody moved to it.
// It changes when a computer's user says so (useLogins), or when the one
// it was stops forwarding or is removed.

// config.LendersFile keeps it over restarts.
type lenders struct {
	// Computer is the one a user chose for every harness it has a login of
	// ("": none did).
	Computer string `json:"computer,omitempty"`
	// Of is each harness's.
	Of map[string]string `json:"of,omitempty"`
}

// withLenders runs do on what's kept, and keeps what it changed.
func (d *Daemon) withLenders(do func(l *lenders)) {
	m := d.Broker.Mesh()
	d.fwd.mu.Lock()
	defer d.fwd.mu.Unlock()
	file := filepath.Join(d.o.Dir, config.LendersFile)
	l := d.fwd.lenders
	if l == nil {
		l = &lenders{}
		if b, err := sys.ReadAtomic(file); err == nil {
			_ = json.Unmarshal(b, l)
		}
		if l.Of == nil {
			l.Of = map[string]string{}
		}
		d.fwd.lenders = l
	}
	was, _ := json.Marshal(l)
	gone := func(name string) bool {
		on, said := d.fwd.from[name]
		return name != "" && (m.Host(name) == nil || said && !on)
	}
	if gone(l.Computer) {
		l.Computer = ""
	}
	maps.DeleteFunc(l.Of, func(_, name string) bool { return gone(name) })
	do(l)
	if is, _ := json.Marshal(l); string(is) != string(was) {
		if err := sys.WriteAtomic(file, append(is, '\n'), 0o600); err != nil {
			d.log.Warn("whose logins agents here use can't be kept", "file", file, "error", err.Error())
		}
	}
}

// lenderOf is the computer whose login of a harness agents here use, ""
// when none has been asked for one yet.
func (d *Daemon) lenderOf(harness string) (name string) {
	m := d.Broker.Mesh()
	d.withLenders(func(l *lenders) {
		if l.Of[harness] == "" && l.Computer == "" {
			// From before this was kept: the one whose login is here.
			for _, c := range creds.ForwardedCopies(d.o.Dir) {
				if on, said := d.fwd.from[c.Via]; c.Harness == harness && m.Host(c.Via) != nil && (on || !said) {
					l.Of[harness] = c.Via
				}
			}
		}
		name = l.Of[harness]
	})
	return name
}

// borrow asks for a login of a harness: the computer whose it is, or if
// that's none's yet the one the user chose, else the others in turn.
func (d *Daemon) borrow(ctx context.Context, p link.LoginParams) (link.LoginResult, string, error) {
	if d.links.Load() == nil { // the daemon is only starting: there's no mesh yet either
		return link.LoginResult{}, "", creds.ErrAway
	}
	of := d.lenderOf(p.Harness)
	if of == "" {
		first := ""
		d.withLenders(func(l *lenders) { first = l.Computer })
		r, from, err := d.askLogin(ctx, first, p)
		if first != "" && err != nil {
			if errors.Is(err, creds.ErrAway) {
				return r, "", awayFrom(first)
			}
			// Of a harness with several logins, it may have others: they
			// aren't mixed with another computer's.
			if l, _, lerr := d.askLogin(ctx, first, link.LoginParams{Harness: p.Harness, List: true}); lerr == nil && len(l.Accounts) > 0 {
				from = first
			} else if errors.Is(lerr, creds.ErrAway) {
				return r, "", awayFrom(first)
			} else {
				r, from, err = d.askLogin(ctx, "", p)
			}
		}
		if from == "" || err == nil && p.List && len(r.Accounts) == 0 {
			return r, from, err
		}
		if of = d.lend(p.Harness, from); of == from {
			return r, from, err
		} // another's meanwhile
	}
	r, from, err := d.askLogin(ctx, of, p)
	if errors.Is(err, creds.ErrAway) {
		err = awayFrom(of)
	}
	return r, from, err
}

func awayFrom(computer string) error {
	return fmt.Errorf("%w: agents here use %s's logins, and it isn't connected (to use another computer's, choose that in Machines on it, under Isolation and login)", creds.ErrAway, computer)
}

// lend has computer's login of a harness be the one agents here use, if
// that's none's yet, and returns whose it is.
func (d *Daemon) lend(harness, computer string) (of string) {
	took := false
	d.withLenders(func(l *lenders) {
		if took = l.Of[harness] == ""; took {
			l.Of[harness] = computer
		}
		of = l.Of[harness]
	})
	if took {
		d.log.Info("agents here use the "+harness+" login of "+computer+" from now on", "harness", harness, "computer", computer)
		time.AfterFunc(lateLogin, d.dropNotLent)
	}
	return of
}

// useLogins has agents here use computer's logins from now on, where it has
// one: what its user asked for on it.
func (d *Daemon) useLogins(computer string) error {
	d.fwd.mu.Lock()
	on, said := d.fwd.from[computer]
	d.fwd.mu.Unlock()
	if said && !on {
		return fmt.Errorf("%s doesn't let agents on %s use its logins: turn that on first", computer, d.Broker.Mesh().SelfName())
	}
	d.withLenders(func(l *lenders) { l.Computer, l.Of = computer, map[string]string{} })
	d.log.Info("agents here use the logins of "+computer+" from now on, as its user chose", "computer", computer)
	d.Broker.AuditEntry(audit.Entry{Kind: "logins_of", Detail: map[string]any{"computer": computer}})
	go func() { // it's asked over the link this came by
		d.lookAtForwarded()
		d.retryWaiting(d.ctx)
	}()
	return nil
}

// notLent is which copies aren't of the computer whose logins agents here
// use now: what's left of the one before.
func (d *Daemon) notLent() func(creds.ForwardedCopy) bool {
	var of map[string]string
	d.withLenders(func(l *lenders) { of = maps.Clone(l.Of) })
	return func(c creds.ForwardedCopy) bool { return of[c.Harness] != "" && of[c.Harness] != c.Via }
}

// dropNotLent deletes those, and has what the computer they use now does
// have, but nobody has asked it for yet, asked for.
func (d *Daemon) dropNotLent() {
	if d.ctx.Err() == nil && d.dropForwarded(d.notLent()) > 0 {
		d.lookAtForwarded()
	}
}

// loginsOf is, for asker, whose login of each harness agents here use: ""
// for its own.
func (d *Daemon) loginsOf(asker string) map[string]string {
	out := map[string]string{}
	d.withLenders(func(l *lenders) {
		for h, name := range l.Of {
			if name == asker {
				name = ""
			}
			out[h] = name
		}
	})
	return out
}

// lender names the computer whose logins of a harness ("": of any) agents
// here use, or would, in a space, and says whether it lets them.
func (d *Daemon) lender(harness string) (name string, on bool) {
	d.withLenders(func(l *lenders) {
		if name = l.Of[harness]; name == "" {
			name = l.Computer
		}
		if name != "" {
			on = true // or it would have been forgotten
			return
		}
		names := slices.Sorted(maps.Keys(d.fwd.from))
		for _, n := range names {
			if d.fwd.from[n] {
				name, on = n, true
				return
			}
		}
		if len(names) > 0 {
			name = names[0]
			return
		}
		name, on = "your own computer", true
	})
	return name, on
}
