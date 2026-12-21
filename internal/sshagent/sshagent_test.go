package sshagent

import (
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"encoding/base64"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"
)

// GitHub's published fingerprints for the built-in keys.
func TestBuiltinGitHubKeys(t *testing.T) {
	want := map[string]bool{
		"SHA256:+DiY3wvvV6TuJJhbpZisF/zLDA0zPMSvHdkr4UvCOqU": true, // ed25519
		"SHA256:p2QAMXNIC1TJYWeIOttrVc98/R1BUFWu3/LiyKgUfQM": true, // ecdsa
		"SHA256:uNiVztksCsDhcc0u9e8BujQXVUpKZIDTMczCvj3tD2s": true, // rsa
	}
	ks := HostKeys([]string{"github.com", "example.com"}, nil)
	if len(ks["github.com"]) != 3 || ks["example.com"] != nil {
		t.Fatalf("keys: %v", ks)
	}
	for _, k := range ks["github.com"] {
		if !want[ssh.FingerprintSHA256(k)] {
			t.Errorf("built-in key %s isn't GitHub's", ssh.FingerprintSHA256(k))
		}
	}
}

func newKey(t *testing.T) (ed25519.PrivateKey, ssh.Signer) {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	s, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	return priv, s
}

func TestKnownHostsFiles(t *testing.T) {
	_, a := newKey(t)
	_, b := newKey(t)
	_, c := newKey(t)
	salt := []byte("0123456789abcdefghij")
	m := hmac.New(sha1.New, salt)
	m.Write([]byte("git.example.org"))
	hashed := "|1|" + base64.StdEncoding.EncodeToString(salt) + "|" + base64.StdEncoding.EncodeToString(m.Sum(nil))
	line := func(names string, k ssh.Signer) string {
		return names + " " + strings.TrimSpace(string(ssh.MarshalAuthorizedKey(k.PublicKey())))
	}
	f := filepath.Join(t.TempDir(), "known_hosts")
	text := strings.Join([]string{
		"# comment",
		line("gitlab.com,1.2.3.4", a),
		line(hashed, b),
		line("[other.org]:2222", c),
		"@revoked " + line("*", c),
		"@cert-authority " + line("*.corp", a),
	}, "\n") + "\n"
	if err := os.WriteFile(f, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	ks := HostKeys([]string{"gitlab.com", "git.example.org", "other.org"}, []string{f, filepath.Join(t.TempDir(), "missing")})
	if len(ks["gitlab.com"]) != 1 || len(ks["git.example.org"]) != 1 || ks["other.org"] != nil {
		t.Errorf("keys: %v", ks)
	}
	if txt := KnownHostsText(ks); !strings.Contains(txt, "git.example.org ssh-ed25519 ") || strings.Count(txt, "\n") != 2 {
		t.Errorf("text:\n%s", txt)
	}
}

// harness: an upstream keyring with two keys, the filter in front of it.
type harness struct {
	t        *testing.T
	allowed  ssh.Signer
	other    ssh.Signer
	hostKey  ssh.Signer
	mu       sync.Mutex
	uses     []Use
	upstream string
	pol      *Policy
}

func newHarness(t *testing.T) *harness {
	h := &harness{t: t}
	ka, allowed := newKey(t)
	kb, other := newKey(t)
	_, h.hostKey = newKey(t)
	h.allowed, h.other = allowed, other
	ring := agent.NewKeyring()
	ring.Add(agent.AddedKey{PrivateKey: ka, Comment: "allowed"})
	ring.Add(agent.AddedKey{PrivateKey: kb, Comment: "other"})
	dir, err := os.MkdirTemp("", "sa")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	h.upstream = filepath.Join(dir, "up.sock")
	ln, err := net.Listen("unix", h.upstream)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go agent.ServeAgent(ring, c)
		}
	}()
	h.pol = &Policy{Keys: []string{ssh.FingerprintSHA256(allowed.PublicKey())}, Hosts: map[string][]ssh.PublicKey{"testhost": {h.hostKey.PublicKey()}}}
	return h
}

