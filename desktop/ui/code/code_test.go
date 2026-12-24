package code_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/guptap504/agentyard/desktop/ui/code"
	"github.com/guptap504/agentyard/desktop/ui/keys"
)

// Every file the app's editor coloured before (editor/languages.ts).
func TestLanguages(t *testing.T) {
	for name, files := range map[string]string{
		"Go": "a.go", "JavaScript": "a.js a.mjs a.cjs", "JSX": "a.jsx", "TypeScript": "a.ts a.mts a.cts", "TSX": "a.tsx", "Python": "a.py a.pyi",
		"Rust": "a.rs", "JSON": "a.json", "YAML": "a.yaml a.yml", "Markdown": "a.md a.markdown", "HTML": "a.html a.htm", "CSS": "a.css", "SQL": "a.sql",
		"Java": "a.java", "C": "a.c a.h", "C++": "a.cc a.cpp a.cxx a.hpp a.hh a.hxx", "Shell": "a.sh a.bash a.zsh .bashrc .bash_profile .zshrc .profile .envrc",
		"C#": "a.cs", "Kotlin": "a.kt a.kts", "Scala": "a.scala", "Dart": "a.dart", "Swift": "a.swift", "Ruby": "a.rb a.rake a.gemspec Gemfile Rakefile Podfile Vagrantfile",
		"PHP": "a.php", "Lua": "a.lua", "Perl": "a.pl a.pm", "R": "a.r a.R", "Groovy": "a.groovy a.gradle Jenkinsfile", "PowerShell": "a.ps1 a.psm1 a.psd1",
		"TOML": "a.toml", "Dockerfile": "a.dockerfile Dockerfile Containerfile Dockerfile.dev Containerfile.x", "INI": "a.ini a.cfg .editorconfig .gitconfig",
		"Properties": "a.properties", "Env": "a.env .env .env.local", "XML": "a.xml a.svg a.plist a.xsd a.xsl a.csproj", "SCSS": "a.scss", "Less": "a.less",
		"Diff": "a.diff a.patch", "Protocol Buffers": "a.proto", "CMake": "a.cmake CMakeLists.txt",
	} {
		for f := range strings.FieldsSeq(files) {
			if got, l := code.LanguageOf("dir/"+f, ""); got != name || l == nil || l.Tokenizer == nil {
				t.Errorf("%s is %s (%v), want %s", f, got, l != nil, name)
			}
		}
	}
	if got, l := code.LanguageOf("notes", "hello"); got != "Plain text" || l != nil {
		t.Errorf("notes is %s", got)
	}
	if got, _ := code.LanguageOf("run", "#!/bin/sh\nset -e"); got != "Shell" {
		t.Errorf("a script without an extension is %s", got)
	}
}

func TestVisible(t *testing.T) {
	for in, want := range map[string]string{
		"plain é 日本 👩‍💻": "plain é 日本 👩‍💻",
		"gpj.\u202eexe":  "gpj.[U+202E]exe",
		"a\nb\tc\x1b[2J": "a[U+000A]b[U+0009]c[U+001B][2J",
		"z\u200bw\ufeff": "z[U+200B]w[U+FEFF]",
		"bad\xff":        "bad\ufffd",
		"tag\U000e0041":  "tag[U+E0041]",
	} {
		if got := code.Name(in); got != want {
			t.Errorf("%q shows as %q, want %q", in, got, want)
		}
	}
	if got := code.Text("a\n\tb\u2066"); got != "a\n\tb[U+2066]" {
		t.Errorf("text: %q", got)
	}
	if got := code.Short(strings.Repeat("x", 400)); len([]rune(got)) != 120 {
		t.Errorf("short is %d long", len([]rune(got)))
	}
	if got := code.Error(errors.New("a\u202e")).Error(); got != "a[U+202E]" {
		t.Errorf("error: %q", got)
	}
}

func TestMarks(t *testing.T) {
	text := strings.Repeat("é日", 3000) + "\u202e" + strings.Repeat("x", 9000) + "\x01"
	b := editor.NewBuffer(text)
	marks, more := code.Marks(b.Snapshot())
	if len(marks) != 2 || more || marks[0].Text != "[U+202E]" || b.Slice(marks[0].Start, marks[0].End) != "\u202e" || b.Slice(marks[1].Start, marks[1].End) != "\x01" {
		t.Errorf("marks: %+v, more %v", marks, more)
	}
	if marks, more = code.Marks(editor.NewBuffer(strings.Repeat("\u202e", 200_000)).Snapshot()); len(marks) != 5000 || !more {
		t.Errorf("%d marks, more %v", len(marks), more)
	}
	hides := false
	b.OnEdit(func(_, now editor.Snapshot, c []editor.Change) { hides = code.Hides(now, c) })
	if b.Edit(editor.Edit{Text: "ok"}); hides {
		t.Error("ok hides something")
	}
	if b.Edit(editor.Edit{Text: "\u2066"}); !hides {
		t.Error("an isolate hides nothing")
	}
}

// A key of the app's never does something else in the editor, and each
// command shows the key that does it.
func TestKeys(t *testing.T) {
	for _, m := range []keys.Map{{Mac: true}, {}} {
		for c := range 200 {
			mods, key := code.KeyOf(m, editor.Command(c+1))
			if a := m.ActionOf(mods, key); key != 0 && a != "" && !m.EditorKeeps(a) {
				t.Errorf("mac %v: %s shows %s, which is the app's %s", m.Mac, editor.Command(c+1), ui.ShortcutText(mods, key), a)
			}
		}
	}
	if mods, key := code.KeyOf(keys.Map{Mac: true}, editor.GoToLine); mods != ui.Super|ui.Alt || key != ui.KeyG {
		t.Errorf("go to line: %s", ui.ShortcutText(mods, key))
	}
}
