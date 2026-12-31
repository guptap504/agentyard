//go:build darwin || windows || linux

package main

import _ "embed"

// A page's own process tells whether it plays sound and whether something is
// typed in it that wasn't sent (watch.js), in every frame of it: Chromium
// doesn't say, and such a page mustn't be unloaded. And whether a text of it
// has the keyboard, which keeps the arrows with ⌘. A page could lie about
// these, and gain only staying loaded, and those keys.
//
//go:embed watch.js
var watch string

const watched = "agentyard.watched"

// What watch.js reports, together.
const (
	sounds = 1 << iota
	edited
	_ // to 16, the trackpad's (gesture.go)
	_
	_
	writes
)
