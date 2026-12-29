package browser

import (
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"unicode"
)

// address is the page to go to for what was typed: an address as it's
// written, with the scheme it lacks, and anything else a search. "" is for
// nothing typed, and for an empty tab. Other schemes than the web's
// (javascript:, file:) aren't addresses here: they're searched for.
func address(text string) string {
	text = strings.TrimSpace(text)
	switch {
	case text == "", strings.EqualFold(text, "about:blank"):
		return ""
	case web(text):
		return text
	case strings.ContainsFunc(text, unicode.IsSpace), strings.Contains(text, "://"):
		return search(text)
	}
	host, _, _ := strings.Cut(text, "/")
	host, _, _ = strings.Cut(host, "?")
	host, _, _ = strings.Cut(host, "#")
	if strings.Contains(host, "@") { // a mail address, or a name and password
		return search(text)
	}
	name, port := host, ""
	if i := strings.LastIndexByte(host, ':'); i >= 0 && !strings.HasSuffix(host, "]") && strings.Count(host, ":") == 1 || i > 0 && host[i-1] == ']' {
		name, port = host[:i], host[i+1:]
		if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 {
			return search(text)
		}
	}
	name = strings.ToLower(strings.TrimSuffix(name, "."))
	scheme := "https://"
	switch ip, err := netip.ParseAddr(strings.Trim(name, "[]")); {
	case err == nil && (ip.Is4() || strings.HasPrefix(name, "[")):
		if near(ip) {
			scheme = "http://"
		}
	case err == nil: // an IPv6 address needs its brackets
		return search(text)
	case local(name), port != "" && label(name):
		scheme = "http://"
	case !domain(name):
		return search(text)
	}
	if to := scheme + text; web(to) {
		return to
	}
	return search(text)
}

// search asks the search engine for a text.
func search(text string) string { return searchAt + url.QueryEscape(text) }

const searchAt = "https://www.google.com/search?q="

func searches(url string) bool { return strings.HasPrefix(url, searchAt) }

// web says that a text is a whole address of the web's.
func web(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && (strings.EqualFold(u.Scheme, "http") || strings.EqualFold(u.Scheme, "https")) && u.Hostname() != ""
}

// near says that an address is this computer's or its network's, where
// pages rarely have a certificate.
func near(ip netip.Addr) bool {
	return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsUnspecified()
}

// local says it of a name.
func local(name string) bool {
	if name == "localhost" {
		return true
	}
	for _, end := range []string{".localhost", ".local", ".test", ".internal", ".lan"} {
		if strings.HasSuffix(name, end) && domain(name) {
			return true
		}
	}
	return false
}

// label says that a text is one part of a name, as web in web.example.com.
func label(x string) bool {
	return x != "" && len(x) <= 63 && !strings.HasPrefix(x, "-") && !strings.HasSuffix(x, "-") &&
		!strings.ContainsFunc(x, func(r rune) bool {
			return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '-' && r != '_' && !unicode.IsMark(r)
		})
}

// domain says that a text is a name of the web's: example.com, not 3.5.
func domain(name string) bool {
	parts := strings.Split(name, ".")
	if len(parts) < 2 {
		return false
	}
	for _, x := range parts {
		if !label(x) {
			return false
		}
	}
	last := parts[len(parts)-1]
	return len([]rune(last)) > 1 && (strings.HasPrefix(last, "xn--") || !strings.ContainsFunc(last, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsMark(r) }))
}

// short is an address for people, where a page has no title.
func short(raw string) string {
	_, rest, ok := strings.Cut(raw, "://")
	if !ok {
		return raw
	}
	return strings.TrimSuffix(strings.TrimPrefix(rest, "www."), "/")
}

// site is an address's host with its port, which names who asks something.
func site(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return u.Host
}

// open says that what's sent to a page can be read on its way: it came over
// plain HTTP from another computer.
func open(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || !strings.EqualFold(u.Scheme, "http") {
		return false
	}
	name := strings.ToLower(u.Hostname())
	ip, err := netip.ParseAddr(name)
	return name != "localhost" && !strings.HasSuffix(name, ".localhost") && !(err == nil && ip.IsLoopback())
}
