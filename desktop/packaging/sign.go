package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/guptap504/agentyard/internal/sys"
)

// sign finishes a macOS bundle and signs it, inside out: mygo.json's
// macos.signCommand, which runs once the bundle holds everything and before
// the disk image and the update take it. The programs go beside the app's
// own: mygo puts what ships with an app in Resources.
//
// The signature is ad hoc unless AGENTYARD_CODESIGN_IDENTITY names an
// identity of the keychain. macOS ties Screen Recording and Accessibility to
// the signature: an ad hoc one is new with every version, so each update asks
// for them again, while any certificate that stays the same, one of our own
// making too, keeps them.
func sign(app string) error {
	contents := filepath.Join(app, "Contents")
	var programs []string
	for _, name := range []string{program, browser} {
		p := filepath.Join(contents, "MacOS", name)
		if err := os.Rename(filepath.Join(contents, "Resources", name), p); err != nil {
			return err
		}
		programs = append(programs, p)
	}
	identity := os.Getenv("AGENTYARD_CODESIGN_IDENTITY")
	if identity == "" {
		identity = "-"
	}
	libs, err := filepath.Glob(filepath.Join(contents, "Resources", "*.dylib"))
	if err != nil {
		return err
	}
	for _, p := range append(append(libs, programs...), app) {
		if err := codesign("--force", "--sign", identity, p); err != nil {
			return err
		}
	}
	return codesign("--verify", "--deep", "--strict", app)
}

func codesign(args ...string) error {
	if out, err := sys.Command("codesign", args...).CombinedOutput(); err != nil {
		return fmt.Errorf("codesign %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return nil
}
