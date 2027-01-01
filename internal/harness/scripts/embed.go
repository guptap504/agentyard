// Package scripts has the harnesses that are plugins (luaharness), as they
// come with agentyard: a folder each, with its script and the files that
// brings. So a first start works with no network.
package scripts

import (
	"embed"
	"io/fs"

	"github.com/guptap504/agentyard/internal/harness/luaharness"
)

//go:embed */*
var files embed.FS

// All are the harnesses there is a script for, by name. None is read before
// it's asked something.
func All() []*luaharness.Adapter {
	es, err := files.ReadDir(".")
	if err != nil {
		panic(err)
	}
	var out []*luaharness.Adapter
	for _, e := range es {
		dir, err := fs.Sub(files, e.Name())
		if err != nil {
			panic(err)
		}
		out = append(out, luaharness.New(e.Name(), dir))
	}
	return out
}
