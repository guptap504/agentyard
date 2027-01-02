// Package rexhome names agentyard's own Rex server, the one place that
// says which server agentyard uses. Each agentyard home has one server of
// its own, with its socket, saved sessions and config under <home>/rex, so
// all agentyard keeps is in one folder (one volume, one backup, one
// reset), two homes on a machine never share a server, and your own Rex
// config never applies to agents.
//
//	<home>/rex/_server.sock   the socket (Unix); a named pipe on Windows
//	<home>/rex/state/         its saved sessions and log (rex --state-dir)
//	<home>/rex/init.lua       its config, written by agentyard
//
// $AGENTYARD_REX_SERVER, or the global -S, names another server instead
// (tests, special setups).
package rexhome

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// EnvServer names a Rex server (rex -S) to use instead of the home's own.
const EnvServer = "AGENTYARD_REX_SERVER"

// CheckSession labels the short-lived session the daemon runs a check in
// (macOS permissions): never an agent's, whose names have no underscore.
const CheckSession = "agentyard_check"

// SignInSession begins the label of the session a harness's sign-in runs
// in (…_<harness>): the user's own terminal, never an agent's, so no agent can
// read it or type into it.
const SignInSession = "agentyard_signin_"

// ShellsSession begins the label of the session with the machine's own shells
// (…_<the server's instance>): the user's, never an agent's.
const ShellsSession = "agentyard_shells_"

// Dir is where the home's Rex server keeps everything.
func Dir(home string) string { return filepath.Join(home, "rex") }

// StateDir is the server's --state-dir: its saved sessions, scrollback and
// log.
func StateDir(home string) string { return filepath.Join(Dir(home), "state") }

// ConfigFile is the server's --config.
func ConfigFile(home string) string { return filepath.Join(Dir(home), "init.lua") }

// InfoFile is what the daemon last started: the server's pid and address.
func InfoFile(home string) string { return filepath.Join(Dir(home), "server.json") }

// Socket is the server's Unix socket. Its name has an underscore, which no
// project name has, so it can't be a rex: vm agent's socket in the same
// folder (rex/<project>.sock).
func Socket(home string) string { return filepath.Join(Dir(home), "_server.sock") }

// PipeName is the server's named pipe on Windows, where Rex takes no
// unix:// address: one per home, from the home's path (Windows paths
// ignore case).
func PipeName(home string) string {
	p := filepath.Clean(home)
	if abs, err := filepath.Abs(p); err == nil {
		p = abs
	}
	sum := sha256.Sum256([]byte(strings.ToLower(p)))
	return "agentyard-rex-" + hex.EncodeToString(sum[:])[:16]
}

// Addr is the home's own server's address, as rex -S takes it.
func Addr(home string) string { return addrFor(runtime.GOOS, home) }

func addrFor(goos, home string) string {
	if goos == "windows" {
		return "npipe:////./pipe/" + PipeName(home)
	}
	return "unix://" + filepath.ToSlash(Socket(home))
}

// Server is the server agentyard uses for home: override (the -S flag or
// $AGENTYARD_REX_SERVER) when it's set, else the home's own.
func Server(home, override string) string {
	if override != "" {
		return override
	}
	return Addr(home)
}

// Own reports whether addr is home's own server.
func Own(home, addr string) bool { return addr == Addr(home) }

// MaxSocket is the longest Unix socket path every Unix takes (macOS's
// sun_path is 104 bytes, with the NUL).
const MaxSocket = 103

// Check says why the home's own server can't listen here ("" if it can):
// a home whose path makes the socket's too long.
func Check(home string) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	if s := Socket(home); len(s) > MaxSocket {
		return fmt.Errorf("agentyard's Rex socket %s would be %d bytes, more than a Unix socket takes (%d): use a shorter AGENTYARD_HOME, or name a server with %s", s, len(s), MaxSocket, EnvServer)
	}
	return nil
}

// Config is init.lua as agentyard writes it. It sets nothing: an empty
// config is Rex's defaults, and it keeps your own init.lua (and REX_CONFIG)
// away from agents' sessions.
const Config = `-- agentyard's own Rex server reads this file, not your Rex config.
-- agentyard writes it at every daemon start: edits here don't last.
`

// WriteConfig makes the server's folder (owner only) and writes init.lua
// when it differs.
func WriteConfig(home string) error {
	if err := os.MkdirAll(Dir(home), 0o700); err != nil {
		return err
	}
	_ = os.Chmod(Dir(home), 0o700)
	if b, err := os.ReadFile(ConfigFile(home)); err == nil && string(b) == Config {
		return nil
	}
	tmp := ConfigFile(home) + ".new"
	if err := os.WriteFile(tmp, []byte(Config), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, ConfigFile(home))
}

// StateKey is the folder name Rex keeps one server's sessions under, in
// its state dir (state/servers/<key>): the sha256 of its address.
func StateKey(addr string) string {
	sum := sha256.Sum256([]byte(addr))
	return hex.EncodeToString(sum[:])
}
