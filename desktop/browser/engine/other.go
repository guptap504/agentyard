//go:build !darwin

package main

import "errors"

func helper() int { return 1 }

func run(options) error { return errors.New("the browser isn't on this kind of computer yet") }
