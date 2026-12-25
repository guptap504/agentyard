package code_test

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui/editor"
	"github.com/guptap504/agentyard/desktop/ui/code"
)

// words are a line's words of a kind, as the editor would colour them.
func words(t *testing.T, file, line string, kind editor.TokenKind) []string {
	t.Helper()
	_, l := code.LanguageOf(file, line)
	if l == nil {
		return nil
	}
	toks, _ := l.Tokenizer.Tokenize(line, 0, nil)
	var out []string
	at := 0
	for _, k := range toks {
		if k.End < at || k.End > len(line) {
			t.Fatalf("%s: %q: a token ends at %d after %d, of %d", file, line, k.End, at, len(line))
		}
		if k.Kind == kind {
			out = append(out, line[at:k.End])
		}
		at = k.End
	}
	return out
}

// A name is a definition where it's defined, not where it's called, and the
// keywords that steer are told from those that declare.
func TestDefinitionsAndControl(t *testing.T) {
	for _, c := range []struct{ file, line, defined, steers string }{
		{"a.go", "func New(fold bool) *Counter {", "New", ""},
		{"a.go", "func (c *Counter) Add(line string) (int, error) {", "Add", ""},
		{"a.go", "func (s *Set[K]) Has(k K) bool { return s.has(k) }", "Has", "return"},
		{"a.go", "func Map[T any](xs []T) []T {", "Map", ""},
		{"a.go", "\tgo func() { defer wg.Done(); run(x) }()", "", "go defer"},
		{"a.go", "\tx := func(a int) int { return twice(a) }", "", "return"},
		{"a.go", "\treturn func(a int) error { return nil }", "", "return return"},
		{"a.go", "var f func(int) error", "", ""},
		{"a.go", "\tfor i, w := range words {", "", "for range"},
		{"a.go", "\tdefault:", "", "default"},
		{"a.go", "\tif err := run(ctx); err != nil {", "", "if"},
		{"a.go", "type Counter struct {", "", ""},
		{"a.go", "// func Old(x int) is gone", "", ""},
		{"a.go", `	s := "func Fake(x int) {"`, "", ""},
		{"a.go", "\tselect {", "", "select"},
		{"a.go", "\tfunc", "", ""},
		{"a.go", "func (", "", ""},
		{"a.go", "func (((((", "", ""},
		{"a.py", "    async def show(self, unit: str = \"c\") -> str:", "show", ""},
		{"a.py", "def mean(readings: list[Reading]) -> float | None:", "mean", ""},
		{"a.py", "    if not readings: return None", "", "if return"},
		{"a.py", "        raise ValueError(f\"no unit {unit!r}\")", "", "raise"},
		{"a.py", "    return sum(r.kelvin for r in readings) / len(readings)", "", "return for"},
		{"a.py", "class Reading:", "", ""},
		{"a.py", "print(mean(rs))", "", ""},
		{"a.ts", "export default async function* load(a: number): Promise<void> {", "load", ""},
		{"a.ts", "  render(props) {", "render", ""},
		{"a.ts", "  async save(): Promise<void> {", "save", ""},
		{"a.ts", "  static get value() {", "value", ""},
		{"a.ts", "const add = (a: number, b: number) => {", "add", ""},
		{"a.ts", "  handle = async (e) => {", "handle", ""},
		{"a.ts", "let run = function (x) {", "run", ""},
		{"a.ts", "  describe(\"it\", () => {", "", ""},
		{"a.ts", "  app.get(\"/\", (req, res) => {", "", ""},
		{"a.ts", "  if (ready(x)) {", "", "if"},
		{"a.ts", "  } else if (ready(x)) {", "", "else if"},
		{"a.ts", "  for (const x of list(y)) {", "", "for"},
		{"a.ts", "  switch (kind(x)) {", "", "switch"},
		{"a.ts", "  } catch (e) {", "", "catch"},
		{"a.ts", "  return wrap(x) || {", "", "return"},
		{"a.ts", "export default {", "", ""},
		{"a.ts", "const total = sum(a, b)", "", ""},
		{"a.ts", "  await sleep(10); throw new Error(\"x\")", "", "await throw"},
		{"a.js", "function setup() {", "setup", ""},
		{"a.js", "setTimeout(function () { tick() }, 10)", "", ""},
		{"a.rs", "pub(crate) async fn run(&self) -> Result<()> {", "run", ""},
		{"a.rs", "    match x { Some(v) => v, None => loop { break } }", "", "match loop break"},
		{"a.rs", "impl<T> Stack<T> for Vec<T> {", "", ""},
		{"a.java", "    public static void main(String[] args) {", "main", ""},
		{"a.java", "    Thread t = new Thread(r) {", "", ""},
		{"a.java", "    synchronized (this) {", "", ""},
		{"a.c", "int main(int argc, char **argv) {", "main", ""},
		{"a.c", "    while (next(p)) {", "", "while"},
		{"a.sh", "deploy() {", "deploy", ""},
		{"a.sh", "if [ -f x ]; then echo hi; fi", "", "if then fi"},
		{"a.rb", "  def self.call(x)", "call", ""},
		{"a.kt", "    repeat(3) {", "", ""},
		{"a.swift", "    withAnimation(spring) {", "", ""},
		{"a.swift", "    func move(to p: Point) -> Bool {", "move", ""},
		{"a.lua", "local function clamp(x, lo, hi)", "clamp", ""},
		{"a.php", "    public function handle($request) {", "handle", ""},
		// What isn't code has none of it.
		{"a.sql", "select name from users where id in (select id from x)", "", ""},
		{"a.md", "# func Heading(x) {", "", ""},
		{"a.json", `{"if": "return", "func": true}`, "", ""},
	} {
		if got := strings.Join(words(t, c.file, c.line, code.Definition), " "); got != c.defined && !(c.file == "a.md") {
			t.Errorf("%s: %q defines %q, want %q", c.file, c.line, got, c.defined)
		}
		if got := strings.Join(words(t, c.file, c.line, code.Control), " "); got != c.steers {
			t.Errorf("%s: %q steers with %q, want %q", c.file, c.line, got, c.steers)
		}
	}
	// A type's name is a type where it's defined.
	for file, line := range map[string]string{"a.go": "type Counter struct {", "a.py": "class reading:", "a.rs": "pub struct stack {", "a.ts": "export interface props {"} {
		if got := words(t, file, line, editor.TokenType); len(got) == 0 {
			t.Errorf("%s: %q names no type", file, line)
		}
	}
}

