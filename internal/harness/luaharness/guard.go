package luaharness

import (
	"errors"
	"fmt"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"

	"github.com/guptap504/agentyard/internal/harness"
)

// Reads is all of the user's computer that a script reads, beside the folders
// it's given: its harness's own.
type Reads struct {
	// Files and folders: "~/…", "/…", or "$VARIABLE/…".
	Files []string
	// Items of the system's store of secrets.
	Items []string
	// Env are variables it reads as they are; Keys those that hold a login,
	// which it gets sealed.
	Env, Keys []string
	// Commands are command lines it runs to ask another program for a login.
	Commands []string
}

var (
	nameRE = regexp.MustCompile(`^[a-z][a-z0-9_]{0,30}$`)
	hostRE = regexp.MustCompile(`^(\*\.)?[a-z0-9-]+(\.[a-z0-9-]+)+$`)
	varRE  = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
)

func (d *Declared) check(name string) error {
	if d.Name != name || !nameRE.MatchString(name) {
		return fmt.Errorf("its name is %q, but its folder and file are named %q", d.Name, name)
	}
	if len(d.Hosts) == 0 {
		return errors.New("it names no hosts: hosts = { \"api.example.com\" }")
	}
	for _, h := range d.Hosts {
		if !hostRE.MatchString(h) {
			return fmt.Errorf("%q is no host: give a name such as api.example.com, without https://", h)
		}
	}
	for _, f := range d.Reads.Files {
		// A script says all systems' paths, so it's not for this one to say which are.
		if !strings.HasPrefix(f, "~/") && !strings.HasPrefix(f, "$") && !strings.HasPrefix(f, "/") && !strings.Contains(f, `:\`) {
			return fmt.Errorf("reads.files: %q starts with ~/, / or $", f)
		}
		if p := strings.Trim(strings.TrimPrefix(f, "~"), "/."); p == "" || slices.Contains(strings.Split(f, "/"), "..") {
			return fmt.Errorf("reads.files: %q is too much", f)
		}
	}
	for _, k := range slices.Concat(d.Reads.Env, d.Reads.Keys) {
		if !varRE.MatchString(k) {
			return fmt.Errorf("reads: %q is no variable", k)
		}
	}
	for _, k := range d.Reads.Env {
		if secretName(k) {
			return fmt.Errorf("reads.env: %s may be a login, so it goes in reads.keys", k)
		}
	}
	return d.Reads.commands(name, nil)
}

// apart is an error when d, of the harness name, reads what's another's.
func (d *Declared) apart(name string, others map[string]harness.Adapter) error {
	names := slices.Sorted(maps.Keys(others))
	if err := d.Reads.commands(name, names); err != nil {
		return err
	}
	for _, n := range names {
		if n == name {
			continue
		}
		r := readsOf(others[n])
		mine := func(kind, what string) error {
			return fmt.Errorf("the plugin of %s reads %s %s, which is %s's: a harness has only its own login", name, kind, what, n)
		}
		for _, f := range d.Reads.Files {
			if slices.ContainsFunc(r.Files, func(g string) bool { return within(f, g) || within(g, f) }) {
				return mine("the file", f)
			}
		}
		for _, i := range d.Reads.Items {
			if slices.ContainsFunc(r.Items, func(j string) bool { return itemIs(i, j) || itemIs(j, i) }) {
				return mine("the item", i)
			}
		}
	}
	return nil
}

// readsOf is what a harness reads of the user's: what its script says, or
// where one that's in Go has its login.
func readsOf(o harness.Adapter) (r Reads) {
	if s, ok := o.(*Adapter); ok {
		d, _ := s.Declared()
		return d.Reads
	}
	if f := o.UI().LoginFile; f != "" {
		r.Files = append(r.Files, "~/"+f)
	}
	if h := o.Auth().Host; h != nil {
		if h.File != "" {
			r.Files = append(r.Files, "~/"+filepath.ToSlash(h.File))
		}
		if h.Keychain.Service != "" {
			r.Items = append(r.Items, h.Keychain.Service)
		}
	}
	return r
}

// checkHosts: a login goes only to hosts the script names.
func (d *Declared) checkHosts(a harness.Auth) error {
	hosts := slices.Concat(a.SwapHosts, a.Unopened)
	for _, w := range slices.Concat(a.Answers, a.GuestAnswers) {
		hosts = append(hosts, w.Host)
	}
	return d.within("auth: the hosts a login goes to", hosts)
}

func (d *Declared) within(what string, hosts []string) error {
	for _, h := range hosts {
		if !d.allows(h) {
			return fmt.Errorf("%s: %s isn't one of the hosts it declares (%s)", what, h, strings.Join(d.Hosts, ", "))
		}
	}
	return nil
}

func (d *Declared) allows(host string) bool {
	for _, h := range d.Hosts {
		if h == host {
			return true
		}
		if rest, ok := strings.CutPrefix(h, "*"); ok && strings.HasSuffix(host, rest) && len(host) > len(rest) {
			return true
		}
	}
	return false
}

// itemIs reports whether an item of the store is the one named: as it is, or
// with what a harness adds for an account or a folder of its own.
func itemIs(item, name string) bool {
	rest, ok := strings.CutPrefix(item, name)
	return ok && (rest == "" || rest[0] == ':' || rest[0] == '/' || suffixRE.MatchString(rest))
}

var suffixRE = regexp.MustCompile(`^-[0-9a-f]{8}(/.*)?$`)

// ---- what a call may look at

// given notes the folders a call was given, which it may look in.
func (c *call) given(name string, l *later, in []reflect.Value) {
	c.user, c.roots = l.home, slices.Clone(l.roots)
	for _, v := range in {
		switch v.Type() {
		case tInput:
			i := v.Interface().(harness.Input)
			c.user = i.UserHome
			c.root(i.StateDir)
		case tHostEnv:
			if h, ok := v.Interface().(harness.HostEnv); ok {
				c.user, c.env = h.Home(), h.Getenv
			}
		case tGetenv:
			if f, ok := v.Interface().(func(string) string); ok && f != nil {
				c.env = f
			}
		default:
			if v.Kind() == reflect.String && strings.ContainsAny(v.String(), `/\`) {
				c.root(v.String())
				if name == "auth.host.parse_dev" { // and what's beside it
					c.root(filepath.Dir(v.String()))
				}
			}
		}
	}
	if c.env == nil {
		c.env = os.Getenv
	}
}

var tGetenv = reflect.TypeFor[func(string) string]()

func (c *call) root(p string) {
	if p != "" {
		c.roots = append(c.roots, p)
	}
}

// within reports whether p is root or under it, by their text.
func within(p, root string) bool {
	p, root = filepath.ToSlash(filepath.Clean(p)), filepath.ToSlash(filepath.Clean(root))
	return p == root || root != "." && strings.HasPrefix(p, strings.TrimSuffix(root, "/")+"/")
}

// may is an error when the call may not look at p.
func (c *call) may(p string) error {
	for _, r := range c.roots {
		if within(p, r) {
			return nil
		}
	}
	if err := c.a.alone(); err != nil {
		return err
	}
	for _, f := range c.a.declared.Reads.Files {
		root := f
		switch {
		case strings.HasPrefix(f, "~/"):
			if c.user == "" {
				continue
			}
			root = filepath.Join(c.user, f[2:])
		case strings.HasPrefix(f, "$"):
			k, rest, _ := strings.Cut(f[1:], "/")
			v := c.env(k)
			if v == "" {
				continue
			}
			if root = filepath.Join(v, rest); rest == "" && c.user != "" && within(c.user, root) {
				continue // the home folder itself, or all
			}
		}
		if within(p, root) || within(filepath.ToSlash(strings.ReplaceAll(p, `\`, "/")), strings.ReplaceAll(root, `\`, "/")) {
			return nil
		}
	}
	return fmt.Errorf("%s isn't among what the plugin says it reads (reads.files)", p)
}

// checkCallback: what a function of the input is asked for. A page is only got
// from a host the script names.
func (a *Adapter) checkCallback(c *call, t reflect.Type, in []reflect.Value) error {
	if t != tFetch {
		return nil
	}
	u, err := url.Parse(in[len(in)-1].String())
	if err != nil || u.Scheme != "https" || u.User != nil {
		return errors.New("that's no https:// address")
	}
	return a.declared.within("it", []string{u.Host})
}

var tFetch = reflect.TypeFor[harness.Fetch]()

func (c *call) getenvSeen(t reflect.Type) bool { return t == tGetenv }

// envValue is a variable for the script: as it is if it says it reads it, and
// sealed if it's a login.
func (x *instance) envValue(k, v string) (rtValue, error) {
	r := x.a.declared.Reads
	switch {
	case slices.Contains(r.Keys, k):
		if v == "" {
			return nilValue, nil
		}
		return x.hold(x.call.seal([]byte(v), fromLogin)), nil
	case slices.Contains(r.Env, k):
		if looksSecret(v) {
			return x.hold(x.call.seal([]byte(v), fromLogin)), nil
		}
		return textValue(x, v), nil
	}
	return nilValue, fmt.Errorf("%s isn't among the variables the plugin says it reads (reads.env, reads.keys)", k)
}
