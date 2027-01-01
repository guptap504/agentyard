// Command publish checks the coding agents' plugins in a clone of
// agentyard-harnesses as agentyard reads them, and writes what agentyard gets
// them from: the list, and their files. That repository's CI runs it, with
// what it published before in the folder it writes to.
//
//	go run ./internal/harness/publish <the clone> <a folder>
//
// With -copy it puts them in a folder instead, from a clone or, by default,
// those that are published: that's agentyard's own copy of them (make
// harnesses).
//
//	go run ./internal/harness/publish -copy internal/harness/scripts [<the clone>, or the address of a list]
package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/guptap504/agentyard/internal/harness/plugins"
)

func main() {
	fail := func(err error) {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	args := os.Args[1:]
	if len(args) > 1 && len(args) < 4 && args[0] == "-copy" {
		from := plugins.Source{At: plugins.Index}
		if len(args) == 3 && args[2] != "" {
			from.At = args[2]
			if !strings.Contains(from.At, "://") {
				abs, err := filepath.Abs(from.At)
				if err != nil {
					fail(err)
				}
				from.At = abs
			}
		}
		names, err := plugins.Copy(context.Background(), from, args[1])
		if err != nil {
			fail(err)
		}
		fmt.Println("plugins:", strings.Join(names, ", "))
		return
	}
	if len(args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: publish <the clone of the plugins> <the folder to write to>\n       publish -copy <the folder to write to> [<the clone, or the address of a list>]")
		os.Exit(2)
	}
	n, err := plugins.Publish(args[0], args[1])
	if err != nil {
		fail(err)
	}
	fmt.Println("plugins:", n)
}
