package pluginindex

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/guptap504/agentyard/internal/testkit"
)

func TestSSHAddresses(t *testing.T) {
	for at, want := range map[string][3]string{ // the host, its port, and how it's called
		"git@github.com:acme/plugins.git":          {"git@github.com", "", "git@github.com:acme/plugins"},
		"git@git.acme.example:~/plugins":           {"git@git.acme.example", "", "git@git.acme.example:~/plugins"},
		"ssh://git@git.acme.example:2222/a/b/c":    {"git@git.acme.example", "2222", "git@git.acme.example:2222/a/b/c"},
		"ssh://acme-git/plugins.git":               {"acme-git", "", "acme-git/plugins"},
		"ssh://git@github.com/acme/plugins.git":    {"git@github.com", "", "git@github.com/acme/plugins"},
		"ssh://-oProxyCommand=x/a":                 {},
		"-oProxyCommand=x@host:a":                  {},
		"git@-oProxyCommand=x:a":                   {},
		"git@host:-a":                              {},
		"git@host:a b":                             {},
		"git@host:a;rm":                            {},
		"git@host:$(x)":                            {},
		"ext::sh -c x":                             {},
		"ssh://git:secret@host/a":                  {},
		"host:a":                                   {},
		`C:\plugins`:                               {},
		"git@host:a\n--upload-pack=x":              {},
		"file://host/a":                            {},
		"https://git@github.com:acme/plugins.json": {},
	} {
		if got := IsSSH(at); got != (want[0] != "") {
			t.Errorf("%q: %v", at, got)
			continue
		}
		if want[0] == "" {
			continue
		}
		host, port := SSHHost(at)
		if got := [3]string{host, port, Called(at)}; got != want {
			t.Errorf("%q: %q", at, got)
		}
		if got, err := Tidy(at + "/"); err != nil || got != at {
			t.Errorf("%q is kept as %q %v", at, got, err)
		}
	}
}

func TestOverSSH(t *testing.T) {
	root, home := testkit.SSHGit(t), t.TempDir()
	const at = "git@git.acme.example:acme/plugins.git"
	asked := func() int {
		b, _ := os.ReadFile(filepath.Join(root, "asked"))
		return strings.Count(string(b), "git-upload-pack")
	}
	is := func(file, want string) {
		t.Helper()
		if b, err := Get(t.Context(), home, nil, at, file, 100); err != nil || string(b) != want {
			t.Errorf("%q: %q %v", file, b, err)
		}
	}
	wrong := func(file, want string) {
		t.Helper()
		if b, err := Get(t.Context(), home, nil, at, file, 100); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %q %v, want %q", file, b, err, want)
		}
	}
	testkit.Publish(t, root, "acme/plugins.git", map[string]string{"index.json": "one", "files/a.lua": "a1", "big": strings.Repeat("x", 101), "files/b b": "x"})
	is("files/a.lua", "a1") // also before the list
	is("", "one")
	n := asked()
	is("files/a.lua", "a1")
	if asked() != n {
		t.Error("a file that's here was asked for again")
	}
	wrong("big", "over")
	for _, no := range []string{"../index.json", "files/../index.json", "/etc/passwd", "files/b b", "-x", "files//a.lua", ":index.json"} {
		wrong(no, "is no file of it")
	}
	wrong("files/c.lua", "has no files/c.lua")

	// The branch is made anew each time, and a list that's newer is got.
	testkit.Publish(t, root, "acme/plugins.git", map[string]string{"index.json": "two", "files/c.lua": "c1"})
	is("files/a.lua", "a1") // of the list that's here
	is("files/c.lua", "c1") // which a newer one has
	is("", "two")
	b, err := os.ReadFile(filepath.Join(root, "asked"))
	if err != nil || !strings.Contains(string(b), "-o BatchMode=yes") {
		t.Errorf("ssh may ask something: %s %v", b, err)
	}

	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() { is("", "two") })
	}
	wg.Wait()

	// What's wrong is said in words, and what's here stays.
	says := func(s string) {
		if err := os.WriteFile(filepath.Join(root, "says"), []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for s, want := range map[string]string{
		"git@git.acme.example: Permission denied (publickey).":                                "didn't accept this machine's ssh key",
		"No ED25519 host key is known for git.acme.example.\nHost key verification failed.":   "run ssh -T git@git.acme.example once",
		"@ WARNING: REMOTE HOST IDENTIFICATION HAS CHANGED! @\nHost key verification failed.": "its key changed",
		"ssh: Could not resolve hostname git.acme.example: nodename nor servname provided":    "there's no server git.acme.example",
		"ERROR: Repository not found.":                                                        "no such repository",
		"ssh: connect to host git.acme.example port 22: Connection refused":                   "can't be reached now",
		"ssh: connect to host git.acme.example port 22: Operation timed out":                  "didn't answer in time",
		"something else": "something else",
	} {
		says(s)
		wrong("", want)
	}
	is("files/c.lua", "c1")
	if err := os.Remove(filepath.Join(root, "says")); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "acme/empty.git"), 0o755); err != nil {
		t.Fatal(err)
	}
	testkit.Git(t, filepath.Join(root, "acme/empty.git"), "init", "--bare", "--quiet")
	if _, err := Get(t.Context(), home, nil, "git@git.acme.example:acme/empty.git", "", 100); err == nil || !strings.Contains(err.Error(), "no branch named published") {
		t.Error(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := Get(ctx, home, nil, at, "", 100); err == nil {
		t.Error("it went on")
	}

	// With the repository goes what was got of it, once no kind has it.
	yes := func(string) error { return nil }
	for _, kind := range []string{Connector, Harness} {
		if err := AddRepo(home, kind, "ours", at, yes); err != nil {
			t.Fatal(err)
		}
	}
	for i, kind := range []string{Connector, Harness} {
		if err := DropRepo(home, kind, "ours", at); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(cloneOf(home, at)); (err == nil) != (i == 0) {
			t.Errorf("after the %s: %v", kind, err)
		}
	}
	t.Setenv("PATH", t.TempDir())
	wrong("", "has no git")
}
