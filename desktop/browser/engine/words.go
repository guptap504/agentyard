package main

import (
	"encoding/json"
	"fmt"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
)

// problem says in plain words why a page didn't load, from Chromium's error.
func problem(code int, name, address string) string {
	host := address
	if u, err := url.Parse(address); err == nil && u.Host != "" {
		host = u.Host
	}
	switch code {
	case -105, -137: // NAME_NOT_RESOLVED, NAME_RESOLUTION_FAILED
		return "There's no site at " + host + ". Check the address."
	case -106: // INTERNET_DISCONNECTED
		return "This computer isn't connected to the internet."
	case -102: // CONNECTION_REFUSED
		return host + " refused the connection. If it's a server of yours, is it running?"
	case -7, -118: // TIMED_OUT, CONNECTION_TIMED_OUT
		return host + " took too long to answer."
	case -100, -101, -324: // CONNECTION_CLOSED, CONNECTION_RESET, EMPTY_RESPONSE
		return host + " ended the connection without an answer."
	case -109: // ADDRESS_UNREACHABLE
		return host + " can't be reached."
	case -21: // NETWORK_CHANGED
		return "The network changed while the page was loading. Try again."
	case -310: // TOO_MANY_REDIRECTS
		return host + " sent the page round in circles."
	case -6: // FILE_NOT_FOUND
		return "The file isn't there."
	case -300, -301, -302: // INVALID_URL, DISALLOWED_URL_SCHEME, UNKNOWN_URL_SCHEME
		return "The browser can't open this address."
	case -107, -113: // SSL_PROTOCOL_ERROR, SSL_VERSION_OR_CIPHER_MISMATCH
		return host + " doesn't offer a secure connection that works."
	}
	if code <= -200 && code > -300 {
		return "The connection to " + host + " isn't private: its certificate isn't good. The page wasn't opened."
	}
	return fmt.Sprintf("The page didn't load (%s).", strings.ToLower(strings.ReplaceAll(strings.TrimPrefix(name, "ERR_"), "_", " ")))
}

// stopped says why a download ended, from Chromium's reason.
func stopped(reason int) string {
	switch {
	case reason == 0:
		return "The download stopped."
	case reason == 3:
		return "The disk is full."
	case reason == 2:
		return "agentyard isn't allowed to write in the Downloads folder."
	case reason < 20:
		return "The file couldn't be written."
	case reason < 30:
		return "The connection was lost."
	case reason < 40:
		return "The site didn't send the file."
	}
	return "The download stopped."
}

// local reports whether an address is of this computer, whose certificates
// are people's own.
func local(address string) bool {
	u, err := url.Parse(address)
	if err != nil {
		return false
	}
	h := u.Hostname()
	return h == "localhost" || strings.HasSuffix(h, ".localhost") || h == "127.0.0.1" || h == "::1"
}

// web reports whether an address is one an agent's page may go to: not this
// computer's files, nor Chromium's own pages.
func web(address string) bool {
	u, err := url.Parse(address)
	if err != nil {
		return false
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https", "data", "blob":
		return true
	case "about":
		return u.Opaque == "blank" || u.Opaque == "srcdoc"
	}
	return false
}

// site is who asks, for a question's title.
func site(address string) string {
	if u, err := url.Parse(address); err == nil && u.Host != "" {
		return u.Host
	}
	return address
}

// wants says what a site asks to be allowed, in CEF's bits. ok is whether
// that's the user's to say: the rest has no use or no way here, as
// notifications and the camera, and is refused.
func wants(bits uint32) (what string, ok bool) {
	var all []string
	for _, w := range []struct {
		bit  uint32
		what string
	}{
		{1 << 4, "read what you copied"},
		{1 << 5, "use its cookies inside other sites"},
		{1 << 7, "see the fonts on this computer"},
		{1 << 14, "download several files"},
		{1 << 20, "use its cookies inside other sites"},
		{1 << 24, "change files you choose"},
		{1 << 25, "reach devices on your network"},
		{1 << 26, "reach devices on your network"},
		{1 << 27, "reach programs on this computer"},
	} {
		if bits&w.bit != 0 {
			bits &^= w.bit
			if !slices.Contains(all, w.what) {
				all = append(all, w.what)
			}
		}
	}
	return strings.Join(all, " and "), bits == 0 && len(all) > 0
}

// free is where name goes in dir without replacing a file. taken tells what's
// there already.
func free(dir, name string, taken func(path string) bool) string {
	name = filepath.Base(filepath.Clean("/" + strings.Map(func(r rune) rune {
		if r < ' ' || r == '/' || r == '\\' || r == ':' {
			return '_'
		}
		return r
	}, name)))
	name = strings.TrimLeft(name, ".") // nothing hidden
	if name == "" || name == "/" {
		name = "download"
	}
	ext := filepath.Ext(name)
	if x := filepath.Ext(strings.TrimSuffix(name, ext)); x == ".tar" {
		ext = x + ext
	}
	for n := 0; ; n++ {
		p := filepath.Join(dir, name)
		if n > 0 {
			p = filepath.Join(dir, fmt.Sprintf("%s (%d)%s", strings.TrimSuffix(name, ext), n, ext))
		}
		if !taken(p) {
			return p
		}
	}
}

// account splits a proxy's address, name:secret@host:port.
func account(proxy string) (who, at string) {
	if i := strings.LastIndex(proxy, "@"); i >= 0 {
		return proxy[:i], proxy[i+1:]
	}
	return "", proxy
}

// console is what a page's scripts and Chromium said in its console: the last
// maxLines of it.
type console struct {
	Lines []string
	Lost  int // lines before those
	Wrong int // errors, those lost too
}

const maxLines, maxLine = 200, 1000

// add takes a line; level is CEF's cef_log_severity_t.
func (o *console) add(level int, text, from string, line int) {
	kind := ""
	switch {
	case level >= 4:
		kind = "error: "
		o.Wrong++
	case level == 3:
		kind = "warning: "
	}
	if len(text) > maxLine {
		text = strings.ToValidUTF8(text[:maxLine], "") + "…"
	}
	if from != "" && len(from) <= 300 {
		text += fmt.Sprintf(" (%s:%d)", from, line)
	}
	if len(o.Lines) == maxLines {
		o.Lines = append(o.Lines[:0:0], o.Lines[1:]...)
		o.Lost++
	}
	o.Lines = append(o.Lines, kind+text)
}

// failed takes an entry of the DevTools protocol's log, for requests that
// failed: the console's own messages don't have those.
func (o *console) failed(params []byte) {
	var r struct {
		Entry struct{ Source, Level, Text, URL string }
	}
	if json.Unmarshal(params, &r) != nil || r.Entry.Source != "network" {
		return
	}
	text, level := r.Entry.Text, 3
	if r.Entry.Level == "error" {
		level = 4
	}
	if u := r.Entry.URL; u != "" && len(u) <= 300 {
		text += " " + u
	}
	o.add(level, text, "", 0)
}
