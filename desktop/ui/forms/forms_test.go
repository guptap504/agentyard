package forms

import (
	"slices"
	"testing"
)

func TestArgs(t *testing.T) {
	for _, words := range [][]string{{"npx", "-y", "a b"}, {"sh", "-c", `echo "it's" \ here`}, {"x", ""}, {`C:\Program Files\x.exe`, `a"b`}} {
		if got := splitArgs(joinArgs(words)); !slices.Equal(got, words) {
			t.Errorf("%q became %q, through %s", words, got, joinArgs(words))
		}
	}
	if got := splitArgs(`a "b \"c\"" 'd e'`); !slices.Equal(got, []string{"a", `b "c"`, "d e"}) {
		t.Errorf("%q", got)
	}
}

func TestSecretText(t *testing.T) {
	for text, want := range map[string]bool{
		"npx -y @modelcontextprotocol/server-github":            false,
		"npx server --token-file ~/.token":                      false,
		"npx server --token $GITHUB_TOKEN":                      false,
		"npx token server-name":                                 false,
		"https://mcp.example.com/mcp?project=shop":              false,
		"npx server --api-key fake12345":                        true,
		"env GITHUB_TOKEN=fake12345 npx server":                 true,
		`curl -H "Authorization: Bearer fake12345"`:             true,
		"https://mcp.example.com/mcp?access_token=fake12345":    true,
		"https://me:fake@mcp.example.com/mcp":                   true,
		"npx server ghp_fakefakefakefakefakefakefakefakefake12": true,
	} {
		if secretText(text) != want {
			t.Errorf("%s: %v", text, !want)
		}
	}
}

func TestKeyType(t *testing.T) {
	for in, want := range map[string]string{"ssh-ed25519": "ed25519", "ecdsa-sha2-nistp256": "ecdsa 256", "sk-ssh-ed25519@openssh.com": "security key ssh-ed25519@openssh.com"} {
		if got := keyType(in); got != want {
			t.Errorf("%s: %s", in, got)
		}
	}
}
