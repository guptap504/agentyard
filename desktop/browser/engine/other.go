//go:build !darwin && !windows

package main

import (
	"errors"
	"os"
)

func main() { os.Exit(begin(os.Args[1:])) }

func run(options) error { return errors.New("the browser isn't on this kind of computer yet") }
