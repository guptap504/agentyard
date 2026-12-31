//go:build e2e && !darwin

package main

import (
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// pressKey can't press a key without the system's own input here.
func pressKey(*mygo.WebView, ui.Modifiers, string, uint16) bool { return false }

func hasKeyboard(*mygo.WebView) bool { return false }
