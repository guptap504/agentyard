package versions

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	neturl "net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/guptap504/agentyard/internal/driver/rex"
	"github.com/guptap504/agentyard/internal/rexhome"
	"github.com/guptap504/agentyard/internal/sys"
)

// tryFor is how long trying a version may take: far more than it needs.
const tryFor = 6 * time.Minute

// tryNote is in this home while a version is tried: the folder made for it,
// for a daemon that finds what one before it couldn't clear away.
const tryNote = "check.dir"

// Try runs agentyard guest check, exe, on program bin of the Tool name, in a
// process and a home folder of its own, and returns what it found and what
// it said on the way. An error means that it couldn't be tried.
func Try(ctx context.Context, home, exe, name, bin string, more ...string) (res Result, said string, err error) {
	Sweep(ctx, home)
	base := ""
	if runtime.GOOS != "windows" {
		base = "/tmp" // its sockets' paths have to be short
	}
	dir, err := os.MkdirTemp(base, "aycheck-")
	if err != nil {
		return res, "", err
	}
	if d, err := filepath.EvalSymlinks(dir); err == nil {
		dir = d
	}
	note := filepath.Join(home, "runtime", tryNote)
	if err := errors.Join(os.MkdirAll(filepath.Dir(note), 0o755), os.WriteFile(note, []byte(dir), 0o600)); err != nil {
		os.RemoveAll(dir)
		return res, "", err
	}
	defer func() { Sweep(context.WithoutCancel(ctx), home) }()

	ctx, cancel := context.WithTimeoutCause(ctx, tryFor, fmt.Errorf("it took more than %s", tryFor))
	defer cancel()
	cmd := sys.CommandContext(ctx, exe, append([]string{"guest", "check", name, bin}, more...)...)
	cmd.Dir, cmd.Env = dir, tryEnv(dir, os.Environ())
	var out, log bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &log
	in, err := cmd.StdinPipe() // it ends when this does, however this ends
	if err != nil {
		return res, "", err
	}
	defer in.Close()
	cmd.Cancel = func() error { return in.Close() } // and then has a while to end its agent
	cmd.WaitDelay = 30 * time.Second
	err = cmd.Run()
	said = log.String()
	if err != nil {
		if cause := context.Cause(ctx); cause != nil {
			err = cause
		} else if l := strings.TrimSpace(said); l != "" {
			err = errors.New(l[strings.LastIndexByte(l, '\n')+1:])
		}
		return res, said, err
	}
	if err := json.Unmarshal(out.Bytes(), &res); err != nil {
		return res, said, fmt.Errorf("the check's answer: %w", err)
	}
	return res, said, nil
}

// Sweep ends and removes what a try left in this home, one whose daemon was
// killed too.
func Sweep(ctx context.Context, home string) {
	note := filepath.Join(home, "runtime", tryNote)
	b, err := os.ReadFile(note)
	if err != nil {
		return
	}
	dir := string(b)
	if !strings.HasPrefix(filepath.Base(dir), "aycheck-") || !filepath.IsAbs(dir) {
		_ = os.Remove(note)
		return
	}
	if at := filepath.Join(dir, "a"); dirExists(at) {
		ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
		_, _ = rex.New(rex.WithServer(rexhome.Server(at, ""))).Own(at).StopAll(ctx) // its agent ends with it
	}
	for _, t := range tools {
		if t.End != nil {
			t.End(ctx, dir)
		}
	}
	for range 20 { // Windows keeps a running program's files a moment longer
		if err = os.RemoveAll(dir); err == nil {
			_ = os.Remove(note)
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func dirExists(p string) bool { fi, err := os.Stat(p); return err == nil && fi.IsDir() }

// passed are the variables of this process that a try gets: what a program
// needs to run here, and nothing of the user's (keys, logins, config homes).
var passed = []string{"PATH", "LANG", "TZ", "USER", "LOGNAME", "SHELL", "TMPDIR", "LD_LIBRARY_PATH",
	"USERNAME", "USERDOMAIN", "COMPUTERNAME", "SYSTEMROOT", "SYSTEMDRIVE", "WINDIR", "COMSPEC", "PATHEXT", "TEMP", "TMP", "OS",
	"PROCESSOR_ARCHITECTURE", "PROCESSOR_IDENTIFIER", "NUMBER_OF_PROCESSORS", "PROGRAMFILES", "PROGRAMFILES(X86)", "PROGRAMW6432",
	"COMMONPROGRAMFILES", "PROGRAMDATA", "ALLUSERSPROFILE", "PUBLIC", "PSMODULEPATH"}

func tryEnv(dir string, env []string) []string {
	out := []string{"HOME=" + dir, EnvCheckHome + "=" + dir, "TERM=xterm-256color"}
	if runtime.GOOS == "windows" {
		out = append(out, "USERPROFILE="+dir, "APPDATA="+filepath.Join(dir, "AppData", "Roaming"), "LOCALAPPDATA="+filepath.Join(dir, "AppData", "Local"))
	}
	for _, kv := range env {
		k, _, _ := strings.Cut(kv, "=")
		if u := strings.ToUpper(k); slices.Contains(passed, u) || strings.HasPrefix(u, "LC_") {
			out = append(out, kv)
		}
	}
	return out
}

// Fetch gets a publisher's page, with nothing about this machine or its
// user but what any download shows.
func Fetch(ctx context.Context, url string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "agentyard")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		if e, ok := errors.AsType[*neturl.Error](err); ok {
			err = e.Err
		}
		return nil, fmt.Errorf("can't reach %s: %w", req.URL.Host, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, &StatusError{Host: req.URL.Host, Status: resp.Status}
	}
	const most = 32 << 20 // CEF's list is 11 MB, two of them sent
	b, err := io.ReadAll(io.LimitReader(resp.Body, most+1))
	if err == nil && len(b) > most {
		err = fmt.Errorf("%s's answer is too long", req.URL.Host)
	}
	return b, err
}

// StatusError is a publisher's answer that isn't the page.
type StatusError struct{ Host, Status string }

func (e *StatusError) Error() string { return e.Host + " answered " + e.Status }