func (h *harness) server() *Server {
	return &Server{
		Source: func() string { return h.upstream },
		Policy: func() *Policy { return h.pol },
		Log:    func(u Use) { h.mu.Lock(); h.uses = append(h.uses, u); h.mu.Unlock() },
	}
}

// client is a connection to the filter.
func (h *harness) client() agent.ExtendedAgent {
	a, b := net.Pipe()
	go h.server().Serve(a)
	h.t.Cleanup(func() { b.Close() })
	return agent.NewClient(b).(agent.ExtendedAgent)
}

func bind(t *testing.T, c agent.ExtendedAgent, host ssh.Signer, session []byte, fwd bool) error {
	t.Helper()
	sig, err := host.Sign(rand.Reader, session)
	if err != nil {
		t.Fatal(err)
	}
	return extension(c, host.PublicKey().Marshal(), session, ssh.Marshal(sig), fwd)
}

func extension(c agent.ExtendedAgent, hostKey, session, sig []byte, fwd bool) error {
	_, err := c.Extension("session-bind@openssh.com", ssh.Marshal(struct {
		HostKey, Session, Sig []byte
		Fwd                   bool
	}{hostKey, session, sig, fwd}))
	if err == agent.ErrExtensionUnsupported {
		return nil // the client library's answer to an empty success
	}
	return err
}

// userauth is what ssh asks an agent to sign to log in: the session id
// first.
func userauth(session []byte) []byte {
	return ssh.Marshal(struct {
		Session []byte
		Rest    []byte `ssh:"rest"`
	}{session, []byte{50, 0, 0, 0, 3, 'g', 'i', 't'}})
}

func TestFilter(t *testing.T) {
	h := newHarness(t)
	session := []byte("session-1")

	c := h.client()
	ks, err := c.List()
	if err != nil || len(ks) != 1 || ks[0].Comment != "allowed" {
		t.Fatalf("list = %v, %v", ks, err)
	}
	// No bind: refused.
	if _, err := c.Sign(h.allowed.PublicKey(), userauth(session)); err == nil {
		t.Error("signed with no bind")
	}
	if err := bind(t, c, h.hostKey, session, false); err != nil {
		t.Fatal(err)
	}
	sig, err := c.Sign(h.allowed.PublicKey(), userauth(session))
	if err != nil || h.allowed.PublicKey().Verify(userauth(session), sig) != nil {
		t.Fatalf("sign = %v", err)
	}
	if _, err := c.Sign(h.other.PublicKey(), userauth(session)); err == nil {
		t.Error("signed with a key it may not use")
	}
	if _, err := c.Sign(h.allowed.PublicKey(), userauth([]byte("session-2"))); err == nil {
		t.Error("signed for another session")
	}
	if err := c.Add(agent.AddedKey{PrivateKey: ed25519.NewKeyFromSeed(make([]byte, 32))}); err == nil {
		t.Error("added a key")
	}
	if err := c.RemoveAll(); err == nil {
		t.Error("removed the keys")
	}

	// Another server: bound, but not an allowed host.
	_, stranger := newKey(t)
	c2 := h.client()
	if err := bind(t, c2, stranger, session, false); err != nil {
		t.Fatal(err)
	}
	if _, err := c2.Sign(h.allowed.PublicKey(), userauth(session)); err == nil {
		t.Error("signed for a server that isn't allowed")
	}
	// A forged bind (an allowed host's key, someone else's signature).
	c3 := h.client()
	bad, _ := stranger.Sign(rand.Reader, session)
	if err := extension(c3, h.hostKey.PublicKey().Marshal(), session, ssh.Marshal(bad), false); err == nil {
		t.Error("a forged bind was accepted")
	}
	if _, err := c3.Sign(h.allowed.PublicKey(), userauth(session)); err == nil {
		t.Error("signed after a forged bind")
	}
	// Forwarding the agent on.
	c4 := h.client()
	if err := bind(t, c4, h.hostKey, session, true); err != nil {
		t.Fatal(err)
	}
	if _, err := c4.Sign(h.allowed.PublicKey(), userauth(session)); err == nil {
		t.Error("signed on a forwarded connection")
	}

	h.mu.Lock()
	defer h.mu.Unlock()
	var ok, refused int
	for _, u := range h.uses {
		if u.Refused == "" {
			ok++
			if u.Host != "testhost" || u.Comment != "allowed" {
				t.Errorf("use: %+v", u)
			}
		} else {
			refused++
		}
	}
	if ok != 1 || refused < 5 {
		t.Errorf("uses: %+v", h.uses)
	}

	// SSH off for the agent: no keys.
	h.pol = nil
	if ks, err := h.client().List(); err != nil || len(ks) != 0 {
		t.Errorf("list with no policy = %v, %v", ks, err)
	}
}

