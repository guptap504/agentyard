package vcs

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/guptap504/agentyard/internal/checkpoint"
	"github.com/guptap504/agentyard/internal/gitsafe"
)

// The real Git LFS, set up as its own installer does it (git lfs install):
// the pane, a checkpoint and its undo see files, never pointers.
func TestRealLFS(t *testing.T) {
	if _, err := exec.LookPath("git-lfs"); err != nil {
		t.Skip("no Git LFS here")
	}
	ctx := context.Background()
	home := filepath.Dir(you(t))
	run(t, home, "lfs", "install", "--skip-repo")
	dir := repo(t)
	big, bin := strings.Repeat("big\x00\xff", 50000), filepath.Join(dir, "a.bin")
	r := open(t, dir)
	write(t, filepath.Join(dir, ".gitattributes"), "*.bin filter=lfs diff=lfs merge=lfs -text\n")
	write(t, bin, big)
	if err := r.Stage(ctx, []string{"a.bin", ".gitattributes"}); err != nil {
		t.Fatal(err)
	}
	if err := r.Commit(ctx, "big", false); err != nil {
		t.Fatal(err)
	}
	if p := run(t, dir, "cat-file", "-p", "HEAD:a.bin"); !strings.HasPrefix(p, "version https://git-lfs") {
		t.Fatalf("committed %.60q, not a pointer", p)
	}
	if st := must(r.Status(ctx)); len(st.Files) != 0 {
		t.Errorf("status after the commit: %+v", st.Files)
	}
	is := func(when, want string) {
		t.Helper()
		if b, _ := os.ReadFile(bin); string(b) != want {
			t.Errorf("%s: a.bin is %d bytes: %.60q", when, len(b), b)
		}
	}
	if _, err := (checkpoint.Git{}).Checkpoint(ctx, dir, "t-1"); err != nil {
		t.Fatal(err)
	}
	write(t, bin, "small\n")
	if err := r.Stage(ctx, []string{"a.bin"}); err != nil {
		t.Fatal(err)
	}
	if err := r.Commit(ctx, "small", false); err != nil {
		t.Fatal(err)
	}
	if _, err := (checkpoint.Git{}).Restore(ctx, dir, "t-1"); err != nil {
		t.Fatal(err)
	}
	is("undone", big)
	write(t, bin, "edited\n")
	if err := r.Discard(ctx, []string{"a.bin"}); err != nil {
		t.Fatal(err)
	}
	is("discarded", big)
	if err := r.Switch(ctx, "other", true); err != nil {
		t.Fatal(err)
	}
	write(t, bin, "other\n")
	if err := r.Stage(ctx, []string{"a.bin"}); err != nil {
		t.Fatal(err)
	}
	if err := r.Commit(ctx, "other", false); err != nil {
		t.Fatal(err)
	}
	if err := r.Switch(ctx, "main", false); err != nil {
		t.Fatal(err)
	}
	is("switched back", big)
	tree := filepath.Join(t.TempDir(), "tree") // a linked worktree has the same files
	run(t, dir, "worktree", "add", "-q", "-b", "side", tree)
	write(t, filepath.Join(tree, "a.bin"), "edited\n")
	if err := open(t, tree).Discard(ctx, []string{"a.bin"}); err != nil {
		t.Error(err)
	}
	if b, _ := os.ReadFile(filepath.Join(tree, "a.bin")); string(b) != big {
		t.Errorf("discarded in a worktree: %.60q", b)
	}

	// No hook runs here, so a push would leave the files behind: it's refused
	// until they're there, also from a folder below the repo's.
	remote := filepath.Join(t.TempDir(), "remote.git")
	run(t, dir, "init", "-q", "--bare", remote)
	run(t, dir, "remote", "add", "origin", remote)
	for _, d := range []string{dir, filepath.Join(dir, "sub")} {
		if err := open(t, d).Push(ctx); err == nil || !strings.Contains(err.Error(), "a.bin is in Git LFS") {
			t.Errorf("push from %s: %v", d, err)
		}
	}
	run(t, dir, "lfs", "install") // the hook
	run(t, dir, "push", "-q", "origin", "main")
	write(t, filepath.Join(dir, "a.txt"), "more\n")
	if err := r.Stage(ctx, []string{"a.txt"}); err != nil {
		t.Fatal(err)
	}
	if err := r.Commit(ctx, "text", false); err != nil {
		t.Fatal(err)
	}
	if err := r.Push(ctx); err != nil {
		t.Errorf("a push with no new LFS file: %v", err)
	}
	clone := filepath.Join(t.TempDir(), "clone")
	run(t, home, "clone", "-q", remote, clone)
	if b, _ := os.ReadFile(filepath.Join(clone, "a.bin")); string(b) != big {
		t.Errorf("cloned: a.bin is %d bytes: %.60q", len(b), b)
	}

	// Pulled, a file comes from the remote.
	write(t, filepath.Join(clone, "a.bin"), "theirs\n")
	run(t, clone, "commit", "-qam", "theirs")
	run(t, clone, "push", "-q")
	if err := r.Pull(ctx); err != nil {
		t.Fatal(err)
	}
	is("pulled", "theirs\n")
}

