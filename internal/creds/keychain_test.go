package creds

import (
	"context"
	"os/exec"
	"slices"
	"testing"
	"time"
)

// When an item was written is read from what `security` prints without
// its secret, so no dialog comes up.
func TestItemWritten(t *testing.T) {
	var out string
	var fail error
	run := func(_ context.Context, name string, args ...string) ([]byte, error) {
		if name != "security" || slices.Contains(args, "-w") || slices.Contains(args, "-g") {
			t.Errorf("asks for the secret: %s %v", name, args)
		}
		return []byte(out), fail
	}
	want := time.Date(2026, 12, 25, 1, 1, 1, 0, time.UTC)
	for _, o := range []string{`    "mdat"<timedate>=0x32303236  "20261225010101Z\000"`, `    "mdat"<timedate>="20261225010101Z\000"`} {
		out = o
		if at, there, err := ItemWritten(context.Background(), run, "x"); err != nil || !there || !at.Equal(want) {
			t.Errorf("%s: %v %v %v", o, at, there, err)
		}
	}
	out = "keychain: x"
	if _, there, err := ItemWritten(context.Background(), run, "x"); !there || err == nil {
		t.Errorf("with no date: %v %v", there, err)
	}
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("no sh")
	}
	fail = exec.Command("sh", "-c", "exit 44").Run()
	if _, there, err := ItemWritten(context.Background(), run, "x"); there || err != nil {
		t.Errorf("with none: %v %v", there, err)
	}
}
