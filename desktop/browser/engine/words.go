package main

import (
	"fmt"
	"net/url"
	"path/filepath"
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

// site is who asks, for a question's title.
func site(address string) string {
	if u, err := url.Parse(address); err == nil && u.Host != "" {
		return u.Host
	}
	return address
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
