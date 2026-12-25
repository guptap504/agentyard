package creds

import "sync"

// NewProgramEnv is the user's environment as a program started now would
// get it, on an OS that stores it (Windows: the user's variables, then the
// machine's), while own is this process's, which is as old as the process.
// Each lookup reads the one variable asked for, nothing else. One that isn't
// stored may have been set for this process alone, and counts, unless it was
// stored before: then it was removed since.
func NewProgramEnv(own func(string) string, stored func(name string) (string, bool)) func(string) string {
	var mu sync.Mutex
	was := map[string]bool{} // stored as this process has it
	return func(name string) string {
		v, ok := stored(name)
		mu.Lock()
		defer mu.Unlock()
		switch {
		case ok:
			was[name] = was[name] || v == own(name)
			return v
		case was[name]:
			return ""
		}
		return own(name)
	}
}
