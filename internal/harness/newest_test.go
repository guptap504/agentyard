package harness_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"runtime"
	"strings"
	"testing"

	"github.com/guptap504/agentyard/internal/harness"
	_ "github.com/guptap504/agentyard/internal/harness/all"
)

// Every harness that agentyard installs says where its newest version is
// published, reads it from there with each build's checksum, and takes
// nothing else for it.
func TestNewest(t *testing.T) {
	for _, a := range harness.All() {
		in := a.Info()
		if err := harness.BuiltIn(in).Check(); err != nil {
			t.Errorf("%s: %v", in.Name, err)
		}
		if in.Newest == nil {
			t.Errorf("%s doesn't say what its newest version is", in.Name)
			continue
		}
		t.Run(in.Name, func(t *testing.T) {
			asked := 0
			for _, c := range []struct {
				name string
				page func(string) string
				ok   bool
			}{
				{"as published", func(s string) string { return s }, true},
				{"not a page", func(string) string { return "<html>" }, false},
				{"empty", func(string) string { return "" }, false},
				{"an object", func(string) string { return "{}" }, false},
				{"a version that's a script", func(s string) string { return strings.ReplaceAll(s, "99.1.2", "99.1.2;id") }, false},
				{"checksums that aren't", func(s string) string {
					return strings.NewReplacer(strings.Repeat("a", 64), "$(id)", strings.Repeat("a", 128), "$(id)").Replace(s)
				}, false},
				{"checksums cut short", func(s string) string { return strings.ReplaceAll(s, strings.Repeat("a", 64), "aaaa") }, false},
			} {
				rel, err := in.Newest(t.Context(), func(_ context.Context, url string) ([]byte, error) {
					asked++
					p, err := published(in, url)
					return []byte(c.page(p)), err
				})
				if err == nil {
					err = rel.Check()
				}
				if (err == nil) != c.ok {
					t.Errorf("%s: %+v, %v", c.name, rel, err)
				}
				if !c.ok {
					continue
				}
				if asked > 2 {
					t.Errorf("%d requests for one look", asked)
				}
				if harness.Plain(rel.Version) != "99.1.2" || rel.Sums[runtime.GOOS+"/"+runtime.GOARCH] == "" || rel.Sums["linux/"+runtime.GOARCH] == "" {
					t.Errorf("%+v", rel)
				}
				// Which can then be installed, by checksum.
				harness.Know(in.Name, rel)
				ins, err := a.Install(harness.InstallInput{Version: rel.Version})
				if err != nil {
					t.Fatal(err)
				}
				if ins.Host == nil || !strings.Contains(ins.Host.Script+ins.Host.WinScript, rel.Sums[runtime.GOOS+"/"+runtime.GOARCH]) {
					t.Errorf("its host install doesn't check %s", rel.Version)
				}
				if ins.Layer.Known != nil && !ins.Layer.Known(rel.Version) {
					t.Errorf("no layer of %s", rel.Version)
				}
			}
			offline := errors.New("offline")
			if _, err := in.Newest(t.Context(), func(context.Context, string) ([]byte, error) { return nil, offline }); !errors.Is(err, offline) {
				t.Errorf("offline: %v", err)
			}
		})
	}
}

// published is what in's publisher answers for url with 99.1.2 out, with
// the file names of the version built in.
func published(in harness.Info, url string) (string, error) {
	sum256, sum512 := strings.Repeat("a", 64), strings.Repeat("a", 128)
	arts := in.Artifacts[in.Version]
	page := func(v any) (string, error) { b, err := json.Marshal(v); return string(b), err }
	switch {
	case strings.HasPrefix(url, "https://api.github.com/repos/"):
		repo := strings.TrimSuffix(strings.TrimPrefix(url, "https://api.github.com/repos/"), "/releases/latest")
		tag := ""
		var assets []map[string]string
		for _, a := range arts {
			rest, ok := strings.CutPrefix(a.URL, "https://github.com/"+repo+"/releases/download/")
			if !ok {
				return "", fmt.Errorf("%s isn't of %s", a.URL, repo)
			}
			tag, _, _ = strings.Cut(rest, "/")
			assets = append(assets, map[string]string{"name": rest[strings.LastIndex(rest, "/")+1:], "digest": "sha256:" + sum256})
		}
		return page(map[string]any{"tag_name": strings.Replace(tag, in.Version, "99.1.2", 1), "assets": assets})
	case strings.HasSuffix(url, "/latest"):
		return "99.1.2\n", nil
	case strings.HasSuffix(url, "/99.1.2/manifest.json"):
		ps := map[string]any{}
		for _, a := range arts {
			parts := strings.Split(a.URL, "/")
			ps[parts[len(parts)-2]] = map[string]string{"checksum": sum256}
		}
		return page(map[string]any{"platforms": ps})
	}
	// By platform: a build's address and SHA-512.
	for p, a := range arts {
		if strings.HasSuffix(url, "/"+strings.ReplaceAll(p, "/", "_")+".json") {
			return page(map[string]string{"version": "99.1.2", "url": strings.Replace(a.URL, in.Version, "99.1.2-7", 1), "sha512": sum512})
		}
	}
	return "", fmt.Errorf("nobody publishes %s", url)
}
