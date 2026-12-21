package creds

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/testpath"
)

// A harness's Command is tried after its login file, and a Lookup adds
// what the harness's service says about the login to its fields.
func TestOwnCommandAndLookup(t *testing.T) {
	var looked string
	h := &harness.HostLogin{
		File:    ".tool/login.json",
		Command: []string{"othertool", "auth", "token"},
		Parse: func(b []byte) (harness.Login, error) {
			tok := strings.TrimSpace(string(b))
			if tok == "" {
				return harness.Login{}, ErrNoLogin
			}
			return harness.Login{AccessToken: tok}, nil
		},
		Lookup: func(_ context.Context, tok string) (harness.LoginMeta, error) {
			looked = tok
			return harness.LoginMeta{API: "https://api.example.test"}, nil
		},
	}
	var ran []string
	run := func(_ context.Context, name string, args ...string) ([]byte, error) {
		ran = append(ran, name+" "+strings.Join(args, " "))
		if name == "othertool" {
			return []byte("tok_from_command\n"), nil
		}
		return nil, errors.New("exit status 44")
	}
	home := t.TempDir()
	src := Own(h, func(string) string { return "" }, run, "linux", home)
	l, err := src.Login(context.Background())
	if err != nil || l.AccessToken != "tok_from_command" || l.API != "https://api.example.test" || looked != "tok_from_command" {
		t.Fatalf("login %v %v (looked up %q, ran %v)", l, err, looked, ran)
	}
	// The file, when there is one, comes first.
	os.MkdirAll(filepath.Join(home, ".tool"), 0o700)
	os.WriteFile(filepath.Join(home, ".tool", "login.json"), []byte("tok_from_file"), 0o600)
	ran = nil
	if l, err := src.Login(context.Background()); err != nil || l.AccessToken != "tok_from_file" || len(ran) != 0 {
		t.Fatalf("login %v %v (ran %v)", l, err, ran)
	}
	// A failed lookup leaves the login as it is.
	h.Lookup = func(context.Context, string) (harness.LoginMeta, error) {
		return harness.LoginMeta{}, errors.New("offline")
	}
	if l, err := Own(h, func(string) string { return "" }, run, "linux", home).Login(context.Background()); err != nil || l.AccessToken != "tok_from_file" || l.API != "" {
		t.Fatalf("lookup failed: %v %v", l, err)
	}
}

// A Header credential's value (the secret as HeaderFormat says) is written
// beside its secret, private, for smolvm to set as a whole header.
func TestHeaderFile(t *testing.T) {
	f := filepath.Join(t.TempDir(), "tok")
	os.WriteFile(f, []byte("gho_secret\n"), 0o600)
	c := spec.Credential{File: f, Header: "Authorization", HeaderFormat: "Bearer %s"}
	if err := writeHeader(c); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(c.HeaderFile())
	fi, _ := os.Stat(c.HeaderFile())
	if err != nil || string(b) != "Bearer gho_secret" || (testpath.UnixModes && fi.Mode().Perm() != 0o600) {
		t.Fatalf("%q %v %v", b, err, fi.Mode())
	}
	if err := writeHeader(spec.Credential{File: f}); err != nil {
		t.Fatal(err)
	}
}
