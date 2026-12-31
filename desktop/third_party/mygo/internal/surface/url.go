package surface

import "strings"

// OpenableURL reports whether raw is a URL that the system can be asked
// to open: it has a valid RFC 3986 scheme of at least two ASCII
// characters (excluding Windows drive paths such as C:\...), a non-empty
// body, no ASCII control characters, and is not a script or inline data
// scheme (javascript:, vbscript:, data:).
//
// This allows registered URL schemes (such as http:, https:, mailto:,
// tel:, or vscode://) while rejecting bare program names ("calc"),
// paths ("/notes/42", \\host\x.exe), and script URLs. For URLs written
// by untrusted third parties, callers should check ui.SafeToOpen
// (http, https, mailto).
func OpenableURL(raw string) bool {
	if raw == "" {
		return false
	}
	for i := 0; i < len(raw); i++ {
		if c := raw[i]; c < ' ' || c == 0x7f {
			return false
		}
	}
	scheme, rest, ok := strings.Cut(raw, ":")
	if !ok || len(scheme) < 2 || strings.TrimSpace(rest) == "" {
		return false
	}
	for i := 0; i < len(scheme); i++ {
		c := scheme[i]
		alpha := c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
		if i == 0 {
			if !alpha {
				return false
			}
			continue
		}
		if !alpha && !(c >= '0' && c <= '9') && c != '+' && c != '-' && c != '.' {
			return false
		}
	}
	switch strings.ToLower(scheme) {
	case "javascript", "vbscript", "data":
		return false
	}
	return true
}
