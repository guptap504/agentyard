package harness_test

import (
	"testing"

	"github.com/guptap504/agentyard/internal/harness"
	_ "github.com/guptap504/agentyard/internal/harness/all"
)

// TestAdaptersSayEverything fails when an adapter leaves out a value the
// rest of agentyard would otherwise have to borrow from another harness
// (there is no fallback to the default harness's).
func TestAdaptersSayEverything(t *testing.T) {
	for _, a := range harness.All() {
		in := a.Info()
		need := func(what, v string) {
			if v == "" {
				t.Errorf("%s: no %s", in.Name, what)
			}
		}
		need("Info.Label", in.Label)
		need("Info.Short", in.Short)
		need("Info.Binary", in.Binary)
		need("Info.Version", in.Version)
		for _, mode := range []string{harness.PermDefault, harness.PermAllow, harness.PermSkip} {
			need("Info.Permissions for "+mode, in.Permissions.Of(mode))
		}
		need("Context.Interrupt", a.Context().Interrupt)
		if ins, _ := a.Install(harness.InstallInput{}); ins.Host != nil {
			need("Install.Host.SignIn", ins.Host.SignIn)
			// One rule for every adapter: a minimum that is the pin itself
			// means agentyard depends on that exact version.
			if line := in.MinVersion != "" && in.MinVersion == ins.Host.Version; ins.Host.SameLine != line {
				t.Errorf("%s: Install.Host.SameLine is %v, but MinVersion %q and the host pin %q say %v", in.Name, ins.Host.SameLine, in.MinVersion, ins.Host.Version, line)
			}
		}
		st := a.Status()
		need("Status.Process (the badge's pgrep)", st.Process)
		need("Status.Prompt.Mark or Status.Screen", st.Prompt.Mark+map[bool]string{true: "screen"}[st.Screen != nil])
		need("Status.OSCApp, Status.Title or Status.Screen", st.OSCApp+map[bool]string{true: "title"}[st.Title != nil]+map[bool]string{true: "screen"}[st.Screen != nil])
		need("Status.Text.WaitingFor", st.Text.WaitingFor)
		need("Status.Text.ResumeHint", st.Text.ResumeHint)
		need("Status.Text.NoLoginHint", st.Text.NoLoginHint)
		if harness.Runs(a, harness.IsolationNone) {
			need("Status.Text.FirstRun", st.Text.FirstRun)
			need("Status.Text.FirstRunHint", st.Text.FirstRunHint)
			need("Status.Text.Asks", st.Text.Asks)
			if h := a.Auth().Host; h != nil {
				need("Auth.Host.Text.NoHostLogin", h.Text.NoHostLogin)
			}
		}
		if h := a.Auth().Host; h != nil {
			need("Auth.Host.Text.Reusing", h.Text.Reusing)
			need("Auth.Host.Text.NoSource", h.Text.NoSource)
			need("Auth.Host.Text.Notice", h.Text.Notice)
		}
		if a.Events().Translate == nil || a.Events().Command == nil || a.Events().Reply == nil {
			t.Errorf("%s: Events needs Translate, Command and Reply", in.Name)
		}
		for _, iso := range in.Isolations {
			c, err := a.Configure(harness.Input{
				Name: "x", Home: t.TempDir(), StateDir: t.TempDir(), GuestState: "/state", Workdir: "/workspace", Project: t.TempDir(),
				Isolation: iso, Sandbox: "a sandbox", OS: "linux", Version: in.Version, Session: "resume",
				Agentyard: harness.MCPServer{Name: "agentyard", Command: []string{"agentyard", "guest", "mcp"}}, HookExe: "agentyard",
				Auth: harness.AuthInput{Mode: a.Auth().Default, Default: a.Auth().Default == ""},
			})
			if err != nil {
				t.Errorf("%s in %s: %v", in.Name, iso, err)
				continue
			}
			if len(c.Launch.Continue) == 0 {
				t.Errorf("%s in %s: no Launch.Continue", in.Name, iso)
			}
			if n := len(c.Launch.Argv); n == 0 || c.Launch.Argv[n-1] != harness.Envelope {
				t.Errorf("%s in %s: Launch.Argv %q doesn't end with the envelope", in.Name, iso, c.Launch.Argv)
			}
		}
	}
}

func TestLaunchFill(t *testing.T) {
	l := harness.Launch{Continue: []string{"resume", "--last"}, PromptFlag: "-p"}
	base := []string{"exec", "--", "h", "-p", harness.Envelope}
	for _, c := range []struct {
		env  string
		cont bool
		want string
	}{
		{"", false, "exec -- h"},
		{"hi", false, "exec -- h -p hi"},
		{"hi", true, "exec -- h resume --last -p hi"},
	} {
		got := l.Fill(base, c.env, c.cont)
		if s := join(got); s != c.want {
			t.Errorf("Fill(%q, %v) = %s, want %s", c.env, c.cont, s, c.want)
		}
		if l.Continues(got) != c.cont {
			t.Errorf("Continues(%s) != %v", join(got), c.cont)
		}
		if s := join(l.Fresh(got)); c.cont && s != "exec -- h -p hi" {
			t.Errorf("Fresh = %s", s)
		}
	}
	if got := l.Fill([]string{"h", "resume", "--last", harness.Envelope}, "", true); join(got) != "h resume --last" {
		t.Errorf("continuing twice: %s", join(got))
	}
}

func join(s []string) string {
	out := ""
	for i, x := range s {
		if i > 0 {
			out += " "
		}
		out += x
	}
	return out
}
