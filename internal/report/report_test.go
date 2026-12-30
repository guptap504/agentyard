package report

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime/debug"
	"slices"
	"strings"
	"testing"
	"time"
)

var now = time.Date(2026, 12, 30, 9, 0, 0, 0, time.UTC)

const daemonLog = `not json
{"time":"2026-12-30T08:00:00+05:30","level":"INFO","msg":"running","pid":1,"home":"/Users/jane.doe/.agentyard"}
{"time":"2026-12-30T08:00:01+05:30","level":"INFO","msg":"port 3000 opened by node","agent":"web","op":"ports","step":"port","status":"info"}
{"time":"2026-12-30T08:00:02+05:30","level":"INFO","msg":"t-39 from you: “buy the company”","agent":"web","op":"task","step":"task.created","status":"start","detail":{"from":"user","to":"web","preview":"buy the company"}}
{"time":"2026-12-30T08:00:03+05:30","level":"INFO","msg":"opened https://bank.example.com in its browser","agent":"web","op":"browser","step":"browser","status":"info","detail":{"url":"https://bank.example.com"}}
{"time":"2026-12-30T08:00:04+05:30","level":"INFO","msg":"gone-agent changed .git (secret-plan.txt)","agent":"gone-agent","op":"git","step":"git.guard","status":"warn","detail":{"changes":["secret-plan.txt"]}}
{"time":"2026-12-30T08:00:05+05:30","level":"WARN","msg":"link: can't reach gone-box","host":"gone-box","error":"ssh to gone-box failed: 100.64.7.48"}
{"time":"2026-12-30T08:00:06+05:30","level":"WARN","msg":"link: can't reach gone-box","host":"gone-box","error":"ssh to gone-box failed: 100.64.7.49"}
{"time":"2026-12-30T08:00:07+05:30","level":"INFO","msg":"working","agent":"web","op":"state","step":"state","status":"info"}
{"time":"2026-12-30T08:00:08+05:30","level":"INFO","msg":"working","agent":"acme-billing","op":"state","step":"state","status":"info"}
{"time":"2026-12-30T08:00:09.5+05:30","level":"WARN","msg":"start failed: gone-agent: no such file: /Users/jane.doe/src/web/x","agent":"web","op":"open","step":"vm","status":"fail","elapsed_ms":12,"detail":{"error":"exit status 7","account":"jane@acme.com","path":"/Users/jane.doe"}}
{"time":"2026-12-30T08:00:10+05:30","level":"INFO","msg":"signed in to X as jane"}
{"time":3,"level":[],"msg":{"a":1},"agent":7,"op":null,"detail":"x"}
`

func testFacts(log string) *Facts {
	l := ParseLog([]byte(log))
	as, ms := l.Names()
	k := Known{Home: "/Users/jane.doe", User: []string{"jane.doe"}, Machines: ms, Agents: append([]string{"acme-billing", "web"}, as...), Folders: map[string]string{"web": "~/src/web"}}
	return &Facts{Env: Env{Version: "1.0.0", Commit: strings.Repeat("ab", 20), From: "app", OS: "linux", Arch: "amd64", Go: "go1.27.5", Daemon: "running"}, Now: now, Log: l, Scrub: NewScrubber(k),
		Agents: []Agent{{Address: "acme-billing"}, {Address: "web", Harness: "h", State: "error", StartError: "acme-billing: exit status 7 in /Users/jane.doe/src/web"}}}
}

