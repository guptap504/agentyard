package gitsafe

import "testing"

// Where git reads the repo's own config, one that names a program for your
// Git LFS is refused; yours is used.
func TestLFSCommands(t *testing.T) {
	for _, k := range []Key{
		{"lfs", "extension.x", "clean", "lfs.extension.x.clean"},
		{"lfs", "extension.x", "smudge", "lfs.extension.x.smudge"},
		{"lfs", "customtransfer.x", "path", "lfs.customtransfer.x.path"},
		{"lfs", "https://example.invalid", "standalonetransferagent", "lfs.https://example.invalid.standalonetransferagent"},
	} {
		if args, err := off([]entry{{Key: k, scope: "local", value: "evil"}}); err == nil {
			t.Errorf("the repo's %s: %q", k.Full, args)
		}
		if _, err := off([]entry{{Key: k, scope: "global", value: "mine"}}); err != nil {
			t.Errorf("your %s: %v", k.Full, err)
		}
	}
	if _, err := off([]entry{{Key: Key{"lfs", "", "url", "lfs.url"}, scope: "local"}}); err != nil {
		t.Error(err)
	}
}
