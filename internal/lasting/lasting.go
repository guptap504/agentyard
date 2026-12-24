// Package lasting has listeners that outlast what ends an ordinary one: an
// Accept that fails for the moment (no file descriptor left), and a Unix
// socket's file deleted under it, after which nobody could reach it.
package lasting

import (
	"errors"
	"io/fs"
	"net"
	"os"
	"sync"
	"time"
)

// Every is how often a Unix socket's file is looked for.
var Every = 2 * time.Second

// Unix listens at path, for this user alone, in place of what's there.
func Unix(path string) (net.Listener, error) {
	ln, err := listen(path)
	if err != nil {
		return nil, err
	}
	l := &listener{ln: ln, path: path, closed: make(chan struct{})}
	go l.watch()
	return l, nil
}

// Keep is ln, with an Accept that fails only once it's closed.
func Keep(ln net.Listener) net.Listener {
	return &listener{ln: ln, closed: make(chan struct{})}
}

func listen(path string) (net.Listener, error) {
	_ = os.Remove(path)
	ln, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	_ = os.Chmod(path, 0o600)
	return ln, nil
}

type listener struct {
	path   string
	mu     sync.Mutex
	ln     net.Listener
	closed chan struct{}
	once   sync.Once
}

func (l *listener) now() net.Listener {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.ln
}

func (l *listener) Accept() (net.Conn, error) {
	for {
		ln := l.now()
		c, err := ln.Accept()
		if err == nil {
			return c, nil
		}
		select {
		case <-l.closed:
			return nil, net.ErrClosed
		default:
		}
		if l.now() != ln {
			continue // its file went, and it's another now
		}
		if errors.Is(err, net.ErrClosed) {
			return nil, err
		}
		select {
		case <-l.closed:
		case <-time.After(100 * time.Millisecond):
		}
	}
}

func (l *listener) Addr() net.Addr { return l.now().Addr() }

func (l *listener) Close() error {
	err := net.ErrClosed
	l.once.Do(func() {
		close(l.closed)
		l.mu.Lock()
		defer l.mu.Unlock()
		err = l.ln.Close()
	})
	return err
}

func (l *listener) watch() {
	t := time.NewTicker(Every)
	defer t.Stop()
	for {
		select {
		case <-l.closed:
			return
		case <-t.C:
		}
		if _, err := os.Lstat(l.path); errors.Is(err, fs.ErrNotExist) {
			l.again()
		}
	}
}

func (l *listener) again() {
	l.mu.Lock()
	defer l.mu.Unlock()
	select {
	case <-l.closed:
		return
	default:
	}
	ln, err := listen(l.path)
	if err != nil {
		return // its folder went too, or is read-only: later
	}
	old := l.ln
	l.ln = ln
	if u, ok := old.(*net.UnixListener); ok {
		u.SetUnlinkOnClose(false) // the file is the new one's
	}
	old.Close()
}
