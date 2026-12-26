// Package ports is what listens on TCP in a sandbox, and forwards to it.
//
//   - Scan and Watch read a Linux machine's listening sockets from /proc
//     (/proc/net/tcp and tcp6, and which process holds each), for the
//     guest end of a sandbox's relay: Rex sees only the processes under a
//     tab's own pty, and a VM or container tab's programs run under the
//     sandbox's exec client instead.
//   - Listen and Serve are a forward: a listener on this machine's
//     loopback (never every interface) whose connections are dialled
//     somewhere else, such as into a sandbox through its relay.
package ports

import (
	"context"
	"errors"
	"io"
	"net"
	"slices"
	"strconv"
	"time"

	"github.com/guptap504/agentyard/internal/driver"
	"github.com/guptap504/agentyard/internal/listen"
)

// ErrUnsupported: Scan reads only Linux's /proc.
var ErrUnsupported = errors.New("ports: listing listening sockets needs Linux's /proc")

// Watch scans every interval and calls fn with the ports whenever they
// change (first with what listens at the start), until ctx ends. It
// returns at once when Scan can't work here. skip is a pid whose sockets
// aren't the sandbox's own (the relay's: its egress proxy).
func Watch(ctx context.Context, every time.Duration, skip int, fn func([]driver.ListenPort)) error {
	var last []driver.ListenPort
	first := true
	for {
		ps, err := scan(procRoot, skip)
		if errors.Is(err, ErrUnsupported) {
			return err
		}
		if err == nil && (first || !slices.Equal(ps, last)) {
			fn(ps)
			last, first = ps, false
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(every):
		}
	}
}

// Scan is what listens on TCP now, sorted by port then address.
func Scan() ([]driver.ListenPort, error) { return scan(procRoot, 0) }

// Listen listens on 127.0.0.1:preferred, or a free port there when that
// one is taken (or preferred is 0).
func Listen(preferred int) (net.Listener, error) {
	if preferred > 0 {
		if ln, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(preferred))); err == nil {
			return ln, nil
		}
	}
	return net.Listen("tcp", "127.0.0.1:0")
}

// Serve accepts on ln until it's closed, and joins each connection with
// one dial makes. A failed dial closes the connection.
func Serve(ln net.Listener, dial func(context.Context) (net.Conn, error)) {
	for {
		c, err := listen.Next(ln)
		if err != nil {
			return
		}
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			d, err := dial(ctx)
			cancel()
			if err != nil {
				c.Close()
				return
			}
			Splice(c, d)
		}()
	}
}

// Splice copies both ways until both sides end, then closes both. When
// one side ends, the other is told with a half-close (its reader sees
// EOF and can still answer), or a full close where a half-close isn't
// there or fails: on Windows a Unix socket's shutdown can fail, and the
// reader would wait for an EOF that never comes.
func Splice(a, b net.Conn) {
	done := make(chan struct{}, 2)
	cp := func(dst, src net.Conn) {
		_, _ = io.Copy(dst, src)
		if cw, ok := dst.(interface{ CloseWrite() error }); !ok || cw.CloseWrite() != nil {
			dst.Close()
		}
		done <- struct{}{}
	}
	go cp(a, b)
	go cp(b, a)
	<-done
	<-done
	a.Close()
	b.Close()
}

// Port is the port of a 127.0.0.1 listener.
func Port(ln net.Listener) int {
	if a, ok := ln.Addr().(*net.TCPAddr); ok {
		return a.Port
	}
	return 0
}
