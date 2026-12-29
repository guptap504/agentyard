package browser

import "github.com/ebitengine/purego"

// loadSystem loads what the app has loaded.
func loadSystem() {
	for _, f := range []string{"AppKit", "QuartzCore"} {
		if _, err := purego.Dlopen("/System/Library/Frameworks/"+f+".framework/"+f, purego.RTLD_NOW|purego.RTLD_GLOBAL); err != nil {
			panic(err)
		}
	}
}
