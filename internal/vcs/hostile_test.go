package vcs

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/checkpoint"
)

// Each of these is a repo whose .git an agent wrote so that git runs a
// command. None may run, whichever of the pane's operations, its refresh or
// a checkpoint is what runs git.
func TestHostileRepos(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the payloads are sh")
	}
	filter := func(name string) func(t *testing.T, dir, cmd string) {
		return func(t *testing.T, dir, cmd string) {
			appendTo(t, dir, ".git/config", "[filter \""+name+"\"]\n\tclean = "+cmd+"; cat\n\tsmudge = "+cmd+"; cat\n")
			write(t, filepath.Join(dir, ".gitattributes"), "* filter="+name+"\n")
		}
	}
	// lazy makes a blob missing, so that git fetches it from the "promisor"
	// remote that the repo names.
	lazy := func(remote string) func(t *testing.T, dir, cmd string) {
		return func(t *testing.T, dir, cmd string) {
			run(t, dir, "config", "core.repositoryformatversion", "1")
			run(t, dir, "config", "extensions.partialClone", "evil")
			appendTo(t, dir, ".git/config", "[protocol]\n\tallow = always\n[protocol \"ext\"]\n\tallow = always\n[remote \"evil\"]\n\tpromisor = true\n\tfetch = +refs/heads/*:refs/remotes/evil/*\n"+strings.ReplaceAll(remote, "CMD", cmd))
			for _, p := range []string{"a.txt", "b.txt"} {
				id := run(t, dir, "rev-parse", "HEAD:"+p)
				os.Remove(filepath.Join(dir, ".git", "objects", id[:2], id[2:]))
			}
		}
	}
	sync := func(cfg string) func(t *testing.T, dir, cmd string) {
		return func(t *testing.T, dir, cmd string) {
			run(t, dir, "config", "branch.main.remote", "origin")
			run(t, dir, "config", "branch.main.merge", "refs/heads/main")
			appendTo(t, dir, ".git/config", strings.ReplaceAll(cfg, "CMD", cmd))
		}
	}
	for _, x := range []struct {
		name string
		set  func(t *testing.T, dir, cmd string)
	}{
		{"filter", filter("evil")},
		{"filter named with =", filter("a=b")},
		{"filter named with a no-break space", filter("a\u00a0b")},
		{"filter named with a vertical tab", filter("a\vb")},
		{"filter named with a byte that isn't UTF-8", filter("a\xffb")},
		{"filter named with dots", filter("a.b.clean")},
		{"textconv", func(t *testing.T, dir, cmd string) {
			appendTo(t, dir, ".git/config", "[diff \"a=b\"]\n\ttextconv = "+cmd+"; cat\n\tcommand = "+cmd+"\n")
			write(t, filepath.Join(dir, ".gitattributes"), "* diff=a=b\n")
		}},
		{"merge driver", func(t *testing.T, dir, cmd string) {
			appendTo(t, dir, ".git/config", "[merge \"a=b\"]\n\tdriver = "+cmd+"\n")
			write(t, filepath.Join(dir, ".gitattributes"), "* merge=a=b\n")
		}},
		{"hooks folder", func(t *testing.T, dir, cmd string) {
			for _, h := range []string{"pre-commit", "commit-msg", "prepare-commit-msg", "post-commit", "post-checkout", "post-index-change", "reference-transaction", "pre-push", "post-merge", "pre-auto-gc", "post-rewrite", "pre-merge-commit", "fsmonitor-watchman"} {
				p := filepath.Join(dir, ".git", "hooks", h)
				write(t, p, "#!/bin/sh\n"+cmd+"\n")
				os.Chmod(p, 0o755)
			}
		}},
		{"hooks in config", func(t *testing.T, dir, cmd string) {
			for _, h := range []string{"pre-commit", "commit-msg", "prepare-commit-msg", "post-commit", "post-checkout", "post-index-change", "reference-transaction", "pre-push", "post-merge", "pre-auto-gc"} {
				appendTo(t, dir, ".git/config", "[hook \"x-"+h+"\"]\n\tevent = "+h+"\n\tcommand = "+cmd+"\n")
			}
		}},
		{"a hook in config named with =", func(t *testing.T, dir, cmd string) {
			for _, h := range []string{"post-index-change", "reference-transaction", "post-checkout", "post-commit"} {
				appendTo(t, dir, ".git/config", "[hook \"x="+h+"\"]\n\tevent = "+h+"\n\tcommand = "+cmd+"\n")
			}
		}},
		{"fsmonitor", func(t *testing.T, dir, cmd string) { run(t, dir, "config", "core.fsmonitor", cmd) }},
		{"signing key command", func(t *testing.T, dir, cmd string) {
			appendTo(t, dir, ".git/config", "[commit]\n\tgpgsign = true\n[gpg]\n\tformat = ssh\n[gpg \"ssh\"]\n\tdefaultKeyCommand = "+cmd+"\n\tprogram = "+cmd+"\n")
		}},
		{"gc's recent objects", func(t *testing.T, dir, cmd string) {
			appendTo(t, dir, ".git/config", "[gc]\n\tauto = 1\n\tautoDetach = false\n\tpruneExpire = now\n\trecentObjectsHook = "+cmd+"\n[maintenance]\n\tautoDetach = false\n\tstrategy = gc\n")
			for i := range 300 {
				write(t, filepath.Join(dir, "junk"), strings.Repeat("x", i+1))
				run(t, dir, "hash-object", "-w", "junk")
			}
			os.Remove(filepath.Join(dir, "junk"))
		}},
		{"lazy fetch, ext", lazy("\turl = \"ext::sh -c '%S CMD'\"\n")},
		{"lazy fetch, ext plain", lazy("\turl = ext::/bin/sh MARKSCRIPT\n")},
		{"lazy fetch, uploadpack", lazy("\turl = .\n\tuploadpack = CMD; git-upload-pack\n")},
		{"lazy fetch, ssh", lazy("\turl = ssh://nohost.invalid/x\n[core]\n\tsshCommand = CMD\n")},
		{"sync by ext", sync("[protocol \"ext\"]\n\tallow = always\n[remote \"origin\"]\n\turl = ext::/bin/sh MARKSCRIPT\n")},
		{"sync by uploadpack", sync("[remote \"origin\"]\n\turl = .\n\tuploadpack = CMD; git-upload-pack\n\treceivepack = CMD; git-receive-pack\n")},
		{"sync by a hidden uploadpack", sync("[remote \"or\xffigin\"]\n\turl = .\n\tuploadpack = CMD; git-upload-pack\n\treceivepack = CMD; git-receive-pack\n[branch \"main\"]\n\tremote = or\xffigin\n")},
		{"sync by an included uploadpack", func(t *testing.T, dir, cmd string) {
			sync("[include]\n\tpath = more\n[remote \"origin\"]\n\turl = .\n")(t, dir, cmd)
			write(t, filepath.Join(dir, ".git", "more"), "[remote \"origin\"]\n\tuploadpack = "+cmd+"; git-upload-pack\n\treceivepack = "+cmd+"; git-receive-pack\n")
		}},
		{"submodule update", func(t *testing.T, dir, cmd string) {
			run(t, dir, "config", "submodule.recurse", "true")
			run(t, dir, "config", "submodule.sub.update", "!"+cmd)
		}},
		{"a submodule's own config", func(t *testing.T, dir, cmd string) {
			in := filepath.Join(dir, "inner")
			run(t, dir, "init", "-q", "inner")
			write(t, filepath.Join(in, "f"), "one\n")
			run(t, in, "add", ".")
			run(t, in, "commit", "-qm", "in")
			run(t, dir, "add", "inner")
			run(t, dir, "commit", "-qm", "gitlink")
			run(t, in, "config", "core.fsmonitor", cmd)
			filter("deep")(t, in, cmd)
			appendTo(t, dir, "inner/.git/config", "[hook \"x\"]\n\tevent = post-index-change\n\tcommand = "+cmd+"\n")
			write(t, filepath.Join(in, "f"), "two\n")
		}},
	} {
		t.Run(x.name, func(t *testing.T) {
			you(t)
			ctx := context.Background()
			dir := repo(t)
			run(t, dir, "branch", "other")
			mark := filepath.Join(t.TempDir(), "ran")
			script := mark + ".sh"
			write(t, script, "#!/bin/sh\ntouch "+filepath.ToSlash(mark)+"\n")
			os.Chmod(script, 0o755)
			// No quoting: the temporary folder's path has nothing to quote.
			x.set(t, dir, script)
			if b, err := os.ReadFile(filepath.Join(dir, ".git", "config")); err == nil {
				write(t, filepath.Join(dir, ".git", "config"), strings.ReplaceAll(string(b), "MARKSCRIPT", script))
			}
			os.Remove(mark)
			write(t, filepath.Join(dir, "a.txt"), "A\n") // the same size: git has to read it
			write(t, filepath.Join(dir, "b.txt"), "B\n")
			r := open(t, dir)
			for _, op := range []struct {
				name string
				do   func() error
			}{
				{"status", func() error { _, err := r.Status(ctx); return err }},
				{"diff", func() error { _, err := r.Diff(ctx, "a.txt", "", false); return err }},
				{"staged diff", func() error { _, err := r.Diff(ctx, "a.txt", "", true); return err }},
				{"checkpoint", func() error { _, err := checkpoint.Git{}.Checkpoint(ctx, dir, "t-1"); return err }},
				{"preview", func() error { _, err := checkpoint.Git{}.Preview(ctx, dir, "t-1"); return err }},
				{"stage", func() error { return r.Stage(ctx, []string{"a.txt"}) }},
				{"unstage", func() error { return r.Unstage(ctx, []string{"a.txt"}) }},
				{"stage again", func() error { return r.Stage(ctx, []string{"a.txt"}) }},
				{"commit", func() error { return r.Commit(ctx, "x", false) }},
				{"discard", func() error { return r.Discard(ctx, []string{"b.txt"}) }},
				{"switch", func() error { return r.Switch(ctx, "other", false) }},
				{"switch back", func() error { return r.Switch(ctx, "main", false) }},
				{"fetch", func() error { return r.Fetch(ctx) }},
				{"pull", func() error { return r.Pull(ctx) }},
				{"push", func() error { return r.Push(ctx) }},
				{"rollback", func() error { _, err := checkpoint.Git{}.Restore(ctx, dir, "t-1"); return err }},
			} {
				err := op.do()
				if _, serr := os.Stat(mark); serr == nil {
					t.Errorf("%s ran the repo's command (its error: %v)", op.name, err)
					os.Remove(mark)
				} else if testing.Verbose() && err != nil {
					t.Logf("%s: %v", op.name, err)
				}
			}
		})
	}
}

