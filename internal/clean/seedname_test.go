package clean

import (
	"path/filepath"
	"testing"
	"unicode/utf8"
)

// A seed's long name is cut between characters, not inside one: the cut
// falls in the middle of a 界 here (three bytes, from byte 14).
func TestSeedNameCutsWholeCharacters(t *testing.T) {
	for name, want := range map[string]string{
		"0123456789abcdef0123456789": "0123456789abcde…",
		"0123456789abcd界界界界":         "0123456789abcd…",
		"short":                      "short",
		"界界界界界界":                     "界界界界界界", // 18 bytes: not long
	} {
		got := seedName(filepath.Join("seeds", name))
		if got != want || !utf8.ValidString(got) {
			t.Errorf("seedName(%q) = %q, want %q", name, got, want)
		}
	}
}
