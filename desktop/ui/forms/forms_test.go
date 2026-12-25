package forms

import (
	"slices"
	"strings"
	"testing"

	"github.com/guptap504/agentyard/desktop/core"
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

// A setup step of several lines, as mesh.yaml may have, stays one.
func TestSteps(t *testing.T) {
	long := "cat <<X\n  two\nX\n"
	for _, had := range [][]string{{"a", long, "b"}, {long}, {"a", "x\ny"}, nil} {
		if got := steps(strings.Join(had, "\n"), had); !slices.Equal(got, had) {
			t.Errorf("%q became %q", had, got)
		}
	}
	if got := steps("first\na\n"+long+"\n b ", []string{"a", long, "b"}); !slices.Equal(got, []string{"first", "a", long, "b"}) {
		t.Errorf("with one more: %q", got)
	}
	if got := steps("x\nz", []string{"x\ny"}); !slices.Equal(got, []string{"x", "z"}) {
		t.Errorf("edited: %q", got)
	}
}

// Why a login can't be forwarded is true: a harness whose login never can be
// isn't said to have none.
func TestForwardSaysWhyNot(t *testing.T) {
	m := core.Machine{Host: "box", Harnesses: []core.Choice{{ID: "one", Label: "One"}, {ID: "two", Label: "Two"}}}
	for _, x := range []struct {
		harness string
		login   *core.Login
		says    string
	}{
		{"two", &core.Login{Harness: "two", Known: true}, "Two's login can't be forwarded"},
		{"two", nil, "Two's login can't be forwarded"},
		{"one", &core.Login{Harness: "one", Known: true, ForwardFrom: "here"}, "here has no One login to forward"},
		{"one", &core.Login{Harness: "one", Known: true, Here: true, ForwardFrom: "here"}, "box has a login of its own"},
	} {
		m.Logins = nil
		if x.login != nil {
			m.Logins = []core.Login{*x.login}
		}
		cards := loginCards(m, x.harness, false, true)
		i := slices.IndexFunc(cards, func(c card) bool { return c.value == "forward" })
		if c := cards[i]; !c.off || !strings.Contains(c.warning, x.says) {
			t.Errorf("%s: off %v, %q doesn't say %q", x.harness, c.off, c.warning, x.says)
		}
	}
}
