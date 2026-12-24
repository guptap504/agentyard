package vcs

import (
	"slices"
	"strings"
	"testing"
)

// Git's status names files as an agent named them: no record may be taken
// for another, nor stop the pane.
func FuzzParseStatus(f *testing.F) {
	f.Add([]byte("# branch.oid abc\x00# branch.head main\x00# branch.ab +1 -2\x001 .M N... 100644 100644 100644 a b sub/a b\x002 R. N... 1 1 1 a b R100 sub/new\nline\x00sub/old\x00u UU N... 1 1 1 1 a b c sub/x\x00? sub/ y\x00"), "sub/")
	f.Add([]byte("? \x00?\x00#\x00# \x001 \x002 R. N... 1 1 1 a b R100 x"), "")
	f.Fuzz(func(t *testing.T, out []byte, pre string) {
		var st Status
		files, _ := parseStatus(out, pre, &st)
		if len(files) > MaxFiles {
			t.Errorf("%d files", len(files))
		}
		recs := strings.Split(string(out), "\x00")
		for _, x := range files {
			if len(x.Index) == 0 || len(x.Work) == 0 {
				t.Errorf("%+v has no state", x)
			}
			if !slices.ContainsFunc(recs, func(r string) bool { return strings.HasSuffix(r, pre+x.Path) }) {
				t.Errorf("%q isn't one git named", x.Path)
			}
		}
	})
}
