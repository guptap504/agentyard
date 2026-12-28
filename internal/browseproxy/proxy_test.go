package browseproxy

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"testing"
)

func start(t *testing.T, r Rule) (*Proxy, *http.Client) {
	t.Helper()
	if r.Own == nil {
		r.Own = func(context.Context, int) (net.Conn, error) { return nil, errors.New("nothing listens there") }
	}
	p, err := New(func() Rule { return r })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)
	at, err := url.Parse("http://" + p.Address())
	if err != nil {
		t.Fatal(err)
	}
	tr := &http.Transport{Proxy: func(*http.Request) (*url.URL, error) { return at, nil }, TLSClientConfig: &tls.Config{InsecureSkipVerify: true}} //nolint:gosec // a test's
	t.Cleanup(tr.CloseIdleConnections)
	return p, &http.Client{Transport: tr}
}

func port(t *testing.T, raw string) int {
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	n, _ := strconv.Atoi(u.Port())
	return n
}

func get(c *http.Client, url string) string {
	r, err := c.Get(url)
	if err != nil {
		return "error: " + err.Error()
	}
	defer r.Body.Close()
	b, _ := io.ReadAll(r.Body)
	return fmt.Sprint(r.StatusCode, " ", string(b))
}

// localhost is the agent's, plain and encrypted, and whatever its number.
func TestLocalhostIsTheAgents(t *testing.T) {
	say := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Proxy-Authorization") != "" {
			t.Error("the site got the proxy's secret")
		}
		fmt.Fprint(w, "hello from "+r.Host)
	})
	plain, safe := httptest.NewServer(say), httptest.NewTLSServer(say)
	defer plain.Close()
	defer safe.Close()
	var asked []int
	to := map[int]string{3000: plain.Listener.Addr().String(), 3443: safe.Listener.Addr().String()}
	p, c := start(t, Rule{Own: func(ctx context.Context, port int) (net.Conn, error) {
		asked = append(asked, port)
		if to[port] == "" {
			return nil, errors.New("nothing listens there")
		}
		return new(net.Dialer).DialContext(ctx, "tcp", to[port])
	}})
	for _, u := range []string{"http://localhost:3000/", "https://localhost:3443/", "http://127.0.0.1:3000/", "http://app.localhost:3000/", "http://[::1]:3000/", "http://0.0.0.0:3000/"} {
		if got := get(c, u); !strings.HasPrefix(got, "200 hello from ") {
			t.Errorf("%s: %s", u, got)
		}
	}
	// The user's own servers, by their real ports, aren't there.
	n := port(t, plain.URL)
	if got := get(c, plain.URL); !strings.HasPrefix(got, "403 ") || asked[len(asked)-1] != n {
		t.Errorf("a port of the user's: %s", got)
	}
	if no := p.Refused(); len(no) != 1 || no[0] != fmt.Sprintf("localhost:%d: nothing listens there", n) {
		t.Errorf("refused: %q", no)
	}
	if no := p.Refused(); len(no) != 0 {
		t.Errorf("told twice: %q", no)
	}
}

// The way into a sandbox opens also when nothing listens at its end.
func TestNothingAnswers(t *testing.T) {
	p, c := start(t, Rule{Own: func(context.Context, int) (net.Conn, error) {
		us, them := net.Pipe()
		go func() {
			_, _ = them.Read(make([]byte, 1))
			them.Close()
		}()
		return us, nil
	}})
	if got := get(c, "http://localhost:3000/"); got != "403 agentyard: localhost:3000: nothing answers there\n" {
		t.Errorf("%q", got)
	}
	get(c, "https://localhost:3443/")
	if got := strings.Join(p.Refused(), "|"); got != "localhost:3000: nothing answers there|localhost:3443: nothing answers there" {
		t.Errorf("%q", got)
	}
}

// Only the hosts a sandbox may reach, plain or not, and never by a name that
// leads to the user's computer.
func TestHosts(t *testing.T) {
	p, c := start(t, Rule{Hosts: []string{"good.test", "*.wild.test", "localtest.me", "127.0.0.1.nip.io"}})
	for _, u := range []string{"http://bad.test/", "https://bad.test/", "http://wild.test/", "http://good.test.evil.test/", "http://192.168.1.1/", "http://169.254.169.254/latest"} {
		if got := get(c, u); !strings.HasPrefix(got, "403 ") && !strings.Contains(got, "Forbidden") {
			t.Errorf("%s: %s", u, got)
		}
	}
	if got := get(c, "http://good.test/"); !strings.HasPrefix(got, "502 ") {
		t.Errorf("a name that leads nowhere: %s", got)
	}
	if no := strings.Join(p.Refused(), "\n"); !strings.Contains(no, "good.test: no such host") || !strings.Contains(no, "bad.test isn't among the hosts") || !strings.Contains(no, "169.254.169.254 isn't") {
		t.Errorf("refused: %s", no)
	}
	for at, want := range map[string]string{"127.0.0.1": "own computer", "::1": "own computer", "0.0.0.0": "own computer", "169.254.169.254": "address of the user's", "10.1.2.3": "", "93.184.216.34": ""} {
		err := p.leads(Rule{Hosts: []string{"good.test"}}, "good.test", mustAddr(at))
		if want == "" != (err == nil) || err != nil && !strings.Contains(err.Error(), want) {
			t.Errorf("good.test at %s: %v", at, err)
		}
	}
	// An agent of another machine: the network here isn't its own.
	for _, at := range []string{"10.1.2.3", "192.168.1.1", "100.100.1.1", "127.0.0.1", "fd00::1"} {
		if p.leads(Rule{Any: true, Far: true}, "x.test", mustAddr(at)) == nil {
			t.Errorf("a far agent reaches %s", at)
		}
	}
	// One on this computer without a sandbox reaches it all already.
	if err := p.leads(Rule{Any: true, Here: true}, "x.test", mustAddr("127.0.0.1")); err != nil {
		t.Error(err)
	}
}

func TestOnlyWithItsSecret(t *testing.T) {
	p, _ := start(t, Rule{Any: true, Here: true})
	for _, auth := range []string{"", "Basic YWdlbnQ6eA==", "Basic !", "Bearer x"} {
		for _, line := range []string{"CONNECT localhost:1 HTTP/1.1\r\nHost: localhost:1\r\n", "GET http://localhost:1/ HTTP/1.1\r\nHost: localhost:1\r\n"} {
			c, err := net.Dial("tcp", p.ln.Addr().String())
			if err != nil {
				t.Fatal(err)
			}
			if auth != "" {
				line += "Proxy-Authorization: " + auth + "\r\n"
			}
			fmt.Fprint(c, line+"\r\n")
			r, err := http.ReadResponse(bufio.NewReader(c), nil)
			if err != nil || r.StatusCode != 407 {
				t.Errorf("%q with %q: %v %v", line, auth, r, err)
			}
			c.Close()
		}
	}
}

func mustAddr(s string) netip.Addr { return netip.MustParseAddr(s) }