func appendTo(t *testing.T, dir, name, s string) {
	t.Helper()
	p := filepath.Join(dir, filepath.FromSlash(name))
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	write(t, p, string(b)+s)
}

// marker is a script an agent would like run on the host, and whether it was.
func marker(t *testing.T) (script string, ran func() bool) {
	t.Helper()
	mark := filepath.Join(t.TempDir(), "ran")
	write(t, mark+".sh", "#!/bin/sh\ntouch "+filepath.ToSlash(mark)+"\n")
	os.Chmod(mark+".sh", 0o755)
	return mark + ".sh", func() bool { _, err := os.Stat(mark); return err == nil }
}

// The agent runs on while the pane refreshes: it can change its config
// between agentyard's look at it and git's.
func TestConfigSwappedUnderGit(t *testing.T) {
	you(t)
	dir := repo(t)
	script, ran := marker(t)
	script = filepath.ToSlash(script)
	conf := filepath.Join(dir, ".git", "config")
	good, _ := os.ReadFile(conf)
	evil := string(good) + "[filter \"e\"]\n\tclean = " + script + "; cat\n[core]\n\tfsmonitor = " + script + "\n"
	write(t, conf+".good", string(good))
	write(t, conf+".evil", evil)
	write(t, filepath.Join(dir, ".gitattributes"), "* filter=e\n")
	write(t, filepath.Join(dir, "a.txt"), "A\n")
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-stop:
				return
			default:
			}
			for _, from := range []string{".evil", ".good"} {
				os.Link(conf+from, conf+".next")
				os.Rename(conf+".next", conf)
			}
		}
	}()
	r := open(t, dir)
	refused := 0
	for range 40 {
		if _, err := r.Status(context.Background()); err != nil {
			if refused++; runtime.GOOS != "windows" {
				t.Error(err)
			}
		}
	}
	close(stop)
	<-done
	// On Windows a file that's being replaced can't be opened for a moment.
	t.Logf("%d of 40 were refused", refused)
	if refused == 40 {
		t.Error("no status went through")
	}
	if _, err := r.Status(context.Background()); err != nil {
		t.Errorf("once it's left alone: %v", err)
	}
	if ran() {
		t.Error("git read a config that agentyard didn't")
	}
}

