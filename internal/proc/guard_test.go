package proc_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// allowed are the files (slash-separated, from the repo root) that may
// start a process without going through internal/proc, and why. Keep it
// tiny: under proc's rule an interactive child (one handed this process's
// terminal) is never hidden, so interactive children need no entry.
var allowed = map[string]string{
	// The rule itself.
	"internal/proc/proc.go": "the helper",
}

// spawns are the calls that start a process, by import path.
var spawns = map[string]map[string]bool{
	"os/exec": {"Command": true, "CommandContext": true},
	"os":      {"StartProcess": true},
	"syscall": {"StartProcess": true, "ForkExec": true},
}

// TestSpawnsGoThroughProc fails when a non-test Go file outside
// internal/proc starts a process itself (exec.Command, exec.CommandContext,
// an exec.Cmd literal, os.StartProcess, syscall.StartProcess or ForkExec):
// on Windows such a child of the app or the daemon opens a console window
// on the desktop. Use proc.Command or proc.CommandContext (proc.Hide for a
// command built elsewhere).
func TestSpawnsGoThroughProc(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	seen := 0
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
			case rel == "skeleton": // the historical prototype, its own module
				return filepath.SkipDir
			}
			return nil
		}
		if filepath.Ext(path) != ".go" || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		seen++
		if _, ok := allowed[rel]; ok {
			return nil
		}
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		// The names this file imports the spawning packages as.
		names := map[string]string{} // local name → import path
		for _, im := range f.Imports {
			p, _ := strconv.Unquote(im.Path.Value)
			if _, ok := spawns[p]; !ok {
				continue
			}
			n := p[strings.LastIndex(p, "/")+1:]
			if im.Name != nil {
				n = im.Name.Name
			}
			names[n] = p
		}
		if len(names) == 0 {
			return nil
		}
		sel := func(e ast.Expr) (pkg, name string) {
			s, ok := e.(*ast.SelectorExpr)
			if !ok {
				return "", ""
			}
			id, ok := s.X.(*ast.Ident)
			if !ok {
				return "", ""
			}
			return names[id.Name], s.Sel.Name
		}
		ast.Inspect(f, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.CallExpr:
				if pkg, name := sel(n.Fun); spawns[pkg][name] {
					use := "proc.Command"
					if name == "CommandContext" {
						use = "proc.CommandContext"
					}
					t.Errorf("%s: %s.%s starts a process outside internal/proc: use %s (on Windows a console window opens for it otherwise)",
						fset.Position(n.Pos()), filepath.Base(pkg), name, use)
				}
			case *ast.CompositeLit:
				if pkg, name := sel(n.Type); pkg == "os/exec" && name == "Cmd" {
					t.Errorf("%s: an exec.Cmd literal starts a process outside internal/proc: build it with proc.Command, or pass it to proc.Hide", fset.Position(n.Pos()))
				}
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if seen < 100 {
		t.Fatalf("only %d Go files under %s: the walk missed the tree", seen, root)
	}
}
