//go:build darwin || windows || linux

package main

import _ "embed"

// A page's own process tells whether it plays sound and whether something is
// typed in it that wasn't sent (watch.js), in every frame of it: Chromium
// doesn't say, and such a page mustn't be unloaded. A page could lie about
// both, and gain only staying loaded.
//
//go:embed watch.js
var watch string

const watched = "agentyard.watched"

// What watch.js reports, together.
const (
	sounds = 1 << iota
	edited
)