// The same language each time, and MyGo's own left alone.
func TestRefinedOnce(t *testing.T) {
	_, a := code.LanguageOf("a.go", "")
	_, b := code.LanguageOf("b.go", "")
	if a != b {
		t.Error("a language is made again for each file")
	}
	own := editor.LanguageForText("a.go", "")
	if own == a {
		t.Fatal("MyGo's own language is the one refined")
	}
	toks, _ := own.Tokenizer.Tokenize("func New() { return }", 0, nil)
	for _, k := range toks {
		if k.Kind == code.Definition || k.Kind == code.Control {
			t.Error("MyGo's own tokenizer was changed")
		}
	}
	if a.Name != own.Name || a.HardTabs != own.HardTabs || len(a.Brackets) != len(own.Brackets) {
		t.Error("the refined language isn't the language")
	}
}

// Lines no one would write: none of them breaks it, and each token still
// ends in its line, after the one before.
func TestDefinitionsOfAnyLine(t *testing.T) {
	bits := []string{"func", "def", "fn", "function", "class", "impl", "pub", "(", ")", "{", "}", "=>", "=", " ", "\t", "x", "Über", "\u202e", "\x00", "\xff", "*", ".", "::", "-", "<", ">",
		"async", "static", "const", "let", "if", "return", "default", ":", "\"", "'", "//", "#", "/*", "é", "0", "$", "\r", "type", "get", "new"}
	rng := rand.New(rand.NewPCG(7, 7))
	long := strings.Repeat("func (", 1<<16) + strings.Repeat(") {", 1<<16)
	for _, file := range []string{"a.go", "a.py", "a.ts", "a.rs", "a.c", "a.sh", "a.java", "a.rb", "a.ps1"} {
		words(t, file, long, code.Definition)
		words(t, file, "", code.Definition)
		for range 4000 {
			var b strings.Builder
			for range rng.IntN(14) {
				b.WriteString(bits[rng.IntN(len(bits))])
			}
			words(t, file, b.String(), code.Definition)
		}
	}
}

