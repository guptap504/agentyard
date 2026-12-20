package cli

import (
	"os"
	"slices"
	"strings"
	"testing"
)

func TestLaunchFlags(t *testing.T) {
	dir, file, vars, argv, err := launchFlags([]string{"--cd", "/p", "--env-file", "/e", "--env", "A=1", "--env", "B=x=y", "--", "claude", "--model", "x"})
	if err != nil || dir != "/p" || file != "/e" || !slices.Equal(vars, []string{"A=1", "B=x=y"}) || !slices.Equal(argv, []string{"claude", "--model", "x"}) {
		t.Errorf("%q %q %q %q %v", dir, file, vars, argv, err)
	}
	if _, _, _, argv, err := launchFlags([]string{"--cd", "/p", "--"}); err != nil || len(argv) != 0 {
		t.Errorf("a shell: %q %v", argv, err)
	}
	for _, bad := range [][]string{{"--cd"}, {"--env", "nope", "--"}, {"--what", "x", "--"}} {
		if _, _, _, _, err := launchFlags(bad); err == nil {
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
