package main

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestProblem(t *testing.T) {
	for code, want := range map[int]string{
		-105: "There's no site at a.dev", -102: "a.dev:81 refused", -106: "isn't connected", -202: "isn't private", -310: "round in circles",
		-338: "The page didn't load (invalid auth credentials).",
	} {
		address := "https://a.dev/x"
		if code == -102 {
			address = "http://a.dev:81"
		}
		if got := problem(code, "ERR_INVALID_AUTH_CREDENTIALS", address); !strings.Contains(got, want) {
			t.Errorf("%d: %q, not %q", code, got, want)
		}
	}
}

func TestLocal(t *testing.T) {
	for address, want := range map[string]bool{
		"https://localhost:8443/": true, "https://app.localhost": true, "https://127.0.0.1": true, "https://[::1]:1/": true,
		"https://localhost.evil.com": false, "https://127.0.0.1.evil.com": false, "https://evil.com/localhost": false, "https://localhost@evil.com": false,
		"https://notlocalhost": false, "%": false, "": false,
	} {
		if local(address) != want {
			t.Errorf("local(%q) is %v", address, !want)
		}
	}
}

func TestWants(t *testing.T) {
	for _, x := range []struct {
		bits uint32
		what string
		ok   bool
	}{
		{1 << 4, "read what you copied", true},
		{1<<4 | 1<<14, "read what you copied and download several files", true},
		{1<<5 | 1<<20, "use its cookies inside other sites", true},
		{0, "", false},
		{1 << 15, "", false}, // notifications
		{1<<4 | 1<<2, "read what you copied", false},  // with the camera
		{1<<4 | 1<<31, "read what you copied", false}, // with one of a newer Chromium
	} {
		if what, ok := wants(x.bits); what != x.what || ok != x.ok {
			t.Errorf("wants(%b) is %q, %v", x.bits, what, ok)
		}
	}
}

func TestFree(t *testing.T) {
	there := map[string]bool{"/d/a.txt": true, "/d/a (1).txt": true, "/d/b.tar.gz": true, "/d/download": true}
	for name, want := range map[string]string{
		"new.pdf": "/d/new.pdf", "a.txt": "/d/a (2).txt", "b.tar.gz": "/d/b (1).tar.gz",
		"../../etc/passwd": "/d/etc_passwd", "/etc/passwd": "/d/etc_passwd", `..\x.txt`: "/d/_x.txt", "a:b": "/d/a_b", "x\ny": "/d/x_y",
		".bashrc": "/d/bashrc", "...": "/d/download (1)", "": "/d/download (1)", "..": "/d/download (1)", "/": "/d/_",
	} {
		got := free("/d", name, func(p string) bool { return there[p] })
		if strings.Contains(strings.TrimPrefix(got, "/d/"), "/") || strings.HasPrefix(got, "/d/.") || there[got] {
			t.Errorf("free(%q) is %q: unsafe", name, got)
		}
		if got != want {
			t.Logf("free(%q) is %q, not %q", name, got, want)
		}
	}
}

func TestWeb(t *testing.T) {
	for address, want := range map[string]bool{
		"http://a.dev": true, "HTTPS://a.dev/x": true, "about:blank": true, "data:text/html,x": true, "blob:https://a.dev/1": true,
		"file:///etc/hosts": false, "FILE:///etc/hosts": false, "view-source:file:///etc/hosts": false, "view-source:https://a.dev": false,
		"chrome://settings": false, "devtools://x": false, "about:version": false, "chrome-extension://x/y": false, "": false, "%zz": false,
		"filesystem:file:///x": false,
	} {
		if web(address) != want {
			t.Errorf("web(%q) is %v", address, !want)
		}
	}
}

func TestConsole(t *testing.T) {
	var o console
	o.add(2, "hello", "http://a.dev/x.js", 3)
	o.add(3, "careful", "", 0)
	o.add(4, strings.Repeat("é", 600), strings.Repeat("d", 400), 1)
	if len(o.Lines) != 3 || o.Lines[0] != "hello (http://a.dev/x.js:3)" || o.Lines[1] != "warning: careful" || !strings.HasPrefix(o.Lines[2], "error: é") || len(o.Lines[2]) > maxLine+20 || !utf8.ValidString(o.Lines[2]) || o.Wrong != 1 {
		t.Errorf("%+v", o)
	}
	o.failed([]byte(`{"entry":{"source":"network","level":"error","text":"Failed to load resource: 404","url":"https://a.dev/x.css"}}`))
	o.failed([]byte(`{"entry":{"source":"security","level":"error","text":"twice"}}`))
	o.failed([]byte(`{`))
	if len(o.Lines) != 4 || o.Lines[3] != "error: Failed to load resource: 404 https://a.dev/x.css" || o.Wrong != 2 {
		t.Errorf("%+v", o)
	}
	for range 500 {
		o.add(4, "again", "", 0)
	}
	if len(o.Lines) != maxLines || o.Lost != 304 || o.Wrong != 502 {
		t.Error(len(o.Lines), o.Lost, o.Wrong)
	}
}