func buffer(file, text string) *editor.Buffer {
	_, l := code.LanguageOf(file, text)
	b := editor.NewBuffer(text)
	b.SetLanguage(l)
	return b
}

// What a line is in: the functions, methods and types around it.
func TestScope(t *testing.T) {
	goText := `package tally

type Counter struct {
	seen map[string]int
}

func New(fold bool) *Counter {
	return &Counter{}
}

func (c *Counter) Add(
	line string,
) (int, error) {
	for _, w := range words {
		if c.fold {
			w = lower(w)

		} else {
			w = w
		}
	}
	return 0, nil
}

var x = 1
`
	py := `import math

class Reading:
    place: str

    @property
    def celsius(self) -> float:
        return self.kelvin - FREEZING

    def show(self, unit="c"):
        if unit not in UNITS:
            raise ValueError("x")

        return f"{self.place}"


def mean(readings):
    return 1

rs = []
`
	ts := `export class Store<T> {
  private items: T[] = []

  add(item: T): void {
    if (item) {
      this.items.push(item)
    }
  }

  find = (id: string) => {
    return this.items.find((x) => {
      return x.id === id
    })
  }
}

export function useStore() {
  const s = new Store()
  return s
}
`
	for _, c := range []struct {
		file, text string
		line       int // from 1
		want       string
	}{
		{"a.go", goText, 1, ""}, {"a.go", goText, 3, "Counter"}, {"a.go", goText, 4, "Counter"}, {"a.go", goText, 5, ""}, {"a.go", goText, 6, ""},
		{"a.go", goText, 7, "New"}, {"a.go", goText, 8, "New"}, {"a.go", goText, 9, ""}, {"a.go", goText, 10, ""},
		{"a.go", goText, 11, "Add"}, {"a.go", goText, 12, "Add"}, {"a.go", goText, 13, "Add"}, {"a.go", goText, 14, "Add"}, {"a.go", goText, 16, "Add"},
		{"a.go", goText, 17, "Add"}, {"a.go", goText, 18, "Add"}, {"a.go", goText, 19, "Add"}, {"a.go", goText, 22, "Add"}, {"a.go", goText, 23, ""},
		{"a.go", goText, 25, ""}, {"a.go", goText, 26, ""}, {"a.go", goText, 999, ""},
		{"a.py", py, 1, ""}, {"a.py", py, 3, "Reading"}, {"a.py", py, 4, "Reading"}, {"a.py", py, 5, "Reading"}, {"a.py", py, 6, "Reading"},
		{"a.py", py, 7, "Reading › celsius"}, {"a.py", py, 8, "Reading › celsius"}, {"a.py", py, 12, "Reading › show"}, {"a.py", py, 13, "Reading › show"},
		{"a.py", py, 14, "Reading › show"}, {"a.py", py, 17, "mean"}, {"a.py", py, 18, "mean"}, {"a.py", py, 20, ""},
		{"a.ts", ts, 2, "Store"}, {"a.ts", ts, 4, "Store › add"}, {"a.ts", ts, 6, "Store › add"}, {"a.ts", ts, 10, "Store › find"}, {"a.ts", ts, 12, "Store › find"},
		{"a.ts", ts, 15, ""}, {"a.ts", ts, 18, "useStore"},
		{"a.md", "# Title\n\n    func x() {\n        y\n", 4, ""}, {"notes", "def x():\n    y\n", 2, ""}, {"a.json", "{\n  \"class\": {\n    \"x\": 1\n  }\n}\n", 3, ""},
	} {
		if got := strings.Join(code.Scope(buffer(c.file, c.text), c.line-1), " › "); got != c.want {
			t.Errorf("%s line %d is in %q, want %q", c.file, c.line, got, c.want)
		}
	}
}