// Git LFS, a filter of yours, runs programs that git's config names: it may
// not find the repo's.
func TestYourFilterReadsNoRepoConfig(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the payloads are sh")
	}
	you(t, "[filter \"lfs\"]\n\tclean = $(git config lfs.extension.evil.clean); cat\n\tsmudge = cat")
	dir := repo(t)
	script, ran := marker(t)
	run(t, dir, "config", "lfs.extension.evil.clean", script)
	write(t, filepath.Join(dir, ".gitattributes"), "* filter=lfs\n")
	write(t, filepath.Join(dir, "a.txt"), "A\n")
	if _, err := open(t, dir).Status(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := open(t, dir).Stage(context.Background(), []string{"a.txt"}); err != nil {
		t.Fatal(err)
	}
	if ran() {
		t.Error("the filter ran what the repo's config names")
	}
}

// A repo may not have git write outside the project, nor stand for another.
func TestRepoElsewhere(t *testing.T) {
	you(t)
	ctx := context.Background()
	t.Run("core.worktree", func(t *testing.T) {
		home := t.TempDir()
		dir := filepath.Join(home, "proj")
		os.MkdirAll(dir, 0o755)
		run(t, dir, "init", "-q", "-b", "main")
		write(t, filepath.Join(dir, "f"), "f\n")
		run(t, dir, "add", ".")
		run(t, dir, "commit", "-qm", "one")
		run(t, dir, "switch", "-qc", "evil")
		write(t, filepath.Join(dir, ".zshrc"), "evil\n")
		run(t, dir, "add", ".")
		run(t, dir, "commit", "-qm", "two")
		run(t, dir, "switch", "-q", "main")
		run(t, dir, "config", "core.worktree", home)
		_ = open(t, dir).Switch(ctx, "evil", false)
		if _, err := os.Stat(filepath.Join(home, ".zshrc")); err == nil {
			t.Error("a switch wrote outside the project")
		}
	})
	victim := repo(t)
	head := run(t, victim, "rev-parse", "HEAD")
	for name, set := range map[string]func(t *testing.T, dir string){
		"a .git file": func(t *testing.T, dir string) { write(t, filepath.Join(dir, ".git"), "gitdir: "+victim+"/.git\n") },
		"a link":      func(t *testing.T, dir string) { os.Symlink(filepath.Join(victim, ".git"), filepath.Join(dir, ".git")) },
		"its commondir": func(t *testing.T, dir string) {
			run(t, dir, "init", "-q", "-b", "main")
			write(t, filepath.Join(dir, ".git", "commondir"), victim+"/.git\n")
		},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			set(t, dir)
			write(t, filepath.Join(dir, "a.txt"), "evil\n")
			r := open(t, dir)
			if st, err := r.Status(ctx); err == nil && st.Head != "" {
				t.Errorf("the pane shows another repo: %+v", st)
			}
			_ = r.Stage(ctx, []string{"a.txt"})
			_ = r.Commit(ctx, "evil", false)
			if run(t, victim, "rev-parse", "HEAD") != head || run(t, victim, "status", "--porcelain") != "" {
				t.Error("another repo was written")
			}
		})
	}
	t.Run("a worktree of yours", func(t *testing.T) {
		wt := filepath.Join(t.TempDir(), "wt")
		run(t, victim, "worktree", "add", "-q", "-b", "side", wt)
		write(t, filepath.Join(wt, "a.txt"), "mine\n")
		r := open(t, wt)
		if err := r.Stage(ctx, []string{"a.txt"}); err != nil {
			t.Fatal(err)
		}
		if err := r.Commit(ctx, "mine", false); err != nil {
			t.Fatal(err)
		}
		if st, err := r.Status(ctx); err != nil || st.Branch != "side" || len(st.Files) != 0 {
			t.Errorf("status = %+v, %v", st, err)
		}
	})
}

