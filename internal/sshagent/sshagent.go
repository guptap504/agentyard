// Package sshagent gives a sandboxed agent the use of the user's SSH keys
// without the keys: the daemon serves an SSH agent of its own on the
// agent's ssh socket (bridged into the sandbox at GuestSocket), backed by
// the user's own agent (ssh-agent, or Windows' OpenSSH agent), that
//
//   - lists only the keys the user chose for that agent (by fingerprint);
//   - signs only for a connection the client has bound to a server
//     (OpenSSH 8.9's session-bind@openssh.com, which ssh sends the agent
//     on every connection) whose host key is one of the allowed hosts',
//     the bind's own signature checked, and only data for that session;
//   - refuses a bind for agent forwarding (ssh -A on from the sandbox),
//     and adding, removing or locking keys;
//
// and reports each signature, and each refusal, for Activity.
package sshagent

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"maps"
	"net"
	"os"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"

	"github.com/guptap504/agentyard/internal/npipe"
	"github.com/guptap504/agentyard/internal/proc"
)

// GuestSocket is where a sandbox reaches its ssh socket.
const GuestSocket = "/run/agentyard-ssh.sock"

// windowsAgent is Windows' OpenSSH agent's pipe.
const windowsAgent = `\\.\pipe\openssh-ssh-agent`

// ErrNoAgent: this machine has no SSH agent to use.
var ErrNoAgent = errors.New("no SSH agent is running for this account")

// Source is the user's own SSH agent: SSH_AUTH_SOCK, else (macOS)
// launchd's, else (Windows) OpenSSH's pipe.
func Source() string {
	if s := os.Getenv("SSH_AUTH_SOCK"); s != "" {
		return s
	}
	switch runtime.GOOS {
	case "darwin":
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if out, err := proc.CommandContext(ctx, "launchctl", "getenv", "SSH_AUTH_SOCK").Output(); err == nil {
			return strings.TrimSpace(string(out))
		}
	case "windows":
		return windowsAgent
	}
	return ""
}

// Dial connects to the agent at src (a socket path or a named pipe).
func Dial(ctx context.Context, src string) (net.Conn, error) {
	if src == "" {
		return nil, ErrNoAgent
	}
	if p, ok := npipe.Path(src); ok {
		c, err := npipe.Dial(ctx, p)
		if err != nil {
			return nil, fmt.Errorf("%w (%s: %v)", ErrNoAgent, p, err)
		}
		return c, nil
	}
	var d net.Dialer
	c, err := d.DialContext(ctx, "unix", src)
	if err != nil {
		return nil, fmt.Errorf("%w (%v)", ErrNoAgent, err)
	}
	return c, nil
}

// Key is a key the user's agent holds: public parts only.
type Key struct {
	Fingerprint string `json:"fingerprint"` // SHA256:…
	Type        string `json:"type"`        // ssh-ed25519, …
	Comment     string `json:"comment"`
}

// Keys lists the keys the agent at src holds.
func Keys(ctx context.Context, src string) ([]Key, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	c, err := Dial(ctx, src)
	if err != nil {
		return nil, err
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(5 * time.Second))
	ks, err := agent.NewClient(c).List()
	if err != nil {
		return nil, fmt.Errorf("the SSH agent didn't list its keys: %w", err)
	}
	out := []Key{}
	for _, k := range ks {
		out = append(out, Key{Fingerprint: ssh.FingerprintSHA256(k), Type: k.Type(), Comment: k.Comment})
	}
	return out, nil
}

// Policy is what one agent may do with the user's keys.
type Policy struct {
	Keys  []string                   // fingerprints it may use
	Hosts map[string][]ssh.PublicKey // each allowed host's host keys
}

// Use is one signature asked for: Refused says why it wasn't made.
type Use struct {
	Key     string // fingerprint
	Comment string
	Host    string // the allowed host it was for ("" if none)
	Refused string
}

// Server serves an agent's ssh socket.
type Server struct {
	// Source is the user's agent; Policy the agent's, read for each
	// connection (nil: SSH is off for it).
	Source func() string
	Policy func() *Policy
	Log    func(Use)
}

// Serve serves one connection until it closes.
func (s *Server) Serve(c net.Conn) {
	defer c.Close()
	f := &filter{s: s, pol: s.Policy()}
	defer f.close()
	_ = agent.ServeAgent(f, c)
}

var errRefused = errors.New("agentyard: refused")

type filter struct {
	s   *Server
	pol *Policy

	mu      sync.Mutex
	up      agent.ExtendedAgent
	upConn  net.Conn
	session []byte // the bound connection's session id
	host    string // the allowed host it's bound to ("" if another)
	hostKey string // its host key's fingerprint
	fwd     bool   // a bind for forwarding was seen
}

func (f *filter) close() {
	if f.upConn != nil {
		f.upConn.Close()
	}
}