// lfsHost is a Git LFS server with one file, and what it was asked, each with
// the login it came with. It says no to who has none.
func lfsHost(t *testing.T, body string) (url string, asked func() []string) {
	t.Helper()
	var mu sync.Mutex
	var log []string
	var s *httptest.Server
	s = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		user, pass, _ := q.BasicAuth()
		mu.Lock()
		log = append(log, strings.TrimSpace(q.Method+" "+q.URL.Path+" "+user+" "+pass))
		mu.Unlock()
		if q.Method == "GET" {
			io.WriteString(w, body)
			return
		}
		if user == "" {
			w.Header().Set("WWW-Authenticate", "Basic realm=x")
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		var in struct{ Objects []map[string]any }
		json.NewDecoder(q.Body).Decode(&in)
		for _, o := range in.Objects {
			o["authenticated"] = true
			o["actions"] = map[string]any{"download": map[string]any{"href": s.URL + "/file"}}
		}
		w.Header().Set("Content-Type", "application/vnd.git-lfs+json")
		json.NewEncoder(w).Encode(map[string]any{"transfer": "basic", "objects": in.Objects})
	}))
	t.Cleanup(s.Close)
	return s.URL, func() []string {
		mu.Lock()
		defer mu.Unlock()
		was := log
		log = nil
		return was
	}
}

// pointTo commits a pointer to body at path, as an agent can write one, with
// nothing of the file here.
func pointTo(t *testing.T, dir, path, body string) {
	t.Helper()
	write(t, filepath.Join(dir, "p"), fmt.Sprintf("version https://git-lfs.github.com/spec/v1\noid sha256:%x\nsize %d\n", sha256.Sum256([]byte(body)), len(body)))
	id := run(t, dir, "hash-object", "-w", "--no-filters", "p")
	os.Remove(filepath.Join(dir, "p"))
	run(t, dir, "update-index", "--add", "--cacheinfo", "100644,"+id+","+path)
	run(t, dir, "commit", "-qm", "point to "+path)
}

// Where Git LFS gets a file is the project's to say (.lfsconfig), so
// discarding a change or switching a branch asks nobody, whatever it says:
// your login for the server stays here, and a file of another repo there.
func TestLFSAsksNobody(t *testing.T) {
	if _, err := exec.LookPath("git-lfs"); err != nil {
		t.Skip("no Git LFS here")
	}
	ctx := context.Background()
	const secret = "another repo's file"
	url, asked := lfsHost(t, secret)
	home := filepath.Dir(you(t))
	write(t, filepath.Join(home, "logins"), strings.Replace(url, "://", "://me:fake-login@", 1)+"\n")
	run(t, home, "config", "--global", "credential.helper", "store --file="+filepath.ToSlash(filepath.Join(home, "logins")))
	run(t, home, "lfs", "install", "--skip-repo")
	other := repo(t)
	write(t, filepath.Join(other, ".gitattributes"), "*.bin filter=lfs\n")
	write(t, filepath.Join(other, "s.bin"), secret)
	run(t, other, "add", ".")
	run(t, other, "commit", "-qm", "secret")

	for name, c := range map[string]struct{ config, remote string }{
		"a server":            {"[lfs]\n\turl = " + url + "/evil\n", ""},
		"a remote's server":   {"[remote \"origin\"]\n\tlfsurl = " + url + "/evil\n", "https://example.invalid/x.git"},
		"another repo here":   {"[lfs]\n\turl = file://" + filepath.ToSlash(other) + "\n", ""},
		"the remote's server": {"", url + "/x.git"},
	} {
		t.Run(name, func(t *testing.T) {
			dir := repo(t)
			if c.remote != "" {
				run(t, dir, "remote", "add", "origin", c.remote)
			}
			write(t, filepath.Join(dir, ".gitattributes"), "*.bin filter=lfs diff=lfs merge=lfs -text\n")
			if c.config != "" {
				write(t, filepath.Join(dir, ".lfsconfig"), c.config)
			}
			run(t, dir, "add", ".")
			run(t, dir, "commit", "-qm", "config")
			run(t, dir, "branch", "without")
			pointTo(t, dir, "a.bin", secret)
			bin := filepath.Join(dir, "a.bin")
			write(t, bin, "mine\n")
			r := open(t, dir)
			if err := r.Discard(ctx, []string{"a.bin"}); err == nil || !strings.Contains(err.Error(), "a.bin is in Git LFS") {
				t.Errorf("discard: %v", err)
			}
			if b, _ := os.ReadFile(bin); string(b) != "mine\n" {
				t.Errorf("a refused discard left %q", b)
			}
			// Nor does git itself, past those checks.
			if _, err := r.gitPaths(ctx, trustedFilters(ctx), []string{"a.bin"}, append([]string{"restore", "--worktree"}, fromStdin...)...); err == nil {
				b, _ := os.ReadFile(bin)
				t.Errorf("restored %q", b)
			}
			if err := r.Switch(ctx, "without", false); err != nil {
				t.Errorf("switch to a branch without it: %v", err)
			}
			if err := r.Switch(ctx, "main", false); err == nil || !strings.Contains(err.Error(), "a.bin is in Git LFS") {
				t.Errorf("switch: %v", err)
			}
			// The attributes may be the folder's alone.
			run(t, dir, "rm", "-q", "--cached", ".gitattributes")
			run(t, dir, "commit", "-qm", "attributes gone")
			run(t, dir, "branch", "-D", "main")
			pointTo(t, dir, "b.bin", secret)
			run(t, dir, "branch", "main")
			run(t, dir, "update-index", "--force-remove", "b.bin")
			run(t, dir, "commit", "-qm", "b.bin gone")
			if err := r.Switch(ctx, "main", false); err == nil || !strings.Contains(err.Error(), "b.bin is in Git LFS") {
				t.Errorf("switch, by the folder's attributes: %v", err)
			}
			if got := asked(); len(got) > 0 {
				t.Errorf("asked %q", got)
			}
		})
	}
}