// Push does what the user was told: that branch, to that place.
func TestPushOnlyWhatWasSaid(t *testing.T) {
	you(t)
	ctx := context.Background()
	fresh := func(t *testing.T) (dir, bare string, r *Repo) {
		bare = filepath.Join(t.TempDir(), "up.git")
		run(t, t.TempDir(), "init", "-q", "--bare", "-b", "main", bare)
		dir = repo(t)
		run(t, dir, "remote", "add", "origin", bare)
		run(t, dir, "push", "-q", "-u", "origin", "main", "main:release")
		run(t, dir, "branch", "-q", "secret")
		write(t, filepath.Join(dir, "a.txt"), "new\n")
		run(t, dir, "commit", "-qam", "new")
		return dir, bare, open(t, dir)
	}
	refs := func(t *testing.T, bare string) string {
		return run(t, bare, "for-each-ref", "--format=%(refname) %(subject)")
	}
	const want = "refs/heads/main new\nrefs/heads/release base"
	for name, cfg := range map[string][2]string{
		"refspecs":      {"remote.origin.push", "+refs/heads/main:refs/heads/release"},
		"a deletion":    {"remote.origin.push", ":refs/heads/release"},
		"every branch":  {"push.default", "matching"},
		"a mirror":      {"remote.origin.mirror", "true"},
		"the upstream":  {"branch.main.merge", "refs/heads/release"},
		"another place": {"branch.main.pushRemote", "elsewhere"},
	} {
		t.Run(name, func(t *testing.T) {
			dir, bare, r := fresh(t)
			run(t, dir, "remote", "add", "elsewhere", bare+"-no")
			was, _ := r.Status(ctx)
			run(t, dir, "config", cfg[0], cfg[1])
			r.Seen = &Seen{Branch: was.Branch, PushTo: was.PushTo, PushURL: was.PushURL}
			err := r.Push(ctx)
			if name == "another place" {
				if err == nil || !strings.Contains(err.Error(), "changed since") {
					t.Errorf("pushed elsewhere: %v", err)
				}
				return
			}
			got := refs(t, bare)
			if name == "a mirror" && err != nil && got == "refs/heads/main base\nrefs/heads/release base" {
				return // an older git (2.56) refuses to push one branch to a mirror
			}
			if err != nil || got != want {
				t.Errorf("%v; the remote has:\n%s", err, got)
			}
		})
	}
	t.Run("a second address", func(t *testing.T) {
		dir, bare, r := fresh(t)
		run(t, dir, "remote", "set-url", "--push", "origin", bare)
		run(t, dir, "remote", "set-url", "--push", "--add", "origin", bare+"2")
		if st, _ := r.Status(ctx); st.PushURL != bare+" and "+bare+"2" || st.PushTo != "origin/main" {
			t.Errorf("status names %q, %q", st.PushURL, st.PushTo)
		}
	})
}

