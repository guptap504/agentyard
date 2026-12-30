package cli

import (
	"bytes"
	"strings"
	"testing"
)

func TestReportWithNothing(t *testing.T) {
	home := t.TempDir()
	var out, errs bytes.Buffer
	env := Env{Stdout: &out, Stderr: &errs, UserHome: home, Getenv: func(string) string { return "" }, IsTTY: true}
	if code := Run(t.Context(), []string{"report", "-m", "It won't start"}, env); code != 0 {
		t.Fatalf("exit %d: %s", code, errs.String())
	}
	for _, want := range []string{"### What happened\n\nIt won't start", `"daemon": "stopped`, `"from": "cli"`} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("no %q in\n%s", want, out.String())
		}
	}
	if strings.Contains(out.String(), home) {
		t.Error("the home folder is in it")
	}
	if !strings.Contains(errs.String(), "Nothing was sent") {
		t.Errorf("stderr: %s", errs.String())
	}
	if code := Run(t.Context(), []string{"report", "nobody"}, env); code == 0 {
		t.Error("a report about an agent that isn't there")
	}
}
