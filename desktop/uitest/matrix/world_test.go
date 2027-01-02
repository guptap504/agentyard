package matrix

import (
	"cmp"
	"context"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/x509roots/fallback/bundle"

	"github.com/guptap504/agentyard/desktop/uitest/auto"
	"github.com/guptap504/agentyard/internal/harness"
	_ "github.com/guptap504/agentyard/internal/harness/all"
	"github.com/guptap504/agentyard/internal/harness/mockmodel/front"
)

// world is a computer of the test's own on this one: a home, an agentyard
// home, an app folder and a PATH with nothing of the user's in them, the
// stand-in for every model provider, and the app.
type world struct {
	t     *testing.T
	dir   string // short: agents' sockets are under it
	bin   string // agentyard, an end-to-end build
	app   string // the app, one too
	front *front.Front
	at    string      // the stand-in's address
	pass  atomic.Bool // hosts to download from may be reached
	vms   bool        // a VM was asked for
	boxes string      // the container engine's address, "" for none
	shown bool        // the system's own windows and notifications, not MyGo's fake desktop
	about map[string]about
	c     *auto.Client
	cmd   *exec.Cmd
	exit  chan error
	s     *sampler                  // nil: nothing is measured
	seen  map[string]map[int]string // an agent's processes, by PID: when each started
	far   *far                      // another machine, nil for none
	dirs  map[string]string         // folders that aren't in dir by their name: another machine's
	ended atomic.Value              // the login (its key's name) providers refuse as ended
	real  bool                      // TestRealHello: the user's own logins and the real providers
	dry   bool                      // its rehearsal: made-up ones in a home of its own, and the stand-in
}

// downloads are the hosts that agentyard fetches programs from, open only
// while a harness is installed. No model is asked there.
var downloads = []string{"claude.ai", "downloads.claude.ai", "storage.googleapis.com", "github.com", "objects.githubusercontent.com",
	"release-assets.githubusercontent.com", "registry.npmjs.org", "nodejs.org", "pkgs.superlogical.com", "dl.superlogical.com", "blob.superlogical.com"}

// ask is a question of a harness.
type ask struct {
	Sees string
	Keys []string
	// Chosen is what the window shows once all but the last key did their
	// work, a regular expression: the answer that Enter gives.
	Chosen string
	// Person: it's for somebody to answer, and no test does.
	Person bool
}

// about is what the test knows of a harness (testdata/logins/<name>).
type about struct {
	Socket bool   // it keeps a WebSocket to its model open
	Key    string // its login on this computer, a fake one
	API    string // the key of its API key mode
	Model  string // one to choose; "" to leave it at the default
	// Asks are what it asks in its window before it's ready, and the keys
	// that answer.
	Asks []ask
	// Menus are commands that open a menu in its window.
	Menus []string
	// Env is what the login adds to the user's environment: a harness whose
	// key is a variable has its login there.
	Env map[string]string
	// ReuseNotOn is a system whose login can't be faked in files, and Why.
	ReuseNotOn string `json:"reuse_not_on"`
	// Unsigned is what its window shows when it runs with no login at all.
	Unsigned []string
	How      string // what the app says of signing in, before the first prompt
	// SilentOn is a system where it starts but can't reach the stand-in,
	// because of the test and not agentyard.
	SilentOn string `json:"silent_on"`
	Why      string
}

func (w *world) in(p ...string) string {
	if d := w.dirs[p[0]]; d != "" {
		return filepath.Join(append([]string{d}, p[1:]...)...)
	}
	return filepath.Join(append([]string{w.dir}, p...)...)
}

func exe(name string) string {
	if runtime.GOOS == "windows" {
		return name + ".exe"
	}
	return name
}