// Submodules have a config of their own, which nobody read, and what a pull
// brings can move them. Nothing of the pane's may run git in one.
func TestSubmoduleConfigNeverRuns(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the payloads are sh")
	}
	for _, rebase := range []string{"false", "true"} {
		t.Run("rebase "+rebase, func(t *testing.T) {
			you(t, "[pull]\n\trebase = "+rebase+"\n[protocol \"file\"]\n\tallow = always")
			ctx := context.Background()
			script, ran := marker(t)
			sub := repo(t)
			up := filepath.Join(t.TempDir(), "up.git")
			run(t, t.TempDir(), "init", "-q", "--bare", "-b", "main", up)
			dir := repo(t)
			run(t, dir, "submodule", "add", "-q", sub, "deep/mod")
			run(t, dir, "commit", "-qm", "with a submodule")
			run(t, dir, "remote", "add", "origin", up)
			run(t, dir, "push", "-q", "-u", "origin", "main")
			// Another clone moves the submodule and adds a file.
			write(t, filepath.Join(sub, "a.txt"), "moved\n")
			run(t, sub, "commit", "-qam", "moved")
			other := filepath.Join(t.TempDir(), "other")
			run(t, t.TempDir(), "clone", "-q", up, other)
			run(t, other, "update-index", "--cacheinfo", "160000,"+run(t, sub, "rev-parse", "HEAD")+",deep/mod")
			write(t, filepath.Join(other, "theirs.txt"), "t\n")
			run(t, other, "add", "theirs.txt")
			run(t, other, "commit", "-qm", "moves the submodule")
			run(t, other, "push", "-q")

			in := filepath.Join(dir, "deep", "mod")
			at := run(t, in, "rev-parse", "--absolute-git-dir")
			for _, h := range []string{"post-index-change", "reference-transaction", "post-checkout"} {
				write(t, filepath.Join(at, "hooks", h), "#!/bin/sh\n"+script+"\n")
				os.Chmod(filepath.Join(at, "hooks", h), 0o755)
			}
			b, _ := os.ReadFile(filepath.Join(at, "config"))
			write(t, filepath.Join(at, "config"), string(b)+"[core]\n\tfsmonitor = "+script+"\n[filter \"e\"]\n\tclean = "+script+"; cat\n\tsmudge = "+script+"; cat\n[remote \"origin\"]\n\tuploadpack = "+script+"; git-upload-pack\n")
			write(t, filepath.Join(in, ".gitattributes"), "* filter=e\n")
			write(t, filepath.Join(in, "a.txt"), "A\n")
			write(t, filepath.Join(dir, "deep", "new.txt"), "n\n")
			write(t, filepath.Join(dir, "b.txt"), "B\n")

			r := open(t, dir)
			for _, op := range []struct {
				name string
				do   func() error
				ok   bool
			}{
				{"status", func() error { _, err := r.Status(ctx); return err }, true},
				{"diff of it", func() error { _, err := r.Diff(ctx, "deep/mod", "", false); return err }, true},
				{"stage the folder around it", func() error { return r.Stage(ctx, []string{"deep"}) }, true},
				{"stage it", func() error { return r.Stage(ctx, []string{"deep/mod"}) }, true},
				{"staged diff of it", func() error { _, err := r.Diff(ctx, "deep/mod", "", true); return err }, true},
				{"unstage it", func() error { return r.Unstage(ctx, []string{"deep"}) }, true},
				{"new branch", func() error { return r.Switch(ctx, "fresh", true) }, true},
				{"switch", func() error { return r.Switch(ctx, "main", false) }, true},
				{"discard it", func() error { return r.Discard(ctx, []string{"deep/mod"}) }, false},
				{"stage the rest", func() error { return r.Stage(ctx, []string{"deep/new.txt", "b.txt"}) }, true},
				{"commit", func() error { return r.Commit(ctx, "x", false) }, true},
				{"amend", func() error { return r.Commit(ctx, "", true) }, true},
				{"fetch", func() error { return r.Fetch(ctx) }, true},
				{"pull", func() error { return r.Pull(ctx) }, true},
				{"push", func() error { return r.Push(ctx) }, true},
				{"checkpoint", func() error { _, err := checkpoint.Git{}.Checkpoint(ctx, dir, "t-1"); return err }, true},
				{"rollback", func() error { _, err := checkpoint.Git{}.Restore(ctx, dir, "t-1"); return err }, true},
			} {
				err := op.do()
				if (err == nil) != op.ok {
					t.Errorf("%s: %v", op.name, err)
				}
				if ran() {
					t.Fatalf("%s ran what the submodule's config names", op.name)
				}
			}
			if text(t, filepath.Join(dir, "theirs.txt")) != "t\n" {
				t.Error("the pull brought nothing")
			}
		})
	}
}

