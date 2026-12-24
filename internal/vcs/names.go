package vcs

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"
)

// shown is a file's name as the app has it: JSON has no bytes that aren't
// UTF-8, each becomes U+FFFD.
func shown(p string) string { return string([]rune(p)) }

// onDisk puts back the names of files whose names aren't UTF-8 (Linux has
// them), from those that changed: git knows no other. Two that look the
// same are refused, so neither is taken for the other.
func (r *Repo) onDisk(ctx context.Context, ps []string) ([]string, error) {
	if !slices.ContainsFunc(ps, func(p string) bool { return strings.ContainsRune(p, utf8.RuneError) }) {
		return ps, nil
	}
	st, err := r.Status(ctx)
	if err != nil {
		return nil, err
	}
	named := map[string][]string{}
	for _, f := range st.Files {
		named[shown(f.Path)] = append(named[shown(f.Path)], f.Path)
	}
	out := slices.Clone(ps)
	for i, p := range ps {
		switch n := named[p]; {
		case len(n) == 1:
			out[i] = n[0]
		case len(n) > 1:
			return nil, fmt.Errorf("%d files show as %s: their names aren't UTF-8. Use git in a terminal for them", len(n), p)
		}
	}
	return out, nil
}
