package cli

import (
	"os"
	"slices"
	"strings"
	"testing"
)

func TestLaunchFlags(t *testing.T) {
	o, err := launchFlags([]string{"--cd", "/p", "--login-env", "--report", "/r", "--keep", "A,B", "--keep", "C", "--env-file", "/e", "--replace", "/state/harness.pid", "--env", "A=1", "--env", "B=x=y", "--", "claude", "--model", "x"})
	if err != nil || o.dir != "/p" || o.file != "/e" || !o.login || o.report != "/r" || o.replace != "/state/harness.pid" || !slices.Equal(o.keep, []string{"A", "B", "C"}) ||
		!slices.Equal(o.vars, []string{"A=1", "B=x=y"}) || !slices.Equal(o.argv, []string{"claude", "--model", "x"}) {
		t.Errorf("%+v %v", o, err)
	}
	if o, err := launchFlags([]string{"--cd", "/p", "--"}); err != nil || len(o.argv) != 0 || o.login || o.echo != "" {
		t.Errorf("a shell: %+v %v", o, err)
	}
	// A Windows tab's command, printed first.
	if o, err := launchFlags([]string{"--cd", `C:\p`, "--echo", "npm run 'dev x'", "--", "npm", "run", "dev x"}); err != nil || o.echo != "npm run 'dev x'" || !slices.Equal(o.argv, []string{"npm", "run", "dev x"}) {
		t.Errorf("echo: %+v %v", o, err)
	}
	for _, bad := range [][]string{{"--cd"}, {"--env", "nope", "--"}, {"--what", "x", "--"}} {
		if _, err := launchFlags(bad); err == nil {
			t.Errorf("%q: no error", bad)
		}
	}
}

func TestApplyEnvFile(t *testing.T) {
	t.Setenv("GONE", "1")
	t.Setenv("ALSO", "1")
	for _, k := range []string{"HTTPS_PROXY", "Q", "PLAIN"} {
		t.Setenv(k, "")
	}
	err := applyEnvFile(strings.NewReader("# a comment\n\nHTTPS_PROXY='http://127.0.0.1:9/'\nQ='it'\\''s C:\\x'\nPLAIN=v\nunset GONE ALSO\n"))
	if err != nil {
		t.Fatal(err)
	}
	if os.Getenv("HTTPS_PROXY") != "http://127.0.0.1:9/" || os.Getenv("Q") != `it's C:\x` || os.Getenv("PLAIN") != "v" {
		t.Errorf("%q %q %q", os.Getenv("HTTPS_PROXY"), os.Getenv("Q"), os.Getenv("PLAIN"))
	}
	if _, ok := os.LookupEnv("GONE"); ok {
		t.Error("GONE is still set")
	}
	if err := applyEnvFile(strings.NewReader("K='open\n")); err == nil {
		t.Error("an open quote passed")
	}
}
