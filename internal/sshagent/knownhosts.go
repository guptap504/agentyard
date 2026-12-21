package sshagent

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha1"
	"encoding/base64"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"golang.org/x/crypto/ssh"
)

// builtin are host keys agentyard knows without asking: GitHub's, as
// GitHub publishes them (docs: "GitHub's SSH key fingerprints").
var builtin = map[string][]string{
	"github.com": {
		"ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOMqqnkVzrm0SdG6UOoqKLsabgH5C9okWi0dh2l9GKJl",
		"ecdsa-sha2-nistp256 AAAAE2VjZHNhLXNoYTItbmlzdHAyNTYAAAAIbmlzdHAyNTYAAABBBEmKSENjQEezOmxkZMy7opKgwFB9nkt5YRrYMjNuG5N87uRgg6CLrbo5wAdT/y6v0mKV0U2w0WZ2YB/++Tpockg=",
		"ssh-rsa AAAAB3NzaC1yc2EAAAADAQABAAABgQCj7ndNxQowgcQnjshcLrqPEiiphnt+VTTvDP6mHBL9j1aNUkY4Ue1gvwnGLVlOhGeYrnZaMgRK6+PKCUXaDbC7qtbW8gIkhL7aGCsOr/C56SJMy/BCZfxd1nWzAOxSDPgVsmerOBYfNqltV9/hWCqBywINIR+5dIg6JTJ72pcEpEjcYgXkE2YEFXV1JHnsKgbLWNlhScqb2UmyRkQyytRLtL+38TGxkxCflmO+5Z8CSSNY7GidjMIZ7Q4zMjA2n1nGrlTDkzwDCsw+wqFPGQA179cnfGWOWRVruj16z6XyvxvjJwbz0wQZ75XK5tKSb7FNyeIEs4TT4jk+S4dhPeAUC5y+bDYirYgM4GC7uEnztnZyaVWQ7B381AK4Qdrwt51ZqExKbQpTUNn+EjqoTwvqNj4kqx5QUCI0ThS/YkOxJCXmPUWZbhjpCg56i+2aB6CmK2JGhn57K5mj0MNdBXA4/WnwH6XoPWJzK5Nyu2zB3nAZp+S5hpQs+p1vN1/wsjk=",
	},
}

// KnownHostsFiles are where this account's SSH keeps host keys: its own
// known_hosts, then the machine's.
func KnownHostsFiles(home string) []string {
	files := []string{filepath.Join(home, ".ssh", "known_hosts")}
	if runtime.GOOS == "windows" {
		if pd := os.Getenv("ProgramData"); pd != "" {
			files = append(files, filepath.Join(pd, "ssh", "ssh_known_hosts"))
		}
	} else {
		files = append(files, "/etc/ssh/ssh_known_hosts")
	}
	return files
}

// HostKeys are each host's keys: GitHub's built in, and what files list
// for it on port 22 (hashed names too; @revoked keys are dropped, and
// @cert-authority lines and patterns aren't used). A host with none is
// left out.
func HostKeys(hosts []string, files []string) map[string][]ssh.PublicKey {
	out := map[string][]ssh.PublicKey{}
	add := func(h string, k ssh.PublicKey) {
		if !slices.ContainsFunc(out[h], func(x ssh.PublicKey) bool { return bytes.Equal(x.Marshal(), k.Marshal()) }) {
			out[h] = append(out[h], k)
		}
	}
	for _, h := range hosts {
		for _, line := range builtin[h] {
			if k, _, _, _, err := ssh.ParseAuthorizedKey([]byte(line)); err == nil {
				add(h, k)
			}
		}
	}
	var revoked []ssh.PublicKey
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		for rest := data; len(rest) > 0; {
			var marker string
			var names []string
			var k ssh.PublicKey
			marker, names, k, _, rest, err = ssh.ParseKnownHosts(rest)
			if err != nil {
				break
			}
			switch marker {
			case "revoked":
				revoked = append(revoked, k)
				continue
			case "cert-authority":
				continue
			}
			for _, h := range hosts {
				if slices.ContainsFunc(names, func(n string) bool { return nameMatches(n, h) }) {
					add(h, k)
				}
			}
		}
	}
	for h, ks := range out {
		ks = slices.DeleteFunc(ks, func(k ssh.PublicKey) bool {
			return slices.ContainsFunc(revoked, func(r ssh.PublicKey) bool { return bytes.Equal(r.Marshal(), k.Marshal()) })
		})
		if len(ks) == 0 {
			delete(out, h)
		} else {
			out[h] = ks
		}
	}
	return out
}

// nameMatches reports whether a known_hosts name (plain, [host]:22, or
// hashed |1|salt|hash) is host on port 22.
func nameMatches(name, host string) bool {
	host = strings.ToLower(host)
	if salt, sum, ok := strings.Cut(strings.TrimPrefix(name, "|1|"), "|"); ok && strings.HasPrefix(name, "|1|") {
		s, err1 := base64.StdEncoding.DecodeString(salt)
		want, err2 := base64.StdEncoding.DecodeString(sum)
		if err1 != nil || err2 != nil {
			return false
		}
		m := hmac.New(sha1.New, s)
		m.Write([]byte(host))
		return hmac.Equal(m.Sum(nil), want)
	}
	name = strings.ToLower(name)
	return name == host || name == "["+host+"]:22"
}

// KnownHostsText is a known_hosts file with keys for its hosts.
func KnownHostsText(keys map[string][]ssh.PublicKey) string {
	var b strings.Builder
	for _, h := range slices.Sorted(maps.Keys(keys)) {
		for _, k := range keys[h] {
			b.WriteString(h + " " + strings.TrimSpace(string(ssh.MarshalAuthorizedKey(k))) + "\n")
		}
	}
	return b.String()
}

// Status is what the setup forms show about this account's SSH: its
// agent and the keys in it, and whether each host asked about has a
// known host key.
type Status struct {
	Agent string          `json:"agent"` // where its SSH agent is; "" for none
	Error string          `json:"error,omitempty"`
	Keys  []Key           `json:"keys"`
	Known map[string]bool `json:"known"`
}

// Check reads the agent at src and the host keys files have for hosts.
func Check(ctx context.Context, src string, hosts, files []string) Status {
	st := Status{Agent: src, Keys: []Key{}, Known: map[string]bool{}}
	ks, err := Keys(ctx, src)
	if err != nil {
		st.Error = err.Error()
	} else {
		st.Keys = ks
	}
	known := HostKeys(hosts, files)
	for _, h := range hosts {
		st.Known[h] = len(known[h]) > 0
	}
	return st
}
