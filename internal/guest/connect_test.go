package guest

import (
	"bufio"
	"bytes"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
)

// A fake HTTPS proxy: CONNECT to an allowed target splices to it.
func TestConnectThroughTheProxy(t *testing.T) {
	target, _ := net.Listen("tcp", "127.0.0.1:0")
	defer target.Close()
	go func() {
		c, err := target.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		l, _ := bufio.NewReader(c).ReadString('\n')
		io.WriteString(c, "SSH-2.0-server got "+l)
	}()
	px, _ := net.Listen("tcp", "127.0.0.1:0")
	defer px.Close()
	var auth string
	go func() {
		for {
			c, err := px.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				br := bufio.NewReader(c)
				req, err := http.ReadRequest(br)
				if err != nil {
					return
				}
				auth = req.Header.Get("Proxy-Authorization")
				if req.Host != "git.example:22" {
					io.WriteString(c, "HTTP/1.1 403 Forbidden\r\nX-Agentyard: git.other isn't on this agent's network allowlist\r\n\r\n")
					return
				}
				up, err := net.Dial("tcp", target.Addr().String())
				if err != nil {
					return
				}
				defer up.Close()
				io.WriteString(c, "HTTP/1.1 200 Connection Established\r\n\r\n")
				go io.Copy(up, br)
				io.Copy(c, up)
			}()
		}
	}()
	var out bytes.Buffer
	err := Connect(t.Context(), "http://agent:tok@"+px.Addr().String(), "git.example", "22", strings.NewReader("hello\n"), &out)
	if err != nil || out.String() != "SSH-2.0-server got hello\n" {
		t.Fatalf("connect: %v %q", err, out.String())
	}
	if auth != "Basic YWdlbnQ6dG9r" {
		t.Errorf("auth %q", auth)
	}
	err = Connect(t.Context(), "http://"+px.Addr().String(), "git.other", "22", strings.NewReader(""), io.Discard)
	if err == nil || !strings.Contains(err.Error(), "isn't on this agent's network allowlist") {
		t.Errorf("refused: %v", err)
	}
	if err := Connect(t.Context(), "", "h", "22", nil, nil); err == nil {
		t.Error("no proxy")
	}
}
