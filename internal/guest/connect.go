package guest

import (
	"bufio"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"time"
)

// Connect opens a TCP connection to host:port through the HTTPS proxy at
// proxy (http://[user:token@]host:port, a sandbox's HTTPS_PROXY) with
// CONNECT, then copies stdin to it and it to stdout until the server's side ends:
// ssh's ProxyCommand in a sandbox whose only way out is that proxy.
func Connect(ctx context.Context, proxy, host, port string, stdin io.Reader, stdout io.Writer) error {
	if proxy == "" {
		return errors.New("no HTTPS_PROXY: this sandbox has its own network, so ssh needs no ProxyCommand")
	}
	u, err := url.Parse(proxy)
	if err != nil || u.Host == "" {
		return fmt.Errorf("HTTPS_PROXY %q isn't a proxy URL", proxy)
	}
	d := net.Dialer{Timeout: 10 * time.Second}
	c, err := d.DialContext(ctx, "tcp", u.Host)
	if err != nil {
		return err
	}
	defer c.Close()
	target := net.JoinHostPort(host, port)
	req := "CONNECT " + target + " HTTP/1.1\r\nHost: " + target + "\r\n"
	if u.User != nil {
		pw, _ := u.User.Password()
		req += "Proxy-Authorization: Basic " + base64.StdEncoding.EncodeToString([]byte(u.User.Username()+":"+pw)) + "\r\n"
	}
	if _, err := io.WriteString(c, req+"\r\n"); err != nil {
		return err
	}
	br := bufio.NewReader(c)
	resp, err := http.ReadResponse(br, &http.Request{Method: http.MethodConnect})
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		why := resp.Header.Get("X-Agentyard")
		if why == "" {
			why = resp.Status
		}
		return fmt.Errorf("the proxy refused %s: %s", target, why)
	}
	// Until the server's side ends: stdin ending (ssh is done sending)
	// only half-closes the connection.
	go func() { _, _ = io.Copy(c, stdin); closeWrite(c) }()
	_, err = io.Copy(stdout, br)
	return err
}

func closeWrite(c net.Conn) {
	if cw, ok := c.(interface{ CloseWrite() error }); ok {
		_ = cw.CloseWrite()
	}
}
