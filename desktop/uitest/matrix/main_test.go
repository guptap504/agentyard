package matrix

import (
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// stubbed are the programs this test binary stands in for, by the name it's
// started with.
var stubbed = []string{"security", "launchctl", "systemctl", "loginctl", "secret-tool", "ssh", "scp"}

func TestMain(m *testing.M) {
	if says, err := os.ReadFile(os.Args[0] + ".dies"); err == nil { // a harness that ends as it starts
		if slices.Contains(os.Args[1:], "--version") {
			fmt.Println(string(says))
			os.Exit(0)
		}
		fmt.Println("it can't run here")
		os.Exit(3)
	}
	if version, ok := echoes(); ok {
		os.Exit(echo(version, os.Args[1:]))
	}
	switch name := strings.TrimSuffix(filepath.Base(os.Args[0]), ".exe"); name {
	case "ssh":
		os.Exit(sshStub(os.Args[1:]))
	case farUse:
		os.Exit(useThere(os.Args[1:]))
	case "security", "gh":
		if home := os.Getenv(realHomeVar); home != "" {
			os.Exit(realProgram(name, home, os.Args[1:]))
		}
		fmt.Fprintln(os.Stderr, "security: SecKeychainSearchCopyNext: The specified item could not be found in the keychain.")
		os.Exit(44)
	case "bash", "wsl":
		noteCall(name, os.Args[1:])
		fmt.Fprintln(os.Stderr, name+": not in this test")
		os.Exit(1)
	case "launchctl", "systemctl", "loginctl", "secret-tool", "scp":
		if name == "scp" {
			os.Exit(sshStub(os.Args[1:]))
		}
		fmt.Fprintln(os.Stderr, name+": not in this test")
		os.Exit(1)
	}
	if forMonkey() > 0 && !isConfined() {
		if err := confine(); err != nil {
			fmt.Fprintln(os.Stderr, "what the monkey types into can't be confined here, so it isn't started:", err)
			os.Exit(1)
		}
	}
	log.SetOutput(io.Discard) // the stand-in's server on connections that were dropped
	os.Exit(m.Run())
}