// A pull gets a file from where it pulls, with your login, or from where the
// .lfsconfig it brings says when that's the same host; from another, not.
func TestPullsLFSFromItsRemote(t *testing.T) {
	if _, err := exec.LookPath("git-lfs"); err != nil {
		t.Skip("no Git LFS here")
	}
	ctx := context.Background()
	const body = "what's in it"
	url, asked := lfsHost(t, body)
	evil, askedEvil := lfsHost(t, body)
	home := filepath.Dir(you(t))
	var logins string
	for _, u := range []string{url, evil} {
		logins += strings.Replace(u, "://", "://me:fake-login@", 1) + "\n"
	}
	write(t, filepath.Join(home, "logins"), logins)
	run(t, home, "config", "--global", "credential.helper", "store --file="+filepath.ToSlash(filepath.Join(home, "logins")))
	run(t, home, "lfs", "install", "--skip-repo")

	for name, c := range map[string]struct{ config, path string }{
		"beside the repo": {"", "/x.git/info/lfs/objects/batch"},
		"the same host":   {url + "/own", "/own/objects/batch"},
		"another host":    {evil + "/evil", ""},
	} {
		t.Run(name, func(t *testing.T) {
			dir := repo(t)
			write(t, filepath.Join(dir, ".gitattributes"), "*.bin filter=lfs diff=lfs merge=lfs -text\n")
			run(t, dir, "add", ".")
			run(t, dir, "commit", "-qm", "attributes")
			run(t, dir, "branch", "theirs")
			run(t, dir, "switch", "-q", "theirs")
			if c.config != "" {
				write(t, filepath.Join(dir, ".lfsconfig"), "[lfs]\n\turl = "+c.config+"\n")
				run(t, dir, "add", ".")
				run(t, dir, "commit", "-qm", "config")
			}
			pointTo(t, dir, "a.bin", body)
			run(t, dir, "-c", "filter.lfs.process=", "-c", "filter.lfs.smudge=", "-c", "filter.lfs.required=false", "switch", "-qf", "main")
			// What it pulls is here already; the address is the server's.
			run(t, dir, "remote", "add", "origin", url+"/x.git")
			server, local, err := open(t, dir).lfsServer(ctx, "main", "theirs")
			if c.path == "" {
				if err == nil || !strings.Contains(err.Error(), evil) {
					t.Errorf("server %q, %v", server, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			r := open(t, dir)
			if p, err := r.lfsMissing(ctx, "HEAD...theirs", nil); err != nil || p != "a.bin" {
				t.Fatalf("missing: %q, %v", p, err)
			}
			if _, err := r.gitOut(ctx, append(yourLogin(ctx), gitsafe.LFS(ctx, server, local)...), []string{gitsafe.Sync}, "merge", "-q", "theirs"); err != nil {
				t.Fatal(err)
			}
			if b, _ := os.ReadFile(filepath.Join(dir, "a.bin")); string(b) != body {
				t.Errorf("merged: a.bin is %q", b)
			}
			if got := asked(); !slices.Contains(got, "POST "+c.path+" me fake-login") {
				t.Errorf("asked %q", got)
			}
		})
	}
	if got := askedEvil(); len(got) > 0 {
		t.Errorf("the other host was asked %q", got)
	}
}

func TestConnectsTo(t *testing.T) {
	for addr, want := range map[string]string{
		"https://me@Example.com:8443/x.git": "https example.com:8443",
		"ssh://git@example.com/x":           "ssh example.com",
		"git@example.com:x/y.git":           "ssh example.com",
		"file:///srv/x.git":                 "file ",
		"/srv/x.git":                        "file ",
		"../x:y":                            "file ",
		`C:\x.git`:                          "file ",
	} {
		if s, h := connectsTo(addr); s+" "+h != want {
			t.Errorf("%s: %s %s, want %s", addr, s, h, want)
		}
	}
}
