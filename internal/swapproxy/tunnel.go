package swapproxy

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"slices"
	"strings"
	"time"
)

// DialFunc reaches upstream.
type DialFunc func(ctx context.Context, network, addr string) (net.Conn, error)

func dialer(d DialFunc) DialFunc {
	if d != nil {
		return d
	}
	return (&net.Dialer{Timeout: 10 * time.Second}).DialContext
}

// proxyUser is the user name of a Proxy-Authorization (Basic), or "".
func proxyUser(h string) string {
	scheme, rest, _ := strings.Cut(h, " ")
	if !strings.EqualFold(scheme, "basic") {
		return ""
	}
	b, err := base64.StdEncoding.DecodeString(strings.TrimSpace(rest))
	if err != nil {
		return ""
	}
	user, _, _ := strings.Cut(string(b), ":")
	return user
}

// Tunnel answers a CONNECT to host:port on c for traffic that must not be
// opened (harness.Auth.Unopened): TLS stays between the harness and the
// service, byte for byte, so nothing is swapped in it. Only to one of
// hosts, on 443, and only for a TLS connection that asks for that host by
// name: an address may serve many sites.
func Tunnel(c net.Conn, host, port string, hosts []string, dial DialFunc, log *slog.Logger) {
	defer c.Close()
	if port != "443" || !slices.Contains(hosts, host) {
		log.Info("unopened tunnel refused: not a host for it", "host", host, "port", port)
		fmt.Fprintf(c, "HTTP/1.1 403 Forbidden\r\nContent-Length: 0\r\nX-Agentyard: nothing goes to %s unopened\r\n\r\n", host)
		return
	}
	up, err := dialer(dial)(context.Background(), "tcp", net.JoinHostPort(host, port))
	if err != nil {
		log.Info("unopened tunnel: couldn't connect", "host", host, "error", err.Error())
		fmt.Fprint(c, "HTTP/1.1 502 Bad Gateway\r\nContent-Length: 0\r\n\r\n")
		return
	}
	defer up.Close()
	fmt.Fprint(c, "HTTP/1.1 200 Connection Established\r\n\r\n")
	_ = c.SetReadDeadline(time.Now().Add(30 * time.Second))
	name, hello := serverName(c)
	_ = c.SetReadDeadline(time.Time{})
	if !strings.EqualFold(name, host) {
		log.Info("unopened tunnel refused: its TLS asks for another host", "host", host, "asked", name)
		return
	}
	log.Debug("unopened tunnel", "host", host)
	splice(c, io.MultiReader(bytes.NewReader(hello), c), up)
}

// serverName reads a TLS client's hello from c: the host it asks for ("":
// none, or it isn't TLS), and every byte read.
func serverName(c net.Conn) (name string, read []byte) {
	var buf bytes.Buffer
	stop := errors.New("read")
	_ = tls.Server(listenOnly{c, io.TeeReader(c, &buf)}, &tls.Config{
		GetConfigForClient: func(h *tls.ClientHelloInfo) (*tls.Config, error) {
			name = h.ServerName
			return nil, stop
		},
	}).Handshake()
	return name, buf.Bytes()
}

// listenOnly is a connection that's read through r and never written.
type listenOnly struct {
	net.Conn
	r io.Reader
}

func (l listenOnly) Read(p []byte) (int, error)  { return l.r.Read(p) }
func (l listenOnly) Write(p []byte) (int, error) { return 0, io.ErrClosedPipe }

// splice carries c (read through r) and up to each other until both end.
func splice(c net.Conn, r io.Reader, up net.Conn) {
	done := make(chan struct{})
	go func() {
		_, _ = io.Copy(up, r)
		if tc, ok := up.(interface{ CloseWrite() error }); ok {
			_ = tc.CloseWrite()
		}
		close(done)
	}()
	_, _ = io.Copy(c, up)
	// What c still says has nobody to hear it.
	_ = c.SetReadDeadline(time.Now())
	<-done
}
