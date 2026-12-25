package code

import (
	"path"
	"strings"
	"sync"

	"github.com/egoist/mygo/ui/editor"
)

// MyGo knows most languages; these are the rest of those the app's editor
// always coloured.

func words(kinds map[editor.TokenKind]string) map[string]editor.TokenKind {
	out := map[string]editor.TokenKind{}
	for k, list := range kinds {
		for w := range strings.FieldsSeq(list) {
			out[w] = k
		}
	}
	return out
}

func language(name string, r editor.LexerRules) *editor.Language {
	t, err := editor.NewLexer(r)
	if err != nil {
		panic(name + ": " + err.Error())
	}
	pairs := []editor.BracketPair{{Open: "(", Close: ")"}, {Open: "[", Close: "]"}, {Open: "{", Close: "}"}}
	l := &editor.Language{Name: name, Brackets: pairs, AutoClose: pairs, Tokenizer: t}
	if len(r.LineComments) > 0 {
		l.LineComment = r.LineComments[0]
	}
	if len(r.BlockComments) > 0 {
		l.BlockComment = r.BlockComments[0]
	}
	return l
}

var (
	double = editor.StringRule{Open: `"`, Close: `"`, Escape: '\\', Variables: true}
	single = editor.StringRule{Open: "'", Close: "'", Escape: '\\'}
)

// ours are made when a file first needs one.
var ours = sync.OnceValue(func() map[string]*editor.Language {
	filled := editor.StringRule{Open: `"`, Close: `"`, Escape: '\\', InterpolationOpen: "${", InterpolationClose: "}"}
	long := filled
	long.Open, long.Close, long.Multiline = `"""`, `"""`, true
	return map[string]*editor.Language{
		"PowerShell": language("PowerShell", editor.LexerRules{LineComments: []string{"#"}, BlockComments: [][2]string{{"<#", "#>"}},
			Strings: []editor.StringRule{{Open: `@"`, Close: `"@`, Multiline: true, Variables: true}, {Open: "@'", Close: "'@", Multiline: true},
				{Open: `"`, Close: `"`, Escape: '`', Variables: true}, {Open: "'", Close: "'"}},
			Words: words(map[editor.TokenKind]string{editor.TokenKeyword: "begin break catch class continue data do dynamicparam else elseif end enum exit filter finally for foreach from function if in param process return switch throw trap try until using while",
				editor.TokenConstant: "true false null"}),
			FoldCase: true, IdentChars: "-", Variables: true, Calls: true, Operators: "+-*/%=<>!|&"}),
		"Perl": language("Perl", editor.LexerRules{LineComments: []string{"#"}, BlockComments: [][2]string{{"=pod", "=cut"}}, Strings: []editor.StringRule{double, single},
			Words:     words(map[editor.TokenKind]string{editor.TokenKeyword: "my our local use no package sub return if elsif else unless while until for foreach last next redo do eval die print printf say require and or not eq ne lt gt le ge cmp qw"}),
			Variables: true, Calls: true, Operators: "+-*/%=<>!~|&^?:"}),
		"Groovy": language("Groovy", editor.LexerRules{LineComments: []string{"//"}, BlockComments: [][2]string{{"/*", "*/"}},
			Strings: []editor.StringRule{long, {Open: "'''", Close: "'''", Escape: '\\', Multiline: true}, filled, single},
			Words: words(map[editor.TokenKind]string{editor.TokenKeyword: "abstract as assert break case catch class continue def default do else enum extends final finally for goto if implements import in instanceof interface new package private protected public return static super switch this throw throws trait try void while int long boolean",
				editor.TokenConstant: "true false null"}),
			CapitalTypes: true, Calls: true, Decorator: '@', Operators: "+-*/%=<>!|&^?:~"}),
		"INI": language("INI", editor.LexerRules{LineComments: []string{"#", ";"}, Strings: []editor.StringRule{{Open: "[", Close: "]", Kind: editor.TokenType}, double, single},
			AssignKeys: true, IdentChars: "-.", Variables: true, Operators: "="}),
		"CMake": language("CMake", editor.LexerRules{LineComments: []string{"#"}, BlockComments: [][2]string{{"#[[", "]]"}}, Strings: []editor.StringRule{double},
			Words: words(map[editor.TokenKind]string{editor.TokenKeyword: "if elseif else endif foreach endforeach while endwhile function endfunction macro endmacro return include set option project",
				editor.TokenConstant: "ON OFF TRUE FALSE REQUIRED PUBLIC PRIVATE INTERFACE STATIC SHARED"}),
			Variables: true, Calls: true}),
	}
})

// known are the files whose language, or its name, isn't MyGo's: by their
// extension, the name to show and, unless "", which of ours it is.
var known = map[string][2]string{
	"ps1": {"PowerShell", "PowerShell"}, "psm1": {"PowerShell", "PowerShell"}, "psd1": {"PowerShell", "PowerShell"},
	"pl": {"Perl", "Perl"}, "pm": {"Perl", "Perl"},
	"groovy": {"Groovy", "Groovy"}, "gradle": {"Groovy", "Groovy"},
	"ini": {"INI", "INI"}, "cfg": {"INI", "INI"}, "properties": {"Properties", "INI"}, "env": {"Env", "INI"},
	"cmake": {"CMake", "CMake"},
	"jsx":   {"JSX"}, "tsx": {"TSX"}, "scss": {"SCSS"}, "less": {"Less"}, "proto": {"Protocol Buffers"},
}

// byName are files known by their whole name, as the extension whose
// language they have.
var byName = map[string]string{
	"Jenkinsfile": "groovy", "CMakeLists.txt": "cmake", "Vagrantfile": "rb", ".editorconfig": "ini", ".gitconfig": "ini", ".env": "env",
}

// LanguageOf is a file's language by its name (or its first line, #!…): what
// to call it, and nil for plain text.
func LanguageOf(file, text string) (string, *editor.Language) {
	base := path.Base(file)
	ext := byName[base]
	switch {
	case ext != "":
	case strings.HasPrefix(base, "Dockerfile."), strings.HasPrefix(base, "Containerfile."):
		ext = "dockerfile"
	case strings.HasPrefix(base, ".env."):
		ext = "env"
	case strings.LastIndexByte(base, '.') > 0:
		ext = strings.ToLower(strings.TrimPrefix(path.Ext(base), "."))
	}
	k := known[ext]
	if k[1] != "" {
		return k[0], refine(ours()[k[1]])
	}
	name := base
	if ext != "" {
		name = "x." + ext
	}
	first, _, _ := strings.Cut(text[:min(len(text), 200)], "\n")
	l := editor.LanguageForText(name, first)
	switch {
	case l == nil:
		return "Plain text", nil
	case k[0] != "":
		return k[0], refine(l)
	}
	return l.Name, refine(l)
}