func (f *filter) upstream() (agent.ExtendedAgent, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.up != nil {
		return f.up, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, err := Dial(ctx, f.s.Source())
	if err != nil {
		return nil, err
	}
	f.upConn, f.up = c, agent.NewClient(c).(agent.ExtendedAgent)
	return f.up, nil
}

func (f *filter) allowed(k ssh.PublicKey) bool {
	return f.pol != nil && slices.Contains(f.pol.Keys, ssh.FingerprintSHA256(k))
}

func (f *filter) List() ([]*agent.Key, error) {
	if f.pol == nil || len(f.pol.Keys) == 0 {
		return nil, nil
	}
	up, err := f.upstream()
	if err != nil {
		return nil, err
	}
	ks, err := up.List()
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(ks, func(k *agent.Key) bool { return !f.allowed(k) }), nil
}

func (f *filter) Sign(key ssh.PublicKey, data []byte) (*ssh.Signature, error) {
	return f.SignWithFlags(key, data, 0)
}

func (f *filter) SignWithFlags(key ssh.PublicKey, data []byte, flags agent.SignatureFlags) (*ssh.Signature, error) {
	u := Use{Key: ssh.FingerprintSHA256(key)}
	up, upErr := f.upstream()
	if upErr == nil {
		if ks, err := up.List(); err == nil { // a sign request has the key, not its name
			for _, k := range ks {
				if ssh.FingerprintSHA256(k) == u.Key {
					u.Comment = k.Comment
				}
			}
		}
	}
	f.mu.Lock()
	session, host, hostKey, fwd := f.session, f.host, f.hostKey, f.fwd
	f.mu.Unlock()
	u.Host = host
	switch {
	case !f.allowed(key):
		u.Refused = "that key isn't one this agent may use"
	case fwd:
		u.Refused = "the connection forwards the agent further (ssh -A), which isn't allowed"
	case session == nil:
		u.Refused = "it wasn't an ssh login to a server: only those are signed (and only by OpenSSH 8.9 or later, which says which server)"
	case host == "":
		u.Refused = "the server (host key " + hostKey + ") isn't one of this agent's SSH hosts"
	case !sessionData(data, session):
		u.Refused = "what it asked to sign isn't a login to that server"
	}
	if u.Refused != "" {
		f.log(u)
		return nil, errRefused
	}
	if upErr != nil {
		u.Refused = upErr.Error()
		f.log(u)
		return nil, upErr
	}
	sig, err := up.SignWithFlags(key, data, flags)
	if err != nil {
		u.Refused = "the SSH agent didn't sign: " + err.Error()
	}
	f.log(u)
	return sig, err
}

func (f *filter) log(u Use) {
	if f.s.Log != nil {
		f.s.Log(u)
	}
}

// sessionData reports whether data is an SSH user-auth request for the
// bound session: it starts with the session id, as an SSH string.
func sessionData(data, session []byte) bool {
	var p struct {
		Session []byte
		Rest    []byte `ssh:"rest"`
	}
	return ssh.Unmarshal(data, &p) == nil && bytes.Equal(p.Session, session)
}

func (f *filter) Extension(typ string, contents []byte) ([]byte, error) {
	if typ != "session-bind@openssh.com" {
		return nil, agent.ErrExtensionUnsupported
	}
	var m struct {
		HostKey, Session, Sig []byte
		Forwarding            bool
	}
	if err := ssh.Unmarshal(contents, &m); err != nil {
		return nil, err
	}
	hk, err := ssh.ParsePublicKey(m.HostKey)
	if err != nil {
		return nil, err
	}
	sig := new(ssh.Signature)
	if err := ssh.Unmarshal(m.Sig, sig); err != nil {
		return nil, err
	}
	if err := hk.Verify(m.Session, sig); err != nil {
		return nil, errors.New("agentyard: the server's signature on the session doesn't check out")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if m.Forwarding {
		f.fwd = true
	}
	f.session, f.hostKey, f.host = m.Session, ssh.FingerprintSHA256(hk), ""
	if f.pol != nil {
		for _, h := range slices.Sorted(maps.Keys(f.pol.Hosts)) {
			if slices.ContainsFunc(f.pol.Hosts[h], func(k ssh.PublicKey) bool { return bytes.Equal(k.Marshal(), hk.Marshal()) }) {
				f.host = h
				break
			}
		}
	}
	return nil, nil
}

func (f *filter) Add(agent.AddedKey) error       { return errRefused }
func (f *filter) Remove(ssh.PublicKey) error     { return errRefused }
func (f *filter) RemoveAll() error               { return errRefused }
func (f *filter) Lock([]byte) error              { return errRefused }
func (f *filter) Unlock([]byte) error            { return errRefused }
func (f *filter) Signers() ([]ssh.Signer, error) { return nil, errRefused }
