// Unsigned prints library.Unsigned of a file and an architecture, for
// agentyard's desktop/term/natives (agentyard).
package main

import (
	"fmt"
	"log"
	"os"

	"github.com/egoist/mygo/plugins/terminal/internal/library"
)

func main() {
	b, err := os.ReadFile(os.Args[1])
	if err != nil {
		log.Fatal(err)
	}
	sum, err := library.Unsigned(b, os.Args[2])
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(sum)
}
