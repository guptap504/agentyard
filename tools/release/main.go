// Command release is the release workflow's helper:
//
//	release stamp <root> <version> <os-arch>   write root's release.json
//	release pack <root> <out.zip>             archive an install root
//	release manifest <version> <notes-file> <archive>…  latest.json on stdout
//	release sign <file>                       <file>.sig, with $AGENTYARD_SIGNING_KEY
//
// Archives are named agentyard-<os>-<arch>.zip; the manifest points at
// them in the release of that version.
package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/guptap504/agentyard/internal/update"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "release:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: release stamp|pack|manifest|sign …")
	}
	switch cmd, a := args[0], args[1:]; {
	case cmd == "stamp" && len(a) == 3:
		if !update.IsRelease(a[1]) {
			return fmt.Errorf("%q isn't a release version", a[1])
		}
		return update.WriteRelease(a[0], update.Release{Version: a[1], Platform: a[2]})
	case cmd == "pack" && len(a) == 2:
		return update.Pack(a[0], a[1])
	case cmd == "manifest" && len(a) >= 3:
		return manifest(a[0], a[1], a[2:])
	case cmd == "sign" && len(a) == 1:
		body, err := os.ReadFile(a[0])
		if err != nil {
			return err
		}
		sig, err := update.Sign(body, os.Getenv("AGENTYARD_SIGNING_KEY"))
		if err != nil {
			return err
		}
		if err := update.VerifyWith(body, []byte(sig), update.PublicKey()); err != nil {
			return fmt.Errorf("the signing key isn't the release key built into the app: %w", err)
		}
		return os.WriteFile(a[0]+".sig", []byte(sig+"\n"), 0o644)
	}
	return fmt.Errorf("bad arguments: %q", args)
}

func manifest(version, notesFile string, archives []string) error {
	notes, err := os.ReadFile(notesFile)
	if err != nil {
		return err
	}
	m := update.Manifest{Version: version, Date: time.Now().UTC().Truncate(time.Second), Notes: strings.TrimSpace(string(notes)), Assets: map[string]update.Asset{}}
	for _, p := range archives {
		name := filepath.Base(p)
		plat, ok := strings.CutPrefix(strings.TrimSuffix(name, ".zip"), "agentyard-")
		if !ok || !strings.HasSuffix(name, ".zip") {
			return fmt.Errorf("%s isn't named agentyard-<os>-<arch>.zip", name)
		}
		f, err := os.Open(p)
		if err != nil {
			return err
		}
		h := sha256.New()
		n, err := io.Copy(h, f)
		f.Close()
		if err != nil {
			return err
		}
		m.Assets[plat] = update.Asset{Name: name, Size: n, SHA256: hex.EncodeToString(h.Sum(nil)),
			URL: "https://github.com/" + update.Repo + "/releases/download/v" + version + "/" + name}
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(m)
}