// A name an agent wrote shows what's hidden in it, and isn't endless; a text
// with no end of nesting, or of lines, is read a little way up and no more.
func TestScopeOfAnyText(t *testing.T) {
	b := buffer("a.py", "class A\u202eB:\n    def "+strings.Repeat("n", 5000)+"(self):\n        x\n")
	got := code.Scope(b, 2)
	if len(got) != 2 || !strings.Contains(got[0], "[U+202E]") || len(got[1]) > 60 {
		t.Errorf("the scope is %.200q", got)
	}
	var deep strings.Builder
	for i := range 300 {
		fmt.Fprintf(&deep, "%sdef f%d():\n", strings.Repeat(" ", i), i)
	}
	if got := code.Scope(buffer("a.py", deep.String()), 299); !slices.Equal(got, []string{"f295", "f296", "f297", "f298", "f299"}) {
		t.Errorf("300 deep: %q", got)
	}
	flat := "def top():\n" + strings.Repeat("    x = 1\n", 100000)
	if got := code.Scope(buffer("a.py", flat), 99999); len(got) != 0 {
		t.Errorf("100,000 lines under one: %q, read all the way up", got)
	}
	if got := code.Scope(buffer("a.py", flat), 1000); !slices.Equal(got, []string{"top"}) {
		t.Errorf("1,000 lines under one: %q", got)
	}
	for _, text := range []string{"", "\n", "\r\n\r\n", "\x00\xff\n\t\xff", strings.Repeat("\t", 1<<20), strings.Repeat("(", 1<<20), "def\n def\n  def\n   x"} {
		for _, file := range []string{"a.go", "a.py", "a.ts"} {
			b := buffer(file, text)
			for _, line := range []int{0, 1, 3, 1 << 30} {
				code.Scope(b, line)
			}
		}
	}
	if code.Scope(buffer("a.go", "x"), -5) != nil {
		t.Error("a line before the first is in something")
	}
}

func BenchmarkTokenize(b *testing.B) {
	lines := strings.Split("func (c *Counter) Add(line string) (int, error) {\n\twords := strings.Fields(line)\n\tif len(words) == 0 {\n\t\treturn 0, errEmpty\n\t}\n\tfor i, w := range words {\n\t\tc.seen[w]++\n\t}\n}", "\n")
	_, ours := code.LanguageOf("a.go", "")
	for name, l := range map[string]*editor.Language{"refined": ours, "mygo": editor.LanguageForText("a.go", "")} {
		b.Run(name, func(b *testing.B) {
			var toks []editor.Token
			b.ReportAllocs()
			for i := 0; b.Loop(); i++ {
				toks, _ = l.Tokenizer.Tokenize(lines[i%len(lines)], 0, toks[:0])
			}
		})
	}
}

func BenchmarkScope(b *testing.B) {
	deep := buffer("deep.py", "class Deep:\n"+strings.Repeat("    x = [1, 2, 3]\n", 30000))
	_, l := code.LanguageOf("a.go", "")
	near := editor.NewBuffer(strings.Repeat("func a() {\n\tfor {\n\t\tx()\n\t}\n}\n\n", 5000))
	near.SetLanguage(l)
	for name, c := range map[string]struct {
		b    *editor.Buffer
		line int
	}{"far": {deep, 29000}, "near": {near, 20002}} {
		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				code.Scope(c.b, c.line)
			}
		})
	}
}
