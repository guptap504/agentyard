// Command publish checks the plugins in a clone of agentyard-plugins as
// agentyard reads them, and writes what agentyard gets them from: the index,
// and their files. That repository's CI runs it.
//
//	go run ./internal/connectors/publish <the clone> <a folder>
package main

import (
	"context"
	"fmt"
	"os"

	"github.com/guptap504/agentyard/internal/connectors"
)

func main() {
	if len(os.Args) != 3 {
		fmt.Fprintln(os.Stderr, "usage: publish <the clone of the plugins> <the folder to write to>")
		os.Exit(2)
	}
	n, err := connectors.Publish(context.Background(), os.Args[1], os.Args[2])
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Println("plugins:", n)
}
