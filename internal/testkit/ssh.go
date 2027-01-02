package testkit

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// SSHGit has git reach the repositories in a folder, which it gives, as if each
// server had them: git@host:acme/x.git and ssh://git@host/acme/x.git are acme/x.git in it. What ssh would say
// instead is in the file says there, if that exists.
func SSHGit(t testing.TB) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in for ssh is a shell script")
	}
	root := t.TempDir()
	// What git runs is the last argument: git-upload-pack 'acme/x.git'.
	script := `#!/bin/sh
echo "$*" >> "` + root + `/asked"
if [ -f "` + root + `/says" ]; then cat "` + root + `/says" >&2; exit 255; fi
for last; do :; done
case " $* " in *" -G "*) exit 0;; esac
cd "` + root + `" && eval "$(printf %s "$last" | sed "s#'/#'#")"
`
	ssh := filepath.Join(root, "ssh")
	if err := os.WriteFile(ssh, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_SSH_COMMAND", ssh)
	return root
}

// Publish makes files the branch published of the repository at in root, whose
// one commit is another each time, as the job that publishes does.
func Publish(t testing.TB, root, at string, files map[string]string) {
	t.Helper()
	work := t.TempDir()
	for name, text := range files {
		p := filepath.Join(work, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	PublishDir(t, root, at, work)
}

// PublishDir is Publish of what's in the folder work.
func PublishDir(t testing.TB, root, at, work string) {
	t.Helper()
	bare := filepath.Join(root, at)
	if err := os.MkdirAll(bare, 0o755); err != nil {
		t.Fatal(err)
	}
	Git(t, bare, "init", "--bare", "--quiet")
	Git(t, work, "init", "--quiet", "--initial-branch=published")
	Git(t, work, "add", "-A")
	Git(t, work, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "--quiet", "-m", "published")
	Git(t, work, "push", "--quiet", "--force", bare, "published")
}