// newWorld makes one in $AGENTYARD_MATRIX_DIR, where harnesses that were
// installed by an earlier run are still there. Everything else starts anew.
func newWorld(t *testing.T, names []string) *world {
	t.Helper()
	app, bin, dir := os.Getenv("AGENTYARD_MATRIX_APP"), os.Getenv("AGENTYARD_MATRIX_BIN"), os.Getenv("AGENTYARD_MATRIX_DIR")
	if app == "" || bin == "" || dir == "" {
		t.Skip("AGENTYARD_MATRIX_APP, _BIN and _DIR aren't set (see the package's doc comment)")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	dir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	if home, _ := os.UserHomeDir(); dir == home || strings.Contains(filepath.ToSlash(dir)+"/", "/.agentyard/") {
		t.Fatalf("%s is the user's own", dir)
	}
	w := &world{t: t, dir: dir, bin: bin, app: app, about: map[string]about{}, seen: map[string]map[int]string{}, real: t.Name() == realHello, dry: os.Getenv(realHelloVar) == "dry"}
	if out, err := w.command(bin, "status", "--json").Output(); err == nil && strings.Contains(string(out), `"daemon_running":true`) {
		t.Fatal("a daemon of an earlier run is still there: ", w.in("m"))
	}
	if err := w.unlink(); err != nil {
		t.Fatal(err)
	}
	old := []string{"m", "v", "a", "t", "w", "p"}
	if forMonkey() > 0 {
		old = append(old, "h", "b") // with real harnesses of an earlier run
	}
	for _, d := range old {
		if err := removeAll(w.in(d)); err != nil {
			t.Fatal(err)
		}
	}
	_ = os.RemoveAll(w.in("shots"))
	for _, d := range []string{"h", "m", "v", "a", "t", "b", "w", "p", "shots"} {
		if err := os.MkdirAll(w.in(d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	keys := map[string]string{}
	for _, h := range harness.Names() {
		b, err := os.ReadFile(filepath.Join("testdata", "logins", h, "about.json"))
		if err != nil {
			t.Fatalf("a harness without a fake login (testdata/logins/%s): %v", h, err)
		}
		var a about
		if err := json.Unmarshal(b, &a); err != nil {
			t.Fatal(err)
		}
		w.about[h] = a
		keys[a.Key], keys[a.API] = h, h+".api"
		w.put(w.in("p", "key."+h), a.API+"\n")
	}
	w.put(w.in("h", ".gitconfig"), "[user]\n\tname = Test\n\temail = test@example.com\n[init]\n\tdefaultBranch = main\n[core]\n\tfsmonitor = false\n") // whose daemon would stay on Windows
	for _, h := range harness.Names() {                                                                                                                // what somebody who has used it before has, login or not
		base := filepath.Join("testdata", "logins", h, "base")
		if _, err := os.Stat(base); err == nil && !w.real {
			if err := putFiles(base, w.in("h"), "", true); err != nil {
				t.Fatal(err)
			}
		}
	}
	w.stubs()
	if forMonkey() > 0 {
		w.echoOnly()
	}
	if w.real {
		w.realLogins()
	}

	w.front = &front.Front{Dir: w.in("p"), Keys: keys, Peers: names, Placeholder: w.secretOf, Ended: func(name string) bool { e, _ := w.ended.Load().(string); return e != "" && e == name }, Pass: func(host string) bool { return w.pass.Load() && slices.Contains(downloads, host) }}
	if err := w.front.Start(); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:"+cmp.Or(os.Getenv("AGENTYARD_MATRIX_PORT"), "0"))
	if err != nil {
		t.Fatal(err)
	}
	go w.front.Serve(ln)
	w.at = ln.Addr().String()
	t.Cleanup(func() { ln.Close() })
	w.bundle()
	t.Cleanup(w.end)
	return w
}

func (w *world) put(file, text string) {
	w.t.Helper()
	if err := errors.Join(os.MkdirAll(filepath.Dir(file), 0o755), os.WriteFile(file, []byte(text), 0o600)); err != nil {
		w.t.Fatal(err)
	}
}

// bundle is the roots programs here trust: the system's and the stand-in's.
func (w *world) bundle() {
	var all []byte
	for _, f := range []string{"/etc/ssl/certs/ca-certificates.crt", "/etc/pki/tls/certs/ca-bundle.crt", "/etc/ssl/cert.pem"} {
		if b, err := os.ReadFile(f); err == nil {
			all = append(b, '\n')
			break
		}
	}
	if len(all) == 0 { // Windows keeps them in no file: Mozilla's
		for r := range bundle.Roots() {
			all = append(all, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: r.Certificate})...)
		}
	}
	b, err := os.ReadFile(w.in("p", "ca.pem"))
	if err != nil {
		w.t.Fatal(err)
	}
	w.put(w.in("p", "roots.pem"), string(append(all, b...)))
}

// stubs fills the PATH's first folder: the programs that would reach the
// user's own things (the Keychain, launchd, ssh) are this test binary, which
// says no or keeps to the test's folder (TestMain); rex and smolvm are the
// ones on this machine, which agentyard else downloads.
func (w *world) stubs() {
	self, err := os.Executable()
	if err != nil {
		w.t.Fatal(err)
	}
	link := func(to, name string) {
		at := w.in("b", exe(name))
		_ = os.Remove(at)
		if os.Symlink(to, at) == nil || os.Link(to, at) == nil { // Windows has links for few
			return
		}
		if err := copyFile(to, at); err != nil { // another disk
			w.t.Fatal(err)
		}
	}
	for _, n := range stubbed {
		link(self, n)
	}
	_ = os.Remove(w.in("b", exe("gh")))
	if w.real {
		link(self, "gh")
		w.noRenewal()
	}
	for _, n := range []string{"rex", "smolvm", "git"} { // git: one that isn't the system's
		if p, err := exec.LookPath(n); err == nil {
			link(p, n)
		}
	}
}

func copyFile(from, to string) error {
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(to, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o755)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	return errors.Join(err, out.Close())
}

func removeAll(dir string) error {
	_ = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error { // some are kept read-only
		if err == nil && d.IsDir() {
			_ = os.Chmod(p, 0o700)
		}
		return nil
	})
	return os.RemoveAll(dir)
}

// noContainers keeps agentyard from the computer's own Docker and Podman,
// which it finds without a PATH, and which may run what somebody needs:
// nothing answers there.
var noContainers = map[string]string{"DOCKER_HOST": "tcp://127.0.0.1:1", "CONTAINER_HOST": "tcp://127.0.0.1:1"}

// env is all that a program here is started with.
func (w *world) env() []string {
	e := map[string]string{
		"HOME": w.in("h"), "TMPDIR": w.in("t"), "USER": "matrix", "LOGNAME": "matrix", "SHELL": "/bin/sh", "TERM": "xterm-256color", "LANG": "en_US.UTF-8",
		"PATH":           w.in("b") + string(os.PathListSeparator) + systemPath,
		"AGENTYARD_HOME": w.in("m"), "SMOLVM_DATA_DIR": w.in("v"), "AGENTYARD_APP_DIR": w.in("a"), "AGENTYARD_BIN": w.bin,
		"AGENTYARD_E2E_DESKTOP": "fake", "AGENTYARD_E2E_ANSWER": w.in("t", "answer"), "AGENTYARD_E2E_MEMORY": w.in("shots"),
		"MYGO_AUTOMATION": w.in("a.sock"),
	}
	if w.shown {
		e["AGENTYARD_E2E_DESKTOP"], e["AGENTYARD_E2E_MEMORY"] = "", "" // which counts the fake one's dialogs
		e["AGENTYARD_E2E_FOCUS"] = "1"
	}
	maps.Copy(e, noContainers)
	if w.boxes != "" {
		e["DOCKER_HOST"] = w.boxes
	}
	maps.Copy(e, w.providers())
	maps.Copy(e, w.realEnv())
	systemEnv(e, w.in("h"))
	var out []string
	for k, v := range e {
		if v != "" {
			out = append(out, k+"="+v)
		}
	}
	return out
}

// command runs a program in this world: fenced off, where the system can,
// from the Keychain, the user's own files and the internet.
func (w *world) command(name string, args ...string) *exec.Cmd {
	argv := w.fence(append([]string{name}, args...))
	c := exec.Command(argv[0], argv[1:]...)
	c.Env, c.Dir = w.env(), w.dir
	return c
}

// ay runs an agentyard command.
func (w *world) ay(args ...string) (string, error) {
	c := w.command(w.bin, args...)
	c.WaitDelay = time.Second
	var out, bad strings.Builder
	c.Stdout, c.Stderr = &out, &bad
	if err := c.Start(); err != nil {
		return "", err
	}
	stop := time.AfterFunc(2*time.Minute, func() { _ = c.Process.Kill() })
	defer stop.Stop()
	if err := c.Wait(); err != nil {
		return out.String(), fmt.Errorf("agentyard %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(bad.String()))
	}
	return out.String(), nil
}

// open starts the app and waits until it answers.
func (w *world) open() {
	w.t.Helper()
	log, err := os.OpenFile(w.in("a", "app.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		w.t.Fatal(err)
	}
	defer log.Close()
	if !exists(w.in("m", "runtime", "bin", exe("rex"))) {
		w.pass.Store(true) // the app fetches its own Rex as it starts; until start has an agent ready
	}
	_ = os.Remove(w.in("a.sock"))
	w.cmd = w.command(w.app)
	w.cmd.Stdout, w.cmd.Stderr = log, log
	if err := w.cmd.Start(); err != nil {
		w.t.Fatal(err)
	}
	w.exit = make(chan error, 1)
	go func(c *exec.Cmd, exit chan error) { exit <- c.Wait() }(w.cmd, w.exit)
	for end := time.Now().Add(time.Minute); ; time.Sleep(100 * time.Millisecond) {
		if c, err := auto.Dial(w.in("a.sock")); err == nil {
			w.c = c
			if _, err := c.Tree(); err == nil {
				w.sampled()
				return
			}
			c.Close()
		}
		if time.Now().After(end) {
			b, _ := os.ReadFile(w.in("a", "app.log"))
			w.t.Fatalf("the app doesn't answer:\n%s", b)
		}
	}
}

// end stops what the test started: the app, then the agents, the daemon and
// its Rex server.
func (w *world) end() {
	quit := false
	if w.c != nil {
		if err := w.stopAll(); err != nil {
			w.t.Errorf("Stop agentyard… by clicks: %v", err)
		} else {
			quit = true
			w.t.Log("Stop agentyard… by clicks: ok, the app quit")
		}
		w.c.Close()
	}
	if !quit && w.cmd != nil && w.cmd.Process != nil {
		_ = w.cmd.Process.Signal(os.Interrupt)
		select {
		case <-w.exit:
		case <-time.After(10 * time.Second):
			_ = w.cmd.Process.Kill()
			<-w.exit
		}
	}
	if !quit {
		if out, err := w.ay("down"); err != nil {
			w.t.Errorf("agentyard down: %v %s", err, out)
		}
	}
	if quit { // by itself, before anything else here tidies up
		w.nothingRuns()
	}
	if w.far != nil {
		w.far.end()
	}
}

// stopAll is "Stop agentyard…" as a person does it: the app quits after it.
func (w *world) stopAll() error {
	w.clear()
	if err := w.palettePick("Stop agentyard…"); err != nil {
		return err
	}
	if err := w.click(want{Role: "button", Label: "Stop agentyard", In: "Stop agentyard?"}); err != nil {
		return err
	}
	select {
	case <-w.exit:
		return nil
	case <-time.After(2 * time.Minute):
		return errors.New("the app is still there after 2 minutes: " + w.said())
	}
}

// nothingRuns fails the test for a program of the test's folder that's still
// there after the app stopped agentyard: a daemon, Rex, an agent, a VM or an
// ssh tunnel.
func (w *world) nothingRuns() {
	sep := string(os.PathSeparator)
	ours := func(c string) bool { // not another folder whose name starts like these
		for _, d := range []string{w.in("m"), w.in("v")} {
			if strings.Contains(c+" ", d+sep) || strings.Contains(c+" ", d+" ") {
				return true
			}
		}
		return false
	}
	err := w.until(15*time.Second, "nothing of agentyard's left running", func() (bool, string) {
		all, err := procs()
		if err != nil {
			return false, err.Error()
		}
		var left []string
		for _, p := range all {
			if strings.Contains(p.Command, " --manpath ") {
				continue // a new fish writes its completions once, beside what started it
			}
			if p.PID != os.Getpid() && p.Parent != os.Getpid() && ours(p.Command) {
				left = append(left, fmt.Sprintf("%d %s", p.PID, w.safe(p.Command, 160)))
			}
		}
		return len(left) == 0, strings.Join(left, "; ")
	})
	if err != nil {
		w.t.Error("after agentyard was stopped or killed: ", err)
	}
}

// logins puts the fake logins of these harnesses in the home, and takes the
// others' away.
func (w *world) logins(names ...string) {
	w.t.Helper()
	vars := map[string]string{}
	maps.Copy(vars, w.trust())
	for _, h := range harness.Names() {
		there := slices.Contains(names, h)
		if err := putLogin(w.in("h"), h, w.about[h].Key, there); err != nil {
			w.t.Fatal(err)
		}
		for k, v := range w.about[h].Env {
			if there {
				vars[k] = strings.ReplaceAll(v, "@KEY@", w.about[h].Key)
			}
		}
	}
	for at, text := range loginShell(vars) {
		w.put(w.in("h", at), text+w.echoShell(at))
	}
}

// trust has programs trust the stand-in, as at a company with its own
// certificate authority.
func (w *world) trust() map[string]string {
	return map[string]string{"NODE_USE_ENV_PROXY": "1", "NODE_EXTRA_CA_CERTS": w.in("p", "ca.pem"), "SSL_CERT_FILE": w.in("p", "roots.pem"), "CURL_CA_BUNDLE": w.in("p", "roots.pem")}
}

// providers is what has programs meet the stand-in: agentyard's own proxy,
// and whatever doesn't go through that, which it refuses unless it plays it.
func (w *world) providers() map[string]string {
	if w.real && !w.dry {
		return map[string]string{}
	}
	e := w.trust()
	maps.Copy(e, map[string]string{
		"AGENTYARD_E2E_PROVIDERS": w.at, "AGENTYARD_E2E_CA": w.in("p", "ca.pem"),
		"HTTPS_PROXY": "http://" + w.at, "https_proxy": "http://" + w.at, "HTTP_PROXY": "http://" + w.at, "http_proxy": "http://" + w.at,
		"NO_PROXY": "127.0.0.1,localhost,::1", "no_proxy": "127.0.0.1,localhost,::1",
	})
	return e
}

// loginShell is the startup files that set vars for whichever shell the
// account has: agents get their environment from it, and Rex passes on little
// of what it was started with.
func loginShell(vars map[string]string) map[string]string {
	var sh, fish strings.Builder
	for _, k := range slices.Sorted(maps.Keys(vars)) {
		fmt.Fprintf(&sh, "export %s='%s'\n", k, vars[k])
		fmt.Fprintf(&fish, "set -gx %s '%s'\n", k, vars[k])
	}
	return map[string]string{".profile": sh.String(), ".bash_profile": sh.String(), ".zshenv": sh.String(), ".config/fish/conf.d/matrix.fish": fish.String()}
}

// loginFor is how long a login that's put there is good for.
var loginFor = 8 * time.Hour

func putLogin(home, h, key string, there bool) error {
	return putFiles(filepath.Join("testdata", "logins", h, "home"), home, key, there)
}

// within fails unless at is really in home: no link on its way leads out,
// where the user's own login would be written over.
func within(home, at string) error {
	home, err := filepath.EvalSymlinks(home)
	if err != nil {
		return err
	}
	if i, err := os.Lstat(at); err == nil && i.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("%s is a link: it isn't written through", at)
	}
	for dir := filepath.Dir(at); ; dir = filepath.Dir(dir) {
		real, err := filepath.EvalSymlinks(dir)
		if os.IsNotExist(err) && dir != filepath.Dir(dir) {
			continue
		}
		if err != nil {
			return err
		}
		if real != home && !strings.HasPrefix(real, home+string(os.PathSeparator)) {
			return fmt.Errorf("%s is in %s, outside the test's home", at, real)
		}
		return nil
	}
}

// putFiles copies a tree into home, with key in it, or takes its files out.
func putFiles(from, home, key string, there bool) error {
	return filepath.WalkDir(from, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, _ := filepath.Rel(from, p)
		at := filepath.Join(home, rel)
		if err := within(home, at); err != nil {
			return err
		}
		if !there {
			if err := os.Remove(at); err != nil && !os.IsNotExist(err) {
				return err
			}
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		text := strings.NewReplacer("@KEY@", key, "@EXPIRES@", strconv.FormatInt(time.Now().Add(loginFor).UnixMilli(), 10)).Replace(string(b))
		return errors.Join(os.MkdirAll(filepath.Dir(at), 0o700), os.WriteFile(at, []byte(text), 0o600))
	})
}

// until waits for ok, or fails with what it last said.
func (w *world) until(long time.Duration, what string, ok func() (bool, string)) error {
	last := ""
	for end := time.Now().Add(long); ; time.Sleep(250 * time.Millisecond) {
		yes, now := ok()
		if yes {
			return nil
		}
		last = now
		if os.Remove(w.in("stop")) == nil {
			w.t.Fatalf("stopped by hand, waiting for %s: %s; the app says: %s", what, last, tail(w.texts(), 1500))
		}
		if time.Now().After(end) {
			return fmt.Errorf("%s: not after %v: %s", what, long, last)
		}
	}
}

var _ = context.Background
