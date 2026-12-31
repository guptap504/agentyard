package harness_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/guptap504/agentyard/internal/harness"
	_ "github.com/guptap504/agentyard/internal/harness/all"
)

// allow are the parts of string literals outside the adapters that may
// name a harness token, by file (slash-separated, from the repo root),
// because they aren't a harness choice ("*": the whole file). Keep it tiny.
var allow = map[string][]string{
	// Where `agentyard skills install` puts agentyard's skill for each
	// coding agent the user has, agentyard's harness or not: Claude
	// Code's and Gemini CLI's own skill folders.
	"internal/cli/skills.go": {"*"},
	// How to add agentyard's MCP server to the user's own Claude Code (an
	// MCP client, not an agent agentyard runs).
	"internal/cli/mcpserve.go": {"claude mcp add agentyard -- agentyard mcp"},
	// Where a user of a connector signs in with Google, whose address an
	// adapter's login has too.
	"internal/connectors/lua.go": {"https://oauth2.googleapis.com/token"},
	// The test stand-in for the model APIs harnesses call: it speaks
	// providers' wire formats (Google's Gemini API among them), not a
	// choice of harness.
	"internal/harness/mockmodel/mockmodel.go":   {"*"},
	"internal/harness/mockmodel/front/front.go": {"*"}, // and plays their hosts
}

// TestHarnessNamesStayInAdapters fails if any non-test Go file outside
// internal/harness/<adapter>/ names something an adapter declares (Info.Tokens: its
// name, binary, config variables, API hosts, …). Everything else asks
// the registry. Import paths and struct tags (data formats) don't count.
func TestHarnessNamesStayInAdapters(t *testing.T) {
	var toks []string
	for _, a := range harness.All() {
		toks = append(toks, a.Info().Name, a.Info().Binary)
		toks = append(toks, a.Info().Tokens...)
		toks = append(toks, launchFlags(t, a)...)
	}
	re := tokenRE(toks)
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	adapters := map[string]bool{}
	for _, a := range harness.All() {
		adapters[a.Info().Name] = true
	}
	check := func(rel string, pos string, lit string) {
		for _, ok := range allow[rel] {
			if ok == "*" {
				return
			}
			lit = strings.ReplaceAll(lit, ok, "")
		}
		m := re.FindString(lit)
		if m == "" {
			return
		}
		t.Errorf("%s: %q names %q: ask the harness registry (or add it to the adapter)", pos, lit, strings.Trim(m, " "))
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
			if dir, ok := strings.CutPrefix(rel, "internal/harness/"); ok && (adapters[dir] || dir == "all") {
				return filepath.SkipDir
			}
			return nil
		}
		switch ext := filepath.Ext(path); {
		case ext == ".go" && !strings.HasSuffix(path, "_test.go"):
			fset := token.NewFileSet()
			f, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
			if err != nil {
				return err
			}
			skip := map[*ast.BasicLit]bool{}
			ast.Inspect(f, func(n ast.Node) bool {
				switch n := n.(type) {
				case *ast.ImportSpec:
					skip[n.Path] = true
				case *ast.Field:
					if n.Tag != nil {
						skip[n.Tag] = true
					}
				case *ast.BasicLit:
					if n.Kind == token.STRING && !skip[n] {
						if s, err := strconv.Unquote(n.Value); err == nil {
							check(rel, fset.Position(n.Pos()).String(), s)
						}
					}
				}
				return true
			})
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// genericFlags are flags of harness command lines that agentyard's own
// commands (or other tools') have too, so they name no harness.
var genericFlags = map[string]bool{"-i": true, "--model": true, "--settings": true, "--": true, "--session": true, "--last": true}

// launchFlags are the flags of a's command lines, in each isolation it
// runs in (how it continues a conversation among them): only its adapter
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

// tokenRE matches any of toks as a whole word, case-sensitively.
func tokenRE(toks []string) *regexp.Regexp {
	slices.SortFunc(toks, func(a, b string) int {
		if len(a) != len(b) {
			return len(b) - len(a) // longest first
		}
		return strings.Compare(a, b)
	})
	var alt []string
	for _, t := range slices.Compact(toks) {
		if t != "" {
			alt = append(alt, regexp.QuoteMeta(t))
		}
	}
	return regexp.MustCompile(`(?:^|[^A-Za-z0-9_])(?:` + strings.Join(alt, "|") + `)(?:$|[^A-Za-z0-9_])`)
}