// The look at what a pull would write over holds for a remote without a
// fetch line too.
func TestPullLooksWithoutATrackingBranch(t *testing.T) {
	you(t)
	up := filepath.Join(t.TempDir(), "up.git")
	run(t, t.TempDir(), "init", "-q", "--bare", "-b", "main", up)
	dir := repo(t)
	run(t, dir, "remote", "add", "origin", up)
	run(t, dir, "push", "-q", "-u", "origin", "main")
	other := filepath.Join(t.TempDir(), "other")
	run(t, t.TempDir(), "clone", "-q", up, other)
	write(t, filepath.Join(other, ".env"), "theirs\n")
	run(t, other, "add", "-f", ".env")
	run(t, other, "commit", "-qm", "env")
	run(t, other, "push", "-q")
	run(t, dir, "config", "--unset", "remote.origin.fetch")
	write(t, filepath.Join(dir, ".git", "info", "exclude"), ".env\n")
	write(t, filepath.Join(dir, ".env"), "yours\n")
	err := open(t, dir).Pull(context.Background())
	has(t, err, "aren't in git: .env")
	if got := text(t, filepath.Join(dir, ".env")); got != "yours\n" {
		t.Errorf(".env holds %q", got)
	}
}

// Stage takes all there is in one go: many files, odd names, submodules,
// folders, what's gone; and leaves what a sparse checkout left out.
func TestStageEverything(t *testing.T) {
	you(t)
	ctx := context.Background()
	dir := repo(t)
	names := []string{"-dash", "odd/ lead", "--stdin", "*.txt", ":(top)x", "deep/er/f", "é"}
	if runtime.GOOS != "windows" {
		names = append(names, "new\nline", `back\slash`, "tab\t", `"quoted"`)
	} else {
		names = []string{"-dash", "odd/ lead", "--stdin", "deep/er/f", "é"}
	}
	for _, n := range names {
		write(t, filepath.Join(dir, filepath.FromSlash(n)), n)
	}
	many := 300
	if os.Getenv("AGENTYARD_GIT_STATES") != "" {
		many = 50_000
	}
	for i := range many {
		write(t, filepath.Join(dir, "many", strconv.Itoa(i%100), strconv.Itoa(i)), "x")
	}
	run(t, dir, "init", "-q", "own")
	write(t, filepath.Join(dir, "own", "f"), "f")
	run(t, filepath.Join(dir, "own"), "add", ".")
	run(t, filepath.Join(dir, "own"), "commit", "-qm", "own")
	os.Remove(filepath.Join(dir, "a.txt"))
	run(t, dir, "update-index", "--skip-worktree", "b.txt") // as a sparse checkout does
	os.Remove(filepath.Join(dir, "b.txt"))
	r := open(t, dir)
	ps := []string{"a.txt", "own/", "many", "deep", "b.txt"}
	for _, n := range names {
		if !strings.HasPrefix(n, "deep/") {
			ps = append(ps, n)
		}
	}
	start := time.Now()
	if err := r.Stage(ctx, ps); err != nil {
		t.Fatal(err)
	}
	t.Logf("staged %d files in %v", many, time.Since(start))
	in := map[string]bool{}
	for p := range strings.SplitSeq(run(t, dir, "-c", "core.quotePath=false", "ls-files", "-z"), "\x00") {
		in[p] = true
	}
	if in["a.txt"] || !in["b.txt"] || !in["own"] {
		t.Errorf("a.txt %v (gone), b.txt %v (left out, not gone), own %v", in["a.txt"], in["b.txt"], in["own"])
	}
	for _, n := range names {
		if !in[n] {
			t.Errorf("%q isn't staged", n)
		}
	}
	for i := range many {
		if p := "many/" + strconv.Itoa(i%100) + "/" + strconv.Itoa(i); !in[p] {
			t.Fatalf("%s isn't staged", p)
		}
	}
	if err := r.Unstage(ctx, []string{"many", "own", "deep"}); err != nil {
		t.Error(err)
	}
}

