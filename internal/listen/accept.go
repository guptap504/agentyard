// Package listen is listeners that keep going: Next takes connections for
// as long as a listener is open (accept.go), and Unix is a Unix listener
// that outlasts its socket's file being deleted (lasting.go).
package listen

import (
	"errors"
	"net"
	"sync"
	"time"
)

// Next is ln's next connection, and an error only once ln is closed. Other
// errors pass, as when the process has no file descriptor left: a server
// that ends at one never answers again.
func Next(ln net.Listener) (net.Conn, error) {
	wait := 5 * time.Millisecond
	for tries := 0; ; tries++ {
		c, err := ln.Accept()
		if err == nil {
			return c, nil
		}
		var ne net.Error
		if errors.Is(err, net.ErrClosed) || !errors.As(err, &ne) || tries > 1000 {
			return nil, err
		}
		time.Sleep(wait)
		wait = min(2*wait, time.Second)
	}
}

// Limit bounds the connections open at a time on a listener whose other end
// isn't trusted, so that it leaves file descriptors for everyone else. More
// are closed as they come.
type Limit struct {
	Max int

	mu   sync.Mutex
	open int
}

// Take has c counted until it's closed, or closes it and is false.
func (l *Limit) Take(c net.Conn) (net.Conn, bool) {
	l.mu.Lock()
	full := l.open >= l.Max
	if !full {
		l.open++
	}
	l.mu.Unlock()
	if full {
		c.Close()
		return nil, false
	}
	return &counted{Conn: c, l: l}, true
}

type counted struct {
	net.Conn
	l    *Limit
	once sync.Once
}

func (c *counted) Close() error {
	err := c.Conn.Close()
	c.once.Do(func() {
		c.l.mu.Lock()
		c.l.open--
		c.l.mu.Unlock()
	})
	return err
}
