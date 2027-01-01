package harness_test

import (
	"cmp"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"unicode"

	"github.com/guptap504/agentyard/internal/harness"
	_ "github.com/guptap504/agentyard/internal/harness/all"
)

// allow are what may name a harness outside its script, by file or folder
// (slash-separated, from the repo root), with the reason. Keep it tiny.
var allow = map[string][]string{
	// A field of what goes between agentyards, which older ones read and
	// write by this name.
	"internal/control/control.go": {"claude_login"},
	// Where a user of a connector signs in with Google, whose address a
	// harness's login has too.
	"internal/connectors/lua.go": {"https://oauth2.googleapis.com/token"},
	// The stand-in for model services speaks the protocol of Google's Gemini
	// API, which a harness has in its folders' names.
	"internal/harness/mockmodel/": {"gemini"},
}

// TestHarnessNamesStayInScripts fails if Go code that isn't a test names a
// harness: by its name, label, short name or binary, or by something else its
// script says is its own (Info.Tokens: config variables, API hosts, …; the flags
// of its command lines). That's for texts, comments, struct tags and the names of
// things and files alike. Everything asks the registry, and a comment says what
// some harness does, not which.
func TestHarnessNamesStayInScripts(t *testing.T) {
	var names, toks, flags []string
	adapters := map[string]bool{}
	for _, a := range harness.All() {
		in := a.Info()
		adapters[in.Name] = true
		names = append(names, in.Name, in.Label, in.Short, in.Binary)
		toks = append(toks, in.Tokens...)
		flags = append(flags, launchFlags(t, a)...)
	}
	toks = append(toks, names...)
	text, comment, ident := tokenRE(slices.Concat(toks, flags)), tokenRE(toks), identRE(names)
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	check := func(re *regexp.Regexp, rel, pos, what, s string) {
		for at, oks := range allow {
			if at == rel || strings.HasSuffix(at, "/") && strings.HasPrefix(rel, at) {
				for _, ok := range oks {
					s = regexp.MustCompile("(?i)"+regexp.QuoteMeta(ok)).ReplaceAllString(s, "")
				}
			}
		}
		if m := re.FindString(s); m != "" {
			t.Errorf("%s: %s names %q: ask the harness registry, and have the script say what's missing (or for a comment, say what some harnesses do)", pos, what, strings.TrimSpace(m))
		}
	}
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel := filepath.ToSlash(strings.TrimPrefix(path, root+string(filepath.Separator)))
		if d.IsDir() {
			name := d.Name()
			switch {
			case path == root:
				return nil
			case strings.HasPrefix(name, ".") || name == "node_modules" || name == "testdata" || name == "vendor" || name == "third_party" || name == "dist":
				return filepath.SkipDir
			case rel == "skeleton": // where the removed prototype was: e2e keeps its untracked fixture repos there
				return filepath.SkipDir
			}
			if dir, ok := strings.CutPrefix(rel, "internal/harness/"); ok && (adapters[dir] || dir == "score") {
				return filepath.SkipDir
			}
			return nil
		}
		if filepath.Ext(path) == ".md" && strings.HasPrefix(rel, "internal/") { // a text in the program, such as its skill
			b, err := os.ReadFile(path)
			check(text, rel, rel, "the text", string(b))
			return err
		}
		if filepath.Ext(path) != ".go" || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		check(ident, rel, rel, "the file", strings.TrimSuffix(d.Name(), ".go"))
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution|parser.ParseComments)
		if err != nil {
			return err
		}
		at := func(n ast.Node) string { return fset.Position(n.Pos()).String() }
		for _, g := range f.Comments {
			for _, c := range g.List {
				check(comment, rel, at(c), "a comment", c.Text)
			}
		}
		skip := map[*ast.BasicLit]bool{}
		ast.Inspect(f, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.ImportSpec:
				skip[n.Path] = true
			case *ast.Field:
				if n.Tag != nil {
					skip[n.Tag] = true
					check(ident, rel, at(n.Tag), "a struct tag", n.Tag.Value)
				}
			case *ast.Ident:
				check(ident, rel, at(n), "the name "+n.Name, n.Name)
			case *ast.BasicLit:
				if n.Kind == token.STRING && !skip[n] {
					if s, err := strconv.Unquote(n.Value); err == nil {
						check(text, rel, at(n), strconv.Quote(s), s)
					}
				}
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// The check finds what it's for, and no more.
func TestWhatNamesAHarness(t *testing.T) {
	names := []string{"longname", "Long Name", "ab", "abc"}
	words, ident := tokenRE(append(names, ".longname", "LONG_HOME")), identRE(names)
	for s, want := range map[string]bool{
		"as Longname does": true, "longname's": true, "a Long Name of it": true, "~/.longname/x": true, "$LONG_HOME": true, "ab asks": true, "(ab)": true, "abc": true,
		"Ab ovo": false, "cab": false, "longnames": false, "ABs": false, "abcd": false,
	} {
		if words.MatchString(s) != want {
			t.Errorf("the text %q: %v", s, !want)
		}
	}
	for s, want := range map[string]bool{
		"LongnameLogin": true, "hasLongName": true, "long_name": true, "isAbc": true, "abc": true, "AbcLogin": true, "json:\"abc_login\"": true,
		"ab": false, "fabcd": false, "Abcissa": false, "math": false,
	} {
		if ident.MatchString(s) != want {
			t.Errorf("the name %q: %v", s, !want)
		}
	}
}

// genericFlags are flags of harness command lines that agentyard's own
// commands (or other tools') have too, so they name no harness.
var genericFlags = map[string]bool{"-i": true, "--model": true, "--settings": true, "--": true, "--session": true, "--last": true}

// launchFlags are the flags of a's command lines, in each isolation it
// runs in (how it continues a conversation among them): only its script
// may write them, so a broker can't hardcode one harness's --continue.
func launchFlags(t *testing.T, a harness.Adapter) []string {
	var out []string
	for _, iso := range a.Info().Isolations {
		c, err := a.Configure(harness.Input{
			Name: "x", Home: t.TempDir(), StateDir: t.TempDir(), GuestState: "/state", Workdir: "/workspace", Project: t.TempDir(),
			Isolation: iso, Sandbox: "a sandbox", OS: "linux", Version: a.Info().Version, Session: "resume", Model: "m",
			Permissions: harness.Permissions{Mode: harness.PermSkip},
			Agentyard:   harness.MCPServer{Name: "agentyard", Command: []string{"agentyard", "guest", "mcp"}}, HookExe: "agentyard",
			Auth: harness.AuthInput{Mode: a.Auth().Default, Default: a.Auth().Default == ""},
		})
		if err != nil {
			t.Fatalf("%s in %s: %v", a.Info().Name, iso, err)
		}
		for _, arg := range append(c.Launch.Argv, c.Launch.Continue...) {
			if f, _, _ := strings.Cut(arg, "="); strings.HasPrefix(f, "-") && !genericFlags[f] {
				out = append(out, f)
			}
		}
	}
	return out
}

// tokenRE matches any of toks as a whole word, in small letters or big: but one
// of two letters only as it is, which may be a word else.
func tokenRE(toks []string) *regexp.Regexp {
	slices.SortFunc(toks, func(a, b string) int {
		return cmp.Or(cmp.Compare(len(b), len(a)), cmp.Compare(a, b)) // longest first
	})
	var alt []string
	for _, t := range slices.Compact(toks) {
		switch {
		case len(t) > 2:
			alt = append(alt, `(?i:`+regexp.QuoteMeta(t)+`)`)
		case t != "":
			alt = append(alt, regexp.QuoteMeta(t))
		}
	}
	return regexp.MustCompile(`(?:^|[^A-Za-z0-9_])(?:` + strings.Join(alt, "|") + `)(?:$|[^A-Za-z0-9_])`)
}

// identRE matches the name of a thing with any of names in it, as a word of its
// own: claudeLogin, HasClaude, claude_login. One of two letters may be anything.
func identRE(names []string) *regexp.Regexp {
	var alt []string
	for _, n := range names {
		words := strings.FieldsFunc(n, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
		if len(strings.Join(words, "")) < 3 {
			continue
		}
		small, big := strings.ToLower(strings.Join(words, "_?")), ""
		for _, w := range words {
			big += strings.ToUpper(w[:1]) + w[1:] + "_?"
		}
		alt = append(alt, `(?:^|[^a-zA-Z])`+small+`(?:$|[^a-z])`, strings.TrimSuffix(big, "_?")+`(?:$|[^a-z])`, `(?:^|[^A-Z])`+strings.ToUpper(small)+`(?:$|[^A-Z])`)
	}
	return regexp.MustCompile(strings.Join(alt, "|"))
}
