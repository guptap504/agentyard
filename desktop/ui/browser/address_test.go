package browser_test

import (
	"net/url"
	"strings"
	"testing"

	"github.com/guptap504/agentyard/desktop/ui/browser"
)

func TestAddress(t *testing.T) {
	google := func(q string) string { return "https://www.google.com/search?q=" + url.QueryEscape(q) }
	for typed, want := range map[string]string{
		"":                               "",
		"   ":                            "",
		"about:blank":                    "",
		"example.com":                    "https://example.com",
		" example.com/a?b=c#d ":          "https://example.com/a?b=c#d",
		"EXAMPLE.com.":                   "https://EXAMPLE.com.",
		"example.com:8443/x":             "https://example.com:8443/x",
		"http://example.com":             "http://example.com",
		"HTTPS://example.com":            "HTTPS://example.com",
		"localhost":                      "http://localhost",
		"localhost:5173":                 "http://localhost:5173",
		"localhost:5173/a b":             google("localhost:5173/a b"),
		"app.localhost:3000":             "http://app.localhost:3000",
		"127.0.0.1:8080/x":               "http://127.0.0.1:8080/x",
		"192.168.1.4":                    "http://192.168.1.4",
		"8.8.8.8":                        "https://8.8.8.8",
		"[::1]:3000":                     "http://[::1]:3000",
		"[::1]":                          "http://[::1]",
		"[2606:4700:4700::1111]":         "https://[2606:4700:4700::1111]",
		"::1":                            google("::1"),
		"devbox:3000":                    "http://devbox:3000",
		"printer.local":                  "http://printer.local",
		"münchen.de":                     "https://münchen.de",
		"xn--mnchen-3ya.de":              "https://xn--mnchen-3ya.de",
		"golang":                         google("golang"),
		"go generics":                    google("go generics"),
		"3.5":                            google("3.5"),
		"1.2.3":                          google("1.2.3"),
		"what is example.com":            google("what is example.com"),
		"a.b":                            google("a.b"),
		"foo:":                           google("foo:"),
		"foo:99999":                      google("foo:99999"),
		"foo:0":                          google("foo:0"),
		"me@example.com":                 google("me@example.com"),
		"user:secret@example.com":        google("user:secret@example.com"),
		"javascript:alert(1)":            google("javascript:alert(1)"),
		"file:///etc/passwd":             google("file:///etc/passwd"),
		"data:text/html,<b>x":            google("data:text/html,<b>x"),
		"chrome://settings":              google("chrome://settings"),
		"view-source:https://a.com":      google("view-source:https://a.com"),
		"http://":                        google("http://"),
		"https:///path":                  google("https:///path"),
		"-bad.com":                       google("-bad.com"),
		"..":                             google(".."),
		"example..com":                   google("example..com"),
		"/etc/passwd":                    google("/etc/passwd"),
		"?q=1":                           google("?q=1"),
		"a+b&c=d":                        google("a+b&c=d"),
		"localhost.evil":                 "https://localhost.evil",
		"what's up, doc?":                google("what's up, doc?"),
		"example.com\nhttp://b.com":      google("example.com\nhttp://b.com"),
		strings.Repeat("a", 64) + ".com": google(strings.Repeat("a", 64) + ".com"),
	} {
		if got := browser.Address(typed); got != want {
			t.Errorf("%q goes to %q, want %q", typed, got, want)
		}
	}
}

// Whatever is typed, what's loaded is a page of the web's.
func FuzzAddress(f *testing.F) {
	for _, x := range []string{"example.com", "javascript:alert(1)", "[::1", "http://%zz", "a:b:c", "\x00", "https://a b"} {
		f.Add(x)
	}
	f.Fuzz(func(t *testing.T, typed string) {
		to := browser.Address(typed)
		if to == "" {
			return
		}
		u, err := url.Parse(to)
		if err != nil || !strings.EqualFold(u.Scheme, "http") && !strings.EqualFold(u.Scheme, "https") || u.Hostname() == "" {
			t.Errorf("%q goes to %q (%v)", typed, to, err)
		}
	})
}
