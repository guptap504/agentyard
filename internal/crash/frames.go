package crash

import "strings"

// Frame is one call of a stack: the function, without what it was given, and
// where in the source it was, as a path in this repository when the function
// is ours ("internal/link/link.go:120").
type Frame struct {
	Func string `json:"func"`
	At   string `json:"at,omitempty"`
}

const (
	module = "github.com/guptap504/agentyard/"
	mygo   = "github.com/egoist/mygo/" // vendored
)

// Frames are the first n calls of a stack that aren't the runtime's or what
// caught the panic, the one that panicked first. Of a trace with several
// goroutines it's the first one's.
func Frames(stack []byte, n int) []Frame {
	s := strings.ReplaceAll(string(stack), "\r\n", "\n")
	// The runtime names the goroutine at fault first.
	if i := strings.Index(s, "\ngoroutine "); i >= 0 {
		if j := strings.Index(s[i+1:], "\n\ngoroutine "); j >= 0 {
			s = s[:i+1+j]
		}
	} else if j := strings.Index(s, "\n\ngoroutine "); j >= 0 {
		s = s[:j]
	}
	// What's above the last "panic(" is the catching.
	if i := strings.LastIndex(s, "\npanic("); i >= 0 {
		s = s[i+1:]
	}
	var out []Frame
	lines := strings.Split(s, "\n")
	for i := 0; i+1 < len(lines) && len(out) < n; i++ {
		if strings.HasPrefix(lines[i], "\t") || !strings.HasPrefix(lines[i+1], "\t") {
			continue
		}
		fn := lines[i]
		if strings.HasPrefix(fn, "runtime.") || strings.HasPrefix(fn, "panic(") {
			continue
		}
		if made, ok := strings.CutPrefix(fn, "created by "); ok {
			fn, _, _ = strings.Cut(made, " in goroutine ")
		} else if j := strings.LastIndex(fn, "("); j > 0 { // its arguments
			fn = fn[:j]
		}
		out = append(out, Frame{Func: fn, At: place(fn, lines[i+1])})
	}
	return out
}

// place is where a frame was, for one that's in this repository. The folder
// is the function's package's: the file's own is that of the computer that
// built this.
func place(fn, line string) string {
	file := strings.TrimSpace(line)
	if i := strings.LastIndex(file, " +0x"); i >= 0 {
		file = file[:i]
	}
	file = strings.ReplaceAll(file, `\`, "/")
	base := file[strings.LastIndex(file, "/")+1:]
	slash := strings.LastIndex(fn, "/")
	pkg, _, _ := strings.Cut(fn[slash+1:], ".")
	pkg = fn[:slash+1] + pkg
	switch {
	case strings.HasPrefix(pkg, module):
		return strings.TrimPrefix(pkg, module) + "/" + base
	case strings.HasPrefix(pkg+"/", mygo):
		return "desktop/third_party/mygo" + strings.TrimPrefix(pkg, strings.TrimSuffix(mygo, "/")) + "/" + base
	case pkg == "main":
		if _, in, ok := strings.Cut(file, module); ok {
			return in
		}
		return base
	}
	return ""
}