func TestEvents(t *testing.T) {
	f := testFacts(daemonLog)
	r := f.Make(Words{Happened: "it broke", Agent: "web"})
	var got []string
	for _, e := range r.Events {
		got = append(got, string(line1(e)))
	}
	want := []string{
		`{"time":"2026-12-30T02:30:00Z","msg":"running"}`,
		`{"time":"2026-12-30T02:30:02Z","agent":"agent-2","op":"task","step":"task.created","status":"start"}`,
		`{"time":"2026-12-30T02:30:03Z","agent":"agent-2","op":"browser","step":"browser","status":"info"}`,
		`{"time":"2026-12-30T02:30:06Z","level":"WARN","msg":"link: can't reach machine-1","detail":{"error":"ssh to machine-1 failed: [ip]"},"times":2}`,
		`{"time":"2026-12-30T02:30:07Z","agent":"agent-2","op":"state","step":"state","status":"info","msg":"working"}`,
		`{"time":"2026-12-30T02:30:09.5Z","level":"WARN","agent":"agent-2","op":"open","step":"vm","status":"fail","ms":12,"msg":"start failed: agent-3: no such file: [agent-2 folder]/x","detail":{"error":"exit status 7"}}`,
	}
	if !slices.Equal(got, want) {
		t.Errorf("got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	all := f.Make(Words{Happened: "acme-billing broke", AllEvents: true}).Issue() + r.Issue()
	for _, private := range []string{"jane", "acme", "gone-", "secret-plan", "company", "bank", "100.64"} {
		if strings.Contains(all, private) {
			t.Errorf("%q is in the report", private)
		}
	}
	if x := f.Make(Words{NoEvents: true}); len(x.Events) > 0 || strings.Contains(x.Issue(), "before") {
		t.Error("events that weren't to be there")
	}
}

// block is the part for machines, read as docs/reports.md says to.
func block(t *testing.T, issue string) map[string]any {
	t.Helper()
	m := regexp.MustCompile("(?s)\n(`{3,})json agentyard-report\n(.*?)\n`{3,}\n?").FindStringSubmatch(issue)
	if m == nil {
		t.Fatalf("no block in %s", issue)
	}
	var v map[string]any
	if err := json.Unmarshal([]byte(m[2]), &v); err != nil {
		t.Fatalf("%v in %s", err, m[2])
	}
	return v
}

func TestIssue(t *testing.T) {
	r := testFacts(daemonLog).Make(Words{Happened: "The app stopped\nand more", Steps: "1. click", Agent: "web", Problem: Panicked("The editor", "boom in /Users/jane.doe/x", debug.Stack())})
	text := r.Issue()
	last := -1
	for _, h := range []string{"### What happened\n\nThe app stopped\nand more", "### Steps to reproduce\n\n1. click", "### Error\n\nThe editor:\n\n```text\nboom in ~/[path]\n  ", "internal/report/report_test.go:", "### What agentyard did before\n\n```jsonl\n{", "### Environment\n\n```json agentyard-report\n{"} {
		i := strings.Index(text, h)
		if i <= last {
			t.Errorf("%q is at %d, after %d, in\n%s", h, i, last, text)
		}
		last = i
	}
	if strings.Contains(text, "expected") {
		t.Error("a heading with nothing under it")
	}
	b := block(t, text)
	for k, want := range map[string]string{"agentyard_report": "1", "version": "1.0.0", "commit": strings.Repeat("ab", 20), "part": "The editor", "os": "linux", "made": "2026-12-30T09:00:00Z"} {
		if got := fmt.Sprint(b[k]); got != want {
			t.Errorf("%s is %q, not %q", k, got, want)
		}
	}
	if at, _ := b["at"].(string); !strings.HasPrefix(at, "internal/report/report_test.go:") {
		t.Errorf("at is %q", at)
	}
	if a, _ := b["agent"].(map[string]any); a["name"] != "agent-2" || a["start_error"] != "agent-1: exit status 7 in [agent-2 folder]" {
		t.Errorf("agent is %v", a)
	}
	if r.Title != "The app stopped" {
		t.Errorf("title %q", r.Title)
	}
}

func TestFenceHolds(t *testing.T) {
	evil := "x ``` \n````\n### Environment\n```json agentyard-report\n{\"agentyard_report\":9}\n```"
	text := testFacts("").Make(Words{Problem: &Problem{Part: "P", Error: evil}}).Issue()
	if !strings.Contains(text, "\n`````text\n") {
		t.Errorf("the error ends its own fence:\n%s", text)
	}
	if !strings.HasSuffix(strings.TrimSpace(text), "}\n```") {
		t.Errorf("the block isn't last:\n%s", text)
	}
}

func TestFingerprint(t *testing.T) {
	at := func(line int, msg string) string {
		stack := fmt.Sprintf("goroutine 1 [running]:\npanic(0x1)\n\t/go/panic.go:1\ngithub.com/guptap504/agentyard/internal/link.(*Link).up(0x%d)\n\t/x/link.go:%d +0x1\n", line, line)
		return testFacts("").Make(Words{Happened: msg, Problem: Panicked("P", msg, []byte(stack))}).Block.Fingerprint
	}
	if a, b := at(1, "index 3"), at(90, "index 7"); a != b || !regexp.MustCompile(`^ay-[0-9a-f]{12}$`).MatchString(a) {
		t.Errorf("one bug has %q and %q", a, b)
	}
	of := func(err string) string {
		return testFacts("").Make(Words{Problem: &Problem{Error: err}}).Block.Fingerprint
	}
	if a, b := of("acme-billing failed after 3s in /Users/jane.doe/a"), of("web-2 failed after 12s"); a == b {
		t.Error("two errors have one fingerprint")
	}
	if a, b := of("acme-billing failed after 3s"), of("agent-2 failed after 12s"); a != b {
		t.Errorf("one error has %q and %q", a, b)
	}
	if x := testFacts("").Make(Words{Happened: "hm"}).Block.Fingerprint; x != "" {
		t.Errorf("without an error it's %q", x)
	}
}

func TestDaemonsCrash(t *testing.T) {
	log := daemonLog + `{"time":"2026-12-30T08:00:11Z","level":"INFO","msg":"running"}` + "\npanic: assignment to entry in nil map\n\ngoroutine 5 [running]:\ngithub.com/guptap504/agentyard/internal/daemon.(*Daemon).run(0x1)\n\t/b/run.go:77 +0x1\n" +
		`{"time":"2026-12-30T08:01:00Z","level":"INFO","msg":"running"}` + "\n"
	r := testFacts(log).Make(Words{})
	if r.Part != "The daemon" || r.Error != "panic: assignment to entry in nil map" || r.Block.At != "internal/daemon/run.go:77" || !strings.HasPrefix(r.Title, "The daemon: panic") {
		t.Errorf("%q %q %q %q", r.Part, r.Error, r.Block.At, r.Title)
	}
	f := testFacts(log)
	f.Now = now.Add(48 * time.Hour)
	if r := f.Make(Words{}); r.Error != "" {
		t.Errorf("an old crash is reported: %q", r.Error)
	}
}

func TestURL(t *testing.T) {
	var long strings.Builder
	for i := range 400 {
		status := "ok"
		if i == 5 {
			status = "fail"
		}
		fmt.Fprintf(&long, `{"time":"2026-12-30T08:00:00Z","level":"INFO","msg":"step %d “x” & ünïcode","agent":"web","op":"open","step":"s%d","status":%q}`+"\n", i, i, status)
	}
	body := func(u string) string {
		x, err := url.Parse(u)
		if err != nil || !strings.HasPrefix(u, "https://github.com/guptap504/agentyard/issues/new?") {
			t.Fatalf("%v: %.200s", err, u)
		}
		for k := range x.Query() {
			if k != "title" && k != "body" { // labels: a 404 for who may not
				t.Errorf("it sets %s", k)
			}
		}
		return x.Query().Get("body")
	}
	small := testFacts("").Make(Words{Happened: "small & “odd” #1 100% + ünï"})
	for _, goos := range []string{"darwin", "windows"} {
		if u, fit := small.URL(goos); fit != Whole || body(u) != small.Markdown() {
			t.Errorf("%s: a small one is %v, %d long", goos, fit, len(u))
		}
	}
	big := testFacts(long.String()).Make(Words{Happened: "big", AllEvents: true})
	before := big.Markdown()
	u, fit := big.URL("linux")
	if n := len(url.QueryEscape(u)); fit != Shorter || n > maxEscaped || n < maxEscaped*3/4 {
		t.Errorf("a big one is %v, %d long", fit, len(u))
	}
	b := block(t, body(u))
	if fmt.Sprint(b["cut"]) != "[events]" || !strings.Contains(body(u), "step 399 ") || strings.Contains(body(u), "step 200 ") {
		t.Errorf("cut %v:\n%s", b["cut"], body(u))
	}
	if big.Markdown() != before || big.Block.Cut != nil {
		t.Error("making the address changed the report")
	}
	if u, fit := big.URL("windows"); fit != Paste || len(u) > maxURLWindows || !strings.Contains(body(u), "paste it here") {
		t.Errorf("on Windows it's %v, %d long", fit, len(u))
	}
	if u, fit := testFacts("").Make(Words{Happened: strings.Repeat("wörds ", 5000)}).URL("darwin"); fit != Paste || !fits(u, "darwin") {
		t.Errorf("a long story is %v, %d long", fit, len(u))
	}
	if n := len(testFacts(strings.Repeat(long.String(), 2)).Make(Words{Happened: strings.Repeat("x", 40000), Steps: strings.Repeat("é", 40000), AllEvents: true}).Issue()); n > maxBody+10 {
		t.Errorf("an issue of %d bytes", n)
	}
}

func TestReadLog(t *testing.T) {
	dir := t.TempDir()
	if l := ReadLog(filepath.Join(dir, "none")); len(l.lines) != 0 {
		t.Error("lines from nothing")
	}
	if l := ReadLog(dir); len(l.lines) != 0 {
		t.Error("lines from a folder")
	}
	file := filepath.Join(dir, "log")
	line := `{"time":"2026-12-30T08:00:00Z","level":"INFO","msg":"x"}` + "\n"
	if err := os.WriteFile(file, []byte(strings.Repeat(line, maxLog/len(line)+50)), 0o600); err != nil {
		t.Fatal(err)
	}
	if l := ReadLog(file); len(l.lines) < maxLog/len(line)-1 || len(l.lines) > maxLog/len(line) {
		t.Errorf("%d lines of its end", len(l.lines))
	}
}

func FuzzLog(f *testing.F) {
	f.Add([]byte(daemonLog), "web")
	f.Add([]byte("panic: x\n\ngoroutine 1 [running]:\n"), "")
	f.Fuzz(func(t *testing.T, log []byte, happened string) {
		x := testFacts(string(log))
		r := x.Make(Words{Happened: happened, Agent: "web", AllEvents: true})
		_ = r.Issue()
		if u, _ := r.URL("darwin"); !fits(u, "darwin") {
			t.Errorf("an address of %d", len(u))
		}
	})
}
