package config

import (
	"strings"
	"testing"
)

func TestAuthModes(t *testing.T) {
	m, err := ParseMesh("mesh.yaml", []byte("defaults:\n  auth: { agy: { mode: reuse } }\nprojects:\n  a: { path: /a, auth: { agy: { mode: login } } }\n  b: { path: /b, auth: { agy: { mode: api_key, api_key: keychain:gemini } } }\n"), home)
	if err != nil {
		t.Fatal(err)
	}
	if got := m.Defaults.Auth.V["agy"].Mode; got != "reuse" {
		t.Errorf("defaults mode %q", got)
	}
	if got := m.Project("a").Overrides.Auth.V["agy"]; got.Mode != "login" || got.APIKey.Scheme != "" {
		t.Errorf("a = %+v", got)
	}
	if got := m.Project("b").Overrides.Auth.V["agy"]; got.APIKey.Name != "gemini" {
		t.Errorf("b = %+v", got)
	}
	for in, want := range map[string]string{
		"{ mode: magic }":                 `.mode: "magic" is not one of api_key, reuse, login`,
		"{ mode: api_key }":               "api_key needs api_key: keychain:<service>",
		"{ mode: login, api_key: env:K }": "login and an api_key together",
		"{ mode: reuse, token: x }":       `unknown key "token"`,
	} {
		_, err := ParseMesh("mesh.yaml", []byte("defaults:\n  auth: { agy: "+in+" }\n"), home)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", in, err)
		}
	}
}