// The real OpenSSH client logs in through the filter, which signs once
// ssh has bound the connection to the allowed server.
func TestOpenSSHLogsInThroughTheFilter(t *testing.T) {
	if runtime.GOOS == "windows" {
		// The client this stands for is the sandbox's (Linux) OpenSSH;
		// Windows' ssh.exe takes neither a unix socket agent nor -F /dev/null.
		t.Skip("the sandbox's ssh is Linux's")
	}
	sshBin, err := exec.LookPath("ssh")
	if err != nil {
		t.Skip("no ssh client")
	}
	h := newHarness(t)
	cfg := &ssh.ServerConfig{PublicKeyCallback: func(_ ssh.ConnMetadata, k ssh.PublicKey) (*ssh.Permissions, error) {
		if ssh.FingerprintSHA256(k) == ssh.FingerprintSHA256(h.allowed.PublicKey()) {
			return nil, nil
		}
		return nil, os.ErrPermission
	}}
	cfg.AddHostKey(h.hostKey)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				sc, chans, reqs, err := ssh.NewServerConn(c, cfg)
				if err != nil {
					c.Close()
					return
				}
				go ssh.DiscardRequests(reqs)
				for nc := range chans {
					ch, creqs, err := nc.Accept()
					if err != nil {
						continue
					}
					go func() {
						for r := range creqs {
							r.Reply(r.Type == "exec", nil)
							if r.Type == "exec" {
								ch.Write([]byte("logged-in\n"))
								ch.SendRequest("exit-status", false, ssh.Marshal(struct{ C uint32 }{0}))
								ch.Close()
							}
						}
					}()
				}
				sc.Close()
			}()
		}
	}()
	dir := filepath.Dir(h.upstream)
	sock := filepath.Join(dir, "filter.sock")
	fl, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer fl.Close()
	srv := h.server()
	go func() {
		for {
			c, err := fl.Accept()
			if err != nil {
				return
			}
			go srv.Serve(c)
		}
	}()
	port := ln.Addr().(*net.TCPAddr).Port
	kh := filepath.Join(dir, "known_hosts")
	os.WriteFile(kh, []byte("[127.0.0.1]:"+strconv.Itoa(port)+" "+string(ssh.MarshalAuthorizedKey(h.hostKey.PublicKey()))), 0o600)
	cmd := exec.Command(sshBin, "-F", "/dev/null", "-o", "UserKnownHostsFile="+kh, "-o", "StrictHostKeyChecking=yes", "-o", "BatchMode=yes",
		"-o", "IdentityAgent="+sock, "-o", "IdentitiesOnly=no", "-o", "ConnectTimeout=5", "-p", strconv.Itoa(port), "git@127.0.0.1", "hi")
	cmd.Env = []string{"HOME=" + dir, "PATH=" + os.Getenv("PATH")}
	done := make(chan struct{})
	var out []byte
	go func() { out, err = cmd.CombinedOutput(); close(done) }()
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		cmd.Process.Kill()
		t.Fatal("ssh hung")
	}
	if v, _ := exec.Command(sshBin, "-V").CombinedOutput(); strings.Contains(string(v), "OpenSSH_7") || strings.Contains(string(v), "OpenSSH_8.") && !strings.Contains(string(v), "OpenSSH_8.9") {
		t.Skipf("%s predates session-bind", strings.TrimSpace(string(v)))
	}
	if err != nil || !strings.Contains(string(out), "logged-in") {
		t.Fatalf("ssh: %v\n%s\nuses: %+v", err, out, h.uses)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.uses) != 1 || h.uses[0].Refused != "" || h.uses[0].Host != "testhost" {
		t.Errorf("uses: %+v", h.uses)
	}
}