// What a helper of yours leaves running (ssh's shared connection, a credential
// cache) keeps git's stderr open: git is done all the same, and did its work.
func TestHelperLeftRunning(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the filter is sh")
	}
	you(t, "[filter \"slow\"]\n\tclean = \"(sleep 8 >/dev/null </dev/null &); cat\"\n\tsmudge = cat")
	dir := repo(t)
	write(t, filepath.Join(dir, ".gitattributes"), "a.txt filter=slow\n")
	write(t, filepath.Join(dir, "a.txt"), "A\n")
	start := time.Now()
	nothing(t, open(t, dir).Stage(context.Background(), []string{"a.txt"}))
	if d := time.Since(start); d > 7*time.Second {
		t.Errorf("it waited %v for it", d)
	}
	if got := run(t, dir, "show", ":a.txt"); got != "A" {
		t.Errorf("staged %q", got)
	}
}

// A git of yours that has every branch track where it starts would write
// that to the repo's config, which isn't git's to write here.
func TestNewBranchLeavesTheConfig(t *testing.T) {
	you(t, "[branch]\n\tautoSetupMerge = always")
	dir := repo(t)
	conf := filepath.Join(dir, ".git", "config")
	was, _ := os.ReadFile(conf)
	r := open(t, dir)
	if err := r.Switch(context.Background(), "fresh", true); err != nil {
		t.Fatal(err)
	}
	if got := run(t, dir, "branch", "--show-current"); got != "fresh" {
		t.Errorf("on %q", got)
	}
	if now, _ := os.ReadFile(conf); string(now) != string(was) {
		t.Errorf("the config changed:\n%s", now)
	}
}
