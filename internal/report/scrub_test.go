package report

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func testScrubber() *Scrubber {
	return NewScrubber(Known{
		Home: "/Users/jane.doe", User: []string{"jane.doe", "Jane Doe"},
		Machines: []string{"build-box", "Janes-MacBook-Pro.local", "10.1.2.3"},
		Agents:   []string{"acme-billing", "web", "acme-api@build-box", "acme"},
		Public:   []string{"toolx", "ai.toolx.dev", "models.toolx.com"},
		Folders:  map[string]string{"acme-billing": "/Users/jane.doe/Client Work/acme billing", "web": "~/src/web", "acme-api@build-box": "/srv/acme/api"},
	})
}

func TestText(t *testing.T) {
	s := testScrubber()
	for in, want := range map[string]string{
		// Names.
		"acme-billing is working":                      "agent-1 is working",
		"acme-api@build-box: can't reach build-box":    "agent-3@machine-1: can't reach machine-1",
		"ACME-Billing, acme and acmexyz":               "agent-1, agent-4 and acmexyz",
		"the web page of web":                          "the web page of web",
		"ssh to build-box failed on Janes-MacBook-Pro": "ssh to machine-1 failed on machine-2",
		"the agent runs as jane.doe, and can read":     "the agent runs as [user], and can read",
		"the agent runs as svc-deploy, and can read":   "the agent runs as [user], and can read",
		"by Jane Doe": "by [user]",
		"using janes-imac's Claude login, forwarded":        "using [computer]'s Claude login, forwarded",
		"Rex session agentyard-acme-billing with 3 windows": "Rex session agentyard-agent-1 with 3 windows",
		"t-39 from you: “deploy the secret thing”":          "t-39 from you: “…”",
		"“never closed": "“…”",
		// Folders.
		"in /Users/jane.doe/Client Work/acme billing (block a65cf447)": "in [agent-1 folder] (block a65cf447)",
		"in ~/Client Work/acme billing/cmd/x.go: no":                   "in [agent-1 folder]/cmd/x.go: no",
		"/Users/jane.doe/.agentyard/state/acme-billing/x.json":         "~/.agentyard/state/agent-1/x.json",
		"/Users/jane.doe/Documents/tax.pdf":                            "~/[path]",
		"/Users/bob/x, /home/carol/.ssh/id_rsa":                        "~/[path], ~/[path]",
		`open "/Volumes/My Disk/a b/c": no such file`:                  `open "[path]": no such file`,
		"/opt/homebrew/bin/smolvm":                                     "/opt/homebrew/bin/smolvm",
		"/usr/bin/git: exit status 1":                                  "/usr/bin/git: exit status 1",
		"/srv/acme/api/main.go":                                        "[agent-3@machine-1 folder]/main.go",
		"/mnt/data/secret-project":                                     "[path]",
		`C:\Users\Bob\AppData\Local\Temp\x.log`:                        `~/[path]`,
		`C:\Users\Bob\.agentyard\bin\agentyard.exe`:                    `~\.agentyard\bin\agentyard.exe`,
		`"D:\\work\\acme corp\\x"`:                                     `"[path]"`,
		`C:\Windows\System32\cmd.exe`:                                  `C:\Windows\System32\cmd.exe`,
		"internal/link/link.go:120 and and/or":                         "internal/link/link.go:120 and and/or",
		"GET /v1/messages":                                             "GET /v1/messages",
		// Addresses.
		"Connection reset by 100.64.7.48 port 22":                        "Connection reset by [ip] port 22",
		"dial tcp 10.1.2.3:22 and 127.0.0.1:8080":                        "dial tcp [ip]:22 and 127.0.0.1:8080",
		"dial tcp [fd7a:115c:a1e0::1]:22, [::1]:80":                      "dial tcp [[ip]]:22, [::1]:80",
		"at 13:43:56 on 2026-12-30T13:43:56":                             "at 13:43:56 on 2026-12-30T13:43:56",
		"smolvm 1.46.4, Chromium 156.0.35, go1.27.5":                     "smolvm 1.46.4, Chromium 156.0.35, go1.27.5",
		"mail jane@acme.com or git@git.acme.com:x/y.git":                 "mail [account] or [account]:x/y.git",
		"lookup db.acme.internal: no such host":                          "lookup [host]: no such host",
		"egress to api.anthropic.com, gitlab.acme.com/a/b":               "egress to api.anthropic.com, [host]",
		"opened https://bank.example.com/a?token=1 in its":               "opened [url] in its",
		"http://localhost:3000/a?b=c, http://192.168.4.4:80/a":           "http://localhost:3000, [url]",
		"see https://github.com/guptap504/agentyard/issues/3.":           "see https://github.com/guptap504/agentyard/issues/3.",
		"clone https://github.com/acme-corp/secret":                      "clone https://github.com",
		"github.com/acme-corp/secret@v1.2.3":                             "github.com/[path]",
		"package.json, main.go, app.tsx, x.test.ts, a.in":                "package.json, main.go, app.tsx, x.test.ts, a.in",
		"https://user:hunter2@git.acme.com/x":                            "[url]",
		"ssh: connect to host acmedb port 22: Operation timed out":       "ssh: connect to host [host] port 22: Operation timed out",
		"ssh: Could not resolve hostname acmedb: nodename nor servname":  "ssh: Could not resolve hostname [host]: nodename nor servname",
		"Connection closed by remote host":                               "Connection closed by remote host",
		"can't connect to the daemon":                                    "can't connect to the daemon",
		"ssh to build-box failed: connect to host build-box":             "ssh to machine-1 failed: connect to host machine-1",
		"100.64.7.48@0000000, codex@0.179.0":                             "[account], codex@0.179.0",
		"toolx signs in at ai.toolx.dev, eu.models.toolx.com, toolx.com": "toolx signs in at ai.toolx.dev, eu.models.toolx.com, [host]",
		// Keys.
		"key sk-ant-api03-abcdefghijk":                        "key [key]",
		"Authorization: Basic amFuZTpodW50ZXIy":               "Authorization: [key]",
		`{"password": "hunter two", "n": 3}`:                  `{"password": [key], "n": 3}`,
		"OPENAI_API_KEY=abc DB_PASSWORD=x AWS_SECRET='a b'":   "OPENAI_API_KEY=[key] DB_PASSWORD=[key] AWS_SECRET=[key]",
		"tokens: 1200, token: expired":                        "tokens: 1200, token: expired",
		"bearer abcdefgh12345 and the bearer of":              "bearer [key] and the bearer of",
		"session 3ea44b9b-4fa0-403f-85c7-3d0b22587472":        "session [id]",
		"got aB3dE5fG7hI9jK1lM3nO5pQ7":                        "got [key]",
		"sha 0a7c0a7c0a7c0a7c0a7c0a7c0a7c0a7c0a7c0a7c":        "sha [key]",
		"-----BEGIN RSA PRIVATE KEY-----\nabc\ndef":           "[key]",
		"a-very-long-name-that-is-only-words":                 "a-very-long-name-that-is-only-words",
		"runtime error: index out of range [3] with length 2": "runtime error: index out of range [3] with length 2",
		"":                             "",
		"~ / // \\ : @ . -- \"/\" '~'": "~ / // \\ : @ . -- \"/\" '~'",
		"i/o timeout; read tcp: use of closed network connection":  "i/o timeout; read tcp: use of closed network connection",
		"the harness exited before it was ready (exit status 127)": "the harness exited before it was ready (exit status 127)",
	} {
		if got := s.Text(in); got != want {
			t.Errorf("%q\n got %q\nwant %q", in, got, want)
		}
	}
}

