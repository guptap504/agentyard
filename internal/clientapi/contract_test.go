package clientapi

import (
	"flag"
	"fmt"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

var update = flag.Bool("update", false, "add what's new to testdata/v1.txt")

// notes are the notifications' types.
var notes = map[string]any{NoteState: State{}, NoteEvent: Event{}, NoteOutput: Output{}, NoteResized: Resized{}, NoteEnded: Ended{}}

// shape writes a line for each field of v, at any depth: its name in JSON,
// its type there and, of a param, whether it has to be given.
func shape(at string, t reflect.Type, param bool, out *[]string) {
	switch {
	case t == reflect.TypeFor[time.Time]():
		*out = append(*out, at+" string")
		return
	case t == reflect.TypeFor[[]byte]():
		*out = append(*out, at+" base64")
		return
	}
	switch t.Kind() {
	case reflect.Struct:
		for f := range t.Fields() {
			name, opt, _ := strings.Cut(f.Tag.Get("json"), ",")
			if name == "" {
				panic(fmt.Sprintf("%s.%s has no name in JSON", t, f.Name))
			}
			p := at + "." + name
			if param {
				p += map[bool]string{true: "?", false: "!"}[strings.Contains(opt, "omitempty")]
			}
			shape(p, f.Type, param, out)
		}
	case reflect.Pointer: // one that may be left out
		shape(at, t.Elem(), param, out)
	case reflect.Slice:
		shape(at+"[]", t.Elem(), param, out)
	case reflect.String, reflect.Bool:
		*out = append(*out, at+" "+t.Kind().String())
	case reflect.Int, reflect.Int64:
		*out = append(*out, at+" number")
	default:
		panic("no rule for " + t.String())
	}
}

func promised() []string {
	var out []string
	for n, m := range methods {
		out = append(out, "method "+n)
		shape(n+" params", reflect.TypeOf(m.in), true, &out)
		shape(n+" result", reflect.TypeOf(m.out), false, &out)
	}
	out = append(out, "method "+MethodHello)
	shape(MethodHello+" params", reflect.TypeFor[HelloParams](), true, &out)
	shape(MethodHello+" result", reflect.TypeFor[Hello](), false, &out)
	for n, v := range notes {
		out = append(out, "notification "+n)
		shape(n+" params", reflect.TypeOf(v), false, &out)
	}
	shape("error data", reflect.TypeFor[ErrorData](), false, &out)
	for _, k := range []string{KindFailed, KindVersion, KindHello, KindNotRunning, KindNoTerminal, KindBusy} {
		out = append(out, "error kind "+k)
	}
	slices.Sort(out)
	return out
}

// What an app of version 1 relies on stays: every line of testdata/v1.txt,
// which only grows. If this fails on a line that's gone, an app that people
// have would break: put it back, or make it a new version beside this one.
func TestVersion1IsKept(t *testing.T) {
	const file = "testdata/v1.txt"
	b, _ := os.ReadFile(file)
	was := strings.Fields(strings.ReplaceAll(strings.ReplaceAll(string(b), " ", "\x00"), "\r", ""))
	for i := range was {
		was[i] = strings.ReplaceAll(was[i], "\x00", " ")
	}
	is := promised()
	var fresh []string
	for _, l := range was {
		if !slices.Contains(is, l) {
			t.Errorf("no longer so: %s", l)
		}
	}
	for _, l := range is {
		if slices.Contains(was, l) {
			continue
		}
		fresh = append(fresh, l)
		method, field, _ := strings.Cut(l, " params")
		if strings.Contains(field, "!") && slices.Contains(was, "method "+method) {
			t.Errorf("a param that apps of now don't send can't be required: %s", l)
		}
	}
	if *update && !t.Failed() {
		if err := os.WriteFile(file, []byte(strings.Join(is, "\n")+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	if len(fresh) > 0 {
		t.Errorf("new, and not in %s yet (go test ./internal/clientapi -update; it's a promise from then on):\n%s", file, strings.Join(fresh, "\n"))
	}
}

// The document names every method, notification, field and kind of error.
func TestDocumented(t *testing.T) {
	b, err := os.ReadFile("../../docs/client-protocol.md")
	if err != nil {
		t.Fatal(err)
	}
	doc := string(b)
	for _, l := range promised() {
		var name string
		switch f := strings.Fields(l); f[0] {
		case "method", "notification":
			name = f[1]
		case "error":
			if f[1] == "kind" {
				name = f[2]
				break
			}
			fallthrough
		default:
			p := f[len(f)-2]
			name = strings.Trim(p[strings.LastIndex(p, ".")+1:], "?![]")
		}
		if !strings.Contains(doc, "`"+name+"`") {
			t.Errorf("docs/client-protocol.md doesn't say what `%s` is (%s)", name, l)
		}
	}
}
