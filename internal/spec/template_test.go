package spec

import (
	"strings"
	"testing"
)

// An init step that only installs base packages (as detection wrote
// before make and build-essential joined the base) leaves the template as
// if it weren't there, so such projects share one.
func TestBaseOnlyInitSharesTheTemplate(t *testing.T) {
	plain := &Spec{Harness: "claude", Toolchain: Toolchain{Image: "debian:trixie", HarnessVersion: "2.1.351"}}
	withMake := *plain
	withMake.Toolchain.Init = []string{"apt-get install -yqq --no-install-recommends make >/dev/null"}
	if plain.TemplateHash() != withMake.TemplateHash() {
		t.Error("apt-get install make made a template of its own")
	}
	both := *plain
	both.Toolchain.Init = []string{"apt-get install -yqq --no-install-recommends build-essential make"}
	if plain.TemplateHash() != both.TemplateHash() {
		t.Error("apt-get install build-essential make made a template of its own")
	}
	for _, step := range []string{
		"apt-get install -yqq --no-install-recommends make postgresql-client >/dev/null",
		"apt-get install -y make && make install",
		"apt-get install -y $(cat pkgs)",
	} {
		other := *plain
		other.Toolchain.Init = []string{step}
		if plain.TemplateHash() == other.TemplateHash() {
			t.Errorf("%q was dropped", step)
		}
	}
	script, err := withMake.InitScript()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(script, "make build-essential") || strings.Contains(script, "--no-install-recommends make >/dev/null") {
		t.Errorf("init.sh:\n%s", script)
	}
}