func TestOwn(t *testing.T) {
	s := testScrubber()
	for in, want := range map[string]string{
		"https://news.example.com/a?id=77 crashes acme-billing": "https://news.example.com/a crashes agent-1",
		"I ran ./run.sh in ~/src/web and /mnt/x":                "I ran ./run.sh in [agent-2 folder] and /mnt/x",
		"“quoted” by jane@acme.com with API_KEY=abc":            "“quoted” by [account] with API_KEY=[key]",
		"10.1.2.3 is down, 1. click *Add* 2. wait":              "[ip] is down, 1. click *Add* 2. wait",
	} {
		if got := s.Own(in); got != want {
			t.Errorf("%q\n got %q\nwant %q", in, got, want)
		}
	}
}

// What a text holds comes out of no arrangement of it.
func FuzzText(f *testing.F) {
	for _, x := range []string{" ", "\n", `"`, `\`, "/", ":", "@", "=", "[", "“", "é", "\xff", "a", "https://", "~/", "-"} {
		f.Add(x, x)
	}
	s := testScrubber()
	f.Fuzz(func(t *testing.T, a, b string) {
		for _, secret := range []string{"100.64.7.48", "build-box", "sk-ant-api03-abcdefghijk", "/home/carol/x"} {
			r, _ := utf8.DecodeLastRuneInString(a)
			q, _ := utf8.DecodeRuneInString(b)
			if inName(r) || inName(q) || strings.ContainsRune("_.-]~/\\", r) || strings.ContainsRune("_.-", q) || r == utf8.RuneError || q == utf8.RuneError {
				continue
			}
			if strings.Contains(a+b, secret) {
				continue
			}
			for _, got := range []string{s.Text(a + secret + b), s.Own(a + secret + b)} {
				if strings.Contains(got, secret) || strings.Contains(got, "carol") {
					t.Errorf("%q stays in %q", secret, got)
				}
			}
		}
	})
}
