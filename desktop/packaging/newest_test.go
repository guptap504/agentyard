package main

import (
	"errors"
	"strings"
	"testing"
)

func TestNewestGo(t *testing.T) {
	v, err := newestGo([]byte(`[{"version":"go1.29rc1","stable":false},{"version":"go1.28.2","stable":true},{"version":"go1.27.9","stable":true}]`))
	if v != "1.28.2" || err != nil {
		t.Error(v, err)
	}
	for _, bad := range []string{`[]`, `<html>`, `[{"version":"go1.28 -toolexec=x","stable":true}]`} {
		if v, err := newestGo([]byte(bad)); err == nil {
			t.Errorf("%s: %q", bad, v)
		}
	}
}

func TestDirect(t *testing.T) {
	got, err := direct([]byte(`{"Require":[{"Path":"a.org/x","Version":"v1.0.0"},{"Path":"b.org/lib","Indirect":true},{"Path":"c.org/ours"}],
		"Replace":[{"Old":{"Path":"c.org/ours"},"New":{"Path":"./third_party/ours"}}]}`))
	if strings.Join(got, " ") != "a.org/x@latest" || err != nil {
		t.Error(got, err)
	}
	if got, err := direct([]byte(`{}`)); err == nil { // go get alone would do something else
		t.Error(got)
	}
}

func TestNewestActions(t *testing.T) {
	was, sha := strings.Repeat("a", 40), strings.Repeat("b", 40)
	in := "      - uses: actions/checkout@v4\n        uses: actions/setup-go@" + was + " # v5.6.0\n      - uses: ./local\n"
	replies := map[string]string{
		"https://api.github.com/repos/actions/checkout/releases/latest": `{"tag_name":"v7.0.1"}`,
		"https://api.github.com/repos/actions/checkout/commits/v7.0.1":  `{"sha":"` + sha + `"}`,
		"https://api.github.com/repos/actions/setup-go/releases/latest": `{"tag_name":"v7.1.0"}`,
		"https://api.github.com/repos/actions/setup-go/commits/v7.1.0":  `{"sha":"` + sha + `"}`,
	}
	newest := func(name string) (action, error) {
		return newestAction(name, func(url string) ([]byte, error) {
			if r, ok := replies[url]; ok {
				return []byte(r), nil
			}
			return nil, errors.New("404: " + url)
		})
	}
	out, err := newestActions(in, newest)
	want := "      - uses: actions/checkout@v7\n        uses: actions/setup-go@" + sha + " # v7.1.0\n      - uses: ./local\n"
	if out != want || err != nil {
		t.Errorf("%v\n%s", err, out)
	}
	if again, _ := newestActions(out, newest); again != out {
		t.Errorf("not the same the second time:\n%s", again)
	}
	for url, bad := range map[string]string{
		"https://api.github.com/repos/actions/checkout/releases/latest": `{"tag_name":"v7\n    run: x"}`,
		"https://api.github.com/repos/actions/setup-go/commits/v7.1.0":  `{"sha":"main"}`,
	} {
		good := replies[url]
		replies[url] = bad
		if _, err := newestActions(in, newest); err == nil {
			t.Errorf("%s was taken", bad)
		}
		replies[url] = good
	}
}
