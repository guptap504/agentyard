package layer

import (
	"bytes"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
)

// The curl of a build against a server that cuts a download off halfway.
func TestDownloadsAreTriedAgain(t *testing.T) {
	real, err := exec.LookPath("curl")
	if err != nil || runtime.GOOS == "windows" {
		t.Skip("no curl")
	}
	body := strings.Repeat("0123456789", 20000)
	var mu sync.Mutex
	hits := map[string]int{}
	count := func(k string) int { mu.Lock(); defer mu.Unlock(); return hits[k] }
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		hits[r.Method+r.URL.Path]++
		n := hits[r.Method+r.URL.Path]
		mu.Unlock()
		cut := func() {
			w.Header().Set("Content-Length", "200000")
			_, _ = w.Write([]byte(body[:70000]))
			w.(http.Flusher).Flush()
			c, _, _ := w.(http.Hijacker).Hijack()
			_ = c.(*net.TCPConn).SetLinger(0)
			c.Close()
		}
		switch {
		case r.URL.Path == "/gone":
			http.NotFound(w, r)
		case r.URL.Path == "/never", r.URL.Path == "/twice" && n <= 2:
			cut()
		case r.URL.Path == "/busy" && n == 1, r.Method == "POST":
			http.Error(w, "busy", http.StatusServiceUnavailable)
		default:
			_, _ = w.Write([]byte(body))
		}
	}))
	defer srv.Close()
	dir := t.TempDir()
	script := filepath.Join(dir, "curl")
	if err := os.WriteFile(script, []byte("#!/bin/sh\ncurl="+real+"\n"+retryCurl), 0o755); err != nil {
		t.Fatal(err)
	}
	run := func(sh string) (out, errOut string, err error) {
		c := exec.Command("sh", "-c", sh)
		c.Dir = dir
		c.Env = append(os.Environ(), "U="+srv.URL, "PATH="+dir+":"+os.Getenv("PATH"), "AGENTYARD_RETRY_WAITS=0 0 0", "TMPDIR="+t.TempDir())
		var o, e bytes.Buffer
		c.Stdout, c.Stderr = &o, &e
		err = c.Run()
		if left, _ := os.ReadDir(c.Env[len(c.Env)-1][len("TMPDIR="):]); len(left) > 0 {
			t.Errorf("%s left %v", sh, left)
		}
		return o.String(), e.String(), err
	}
	// A pipe gets the whole of it, once.
	if out, e, err := run("curl -fsSL $U/twice | cat"); err != nil || out != body || count("GET/twice") != 3 {
		t.Errorf("cut off twice: %d bytes, %d tries, %v\n%s", len(out), count("GET/twice"), err, e)
	}
	if _, e, err := run("curl -fsSL -o f $U/busy"); err != nil || count("GET/busy") != 2 {
		t.Errorf("busy: %v\n%s", err, e)
	} else if b, _ := os.ReadFile(filepath.Join(dir, "f")); string(b) != body {
		t.Errorf("busy: %d bytes", len(b))
	}
	out, e, err := run("curl -fsSL '" + strings.Replace(srv.URL, "://", "://me:secret@", 1) + "/never?token=secret'")
	if err == nil || out != "" || count("GET/never") != 4 {
		t.Errorf("never: %d bytes, %d tries, %v", len(out), count("GET/never"), err)
	}
	last := e[strings.LastIndex(strings.TrimSpace(e), "\n")+1:]
	if got := FailedDownload(last); !strings.HasPrefix(got, "couldn't download "+srv.URL+"/never (4 tries): curl: (") || strings.Contains(e, "secret") {
		t.Errorf("never says %q of\n%s", got, e)
	}
	// Not there is not there: asked for once.
	if _, e, err := run("curl -fsSL $U/gone"); err == nil || count("GET/gone") != 1 || !strings.Contains(e, DownloadFailed+srv.URL+"/gone: curl: (22)") {
		t.Errorf("gone: %d tries, %v\n%s", count("GET/gone"), err, e)
	}
	// What sends something runs as it is.
	for i, args := range []string{"-d x", "-sSXPOST", "--data-raw x", "-F a=b"} {
		if _, _, err := run("curl -f " + args + " $U/post"); err == nil || count("POST/post") != i+1 {
			t.Errorf("curl %s: %d tries in all, %v", args, count("POST/post"), err)
		}
	}
}
