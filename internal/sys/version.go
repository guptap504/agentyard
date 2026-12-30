package sys

// OSVersion is what this computer runs, for people ("macOS 27.2"); "" if it
// doesn't say.
func OSVersion() string { return osVersion() }
