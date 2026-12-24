package spec

import (
	"os/exec"
	"slices"
	"strings"
	"testing"
)

// Every backend's window gets the same terminal: the guests by flags, the
// host by its prelude (keeping what Rex and the user set).
func TestTermEnvEverywhere(t *testing.T) {
	g := &GVisorEnv{Runsc: "runsc", Root: "/r"}
	for name, argv := range map[string][]string{
		"smolvm":    VMExec("vm", "UTC", "", nil),
		"gvisor":    GVisorExec(g, "sb", "UTC", "", nil),
		"container": ContainerExec("docker", "c", "UTC", "", nil),
	} {
		// Its output passes the filter on the host, before Rex.
		if !slices.Equal(argv[:4], []string{HostLauncher, "guest", "window", "--"}) {
			t.Errorf("%s: %q isn't run through guest window", name, argv)
		}
		for _, kv := range TermEnv("UTC") {
			if !slices.Contains(argv, kv) {
				t.Errorf("%s: no %s in %q", name, kv, argv)
			}
		}
	}

	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("no sh here to run the host prelude with")
	}
	sh := func(env []string) string {
		argv := HostExec("/", []string{"sh", "-c", `echo "$TERM|$COLORTERM|$TERM_PROGRAM|$SNACKS_KITTY|$LANG"`})
		c := exec.Command(argv[0], argv[1:]...)
		c.Env = env
		out, err := c.Output()
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(string(out))
	}
	if got := sh([]string{"PATH=/usr/bin:/bin"}); got != "xterm-256color|truecolor|rex|1|C.UTF-8" {
		t.Errorf("bare host env: %s", got)
	}
	if got := sh([]string{"PATH=/usr/bin:/bin", "TERM=xterm-kitty", "TERM_PROGRAM=rex2", "SNACKS_KITTY=0", "LANG=en_US.UTF-8"}); got != "xterm-kitty|truecolor|rex2|0|en_US.UTF-8" {
		t.Errorf("host env kept: %s", got)
	}
}
