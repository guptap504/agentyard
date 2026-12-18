package main

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"time"
)

// cmdUpstream is a fake HTTPS API on the host: it logs which auth header
// values it got (so the test can show the swapped token arrived) and
// answers 200 only for the expected token, 401 otherwise.
func cmdUpstream(args []string) error {
	fs := flag.NewFlagSet("upstream", flag.ExitOnError)
	listen := fs.String("listen", "127.0.0.1:8443", "")
	cert := fs.String("cert", "", "")
	key := fs.String("key", "", "")
	want := fs.String("want-file", "", "file holding the token that earns a 200")
	logPath := fs.String("log", "", "")
	fs.Parse(args)
	lw := io.Writer(os.Stderr)
	if *logPath != "" {
		f, err := os.OpenFile(*logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			return err
		}
		lw = f
	}
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		wantTok, _ := os.ReadFile(*want)
		wt := strings.TrimSpace(string(wantTok))
		auth := r.Header.Get("Authorization")
		xk := r.Header.Get("X-Api-Key")
		ok := wt != "" && (auth == "Bearer "+wt || xk == wt)
		rec := map[string]any{"t": time.Now().UTC().Format("15:04:05.000"), "proto": r.Proto, "method": r.Method, "path": r.URL.Path,
			"authorization": auth, "x-api-key": xk, "ok": ok, "ua": r.UserAgent()}
		b, _ := json.Marshal(rec)
		lw.Write(append(b, '\n'))
		w.Header().Set("Content-Type", "application/json")
		if !ok {
			w.WriteHeader(401)
			fmt.Fprintln(w, `{"type":"error","error":{"type":"authentication_error","message":"fake upstream: bad token"}}`)
			return
		}
		fmt.Fprintln(w, `{"ok":true}`) // never echo the token back into the sandbox
	})
	return http.ListenAndServeTLS(*listen, *cert, *key, h)
}

// cmdFwd runs inside the sandbox: a TCP listener on loopback whose every
// connection is relayed to the host Unix socket (the proxy). HTTPS_PROXY
// points here.
func cmdFwd(args []string) error {
	if len(args) != 2 {
		return fmt.Errorf("fwd LISTEN UNIXSOCK")
	}
	ln, err := net.Listen("tcp", args[0])
	if err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "fwd: %s -> unix:%s\n", args[0], args[1])
	for {
		c, err := ln.Accept()
		if err != nil {
			return err
		}
		go func() {
			defer c.Close()
			u, err := net.Dial("unix", args[1])
			if err != nil {
				fmt.Fprintln(os.Stderr, "fwd: dial:", err)
				return
			}
			defer u.Close()
			done := make(chan struct{})
			go func() { io.Copy(u, c); u.(*net.UnixConn).CloseWrite(); close(done) }()
			io.Copy(c, u)
			<-done
		}()
	}
}

func cmdUDSEcho(args []string) error {
	if len(args) != 1 {
		return fmt.Errorf("udsecho PATH")
	}
	os.Remove(args[0])
	ln, err := net.Listen("unix", args[0])
	if err != nil {
		return err
	}
	fmt.Fprintln(os.Stderr, "udsecho: listening on", args[0])
	for {
		c, err := ln.Accept()
		if err != nil {
			return err
		}
		go func() {
			defer c.Close()
			// SO_PEERCRED: what the host sees as the caller.
			cred := peerCred(c)
			sc := bufio.NewScanner(c)
			for sc.Scan() {
				fmt.Fprintf(c, "echo(%s): %s\n", cred, sc.Text())
				fmt.Fprintf(os.Stderr, "udsecho: got %q from %s\n", sc.Text(), cred)
			}
		}()
	}
}

func cmdUDSDial(args []string) error {
	if len(args) != 2 {
		return fmt.Errorf("udsdial PATH MSG")
	}
	start := time.Now()
	c, err := net.Dial("unix", args[0])
	if err != nil {
		return err
	}
	defer c.Close()
	fmt.Fprintln(c, args[1])
	line, err := bufio.NewReader(c).ReadString('\n')
	if err != nil {
		return err
	}
	fmt.Printf("%s(round trip incl. connect %s)\n", line, time.Since(start).Round(time.Microsecond))
	// Latency: 1000 sequential round trips on one connection.
	br := bufio.NewReader(c)
	t := time.Now()
	for i := 0; i < 1000; i++ {
		fmt.Fprintln(c, "x")
		if _, err := br.ReadString('\n'); err != nil {
			return err
		}
	}
	fmt.Printf("1000 round trips: %s (%.1f µs each)\n", time.Since(t).Round(time.Millisecond), float64(time.Since(t).Microseconds())/1000)
	return nil
}

// cmdProbe tries every way out that isn't the proxy.
func cmdProbe(args []string) error {
	try := func(name string, f func() error) {
		err := f()
		if err == nil {
			fmt.Printf("%-40s OPEN (bad)\n", name)
		} else {
			fmt.Printf("%-40s blocked: %v\n", name, err)
		}
	}
	d := net.Dialer{Timeout: 3 * time.Second}
	try("tcp 1.1.1.1:443", func() error {
		c, err := d.Dial("tcp", "1.1.1.1:443")
		if c != nil {
			c.Close()
		}
		return err
	})
	try("tcp 140.82.112.3:22 (github)", func() error {
		c, err := d.Dial("tcp", "140.82.112.3:22")
		if c != nil {
			c.Close()
		}
		return err
	})
	try("udp 8.8.8.8:53 (raw DNS query)", func() error {
		c, err := d.Dial("udp", "8.8.8.8:53")
		if err != nil {
			return err
		}
		defer c.Close()
		// minimal DNS query for example.com A
		q := []byte{0x12, 0x34, 1, 0, 0, 1, 0, 0, 0, 0, 0, 0, 7, 'e', 'x', 'a', 'm', 'p', 'l', 'e', 3, 'c', 'o', 'm', 0, 0, 1, 0, 1}
		if _, err := c.Write(q); err != nil {
			return err
		}
		c.SetReadDeadline(time.Now().Add(3 * time.Second))
		buf := make([]byte, 512)
		_, err = c.Read(buf)
		return err
	})
	try("resolver: lookup api.anthropic.com", func() error {
		r := &net.Resolver{PreferGo: true}
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		_, err := r.LookupHost(ctx, "api.anthropic.com")
		return err
	})
	try("tcp host loopback 127.0.0.1:22", func() error {
		c, err := d.Dial("tcp", "127.0.0.1:22")
		if c != nil {
			c.Close()
		}
		return err
	})
	try("https direct (no proxy) api.anthropic.com", func() error {
		tr := &http.Transport{Proxy: nil, TLSClientConfig: &tls.Config{}}
		cl := &http.Client{Transport: tr, Timeout: 5 * time.Second}
		resp, err := cl.Get("https://api.anthropic.com/")
		if resp != nil {
			resp.Body.Close()
		}
		return err
	})
	ifs, _ := net.Interfaces()
	for _, i := range ifs {
		addrs, _ := i.Addrs()
		fmt.Printf("interface %s flags=%v addrs=%v\n", i.Name, i.Flags, addrs)
	}
	return nil
}
