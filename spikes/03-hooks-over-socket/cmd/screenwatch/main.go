// screenwatch polls `rex capture` for one block and logs every change of the
// visible screen with a host timestamp and a coarse classification, so hook
// arrival times (hostd) can be compared with when the screen changed.
//
//	screenwatch -s <session> [-b <block>] [-every 50ms] [-log screen.jsonl]
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"
)

var classes = []struct {
	name string
	re   *regexp.Regexp
}{
	{"permission-dialog", regexp.MustCompile(`(?i)Do you want to (proceed|make this edit|create|allow)|Yes, and don't ask again`)},
	{"question-dialog", regexp.MustCompile(`(?i)Enter to select|Tab/Arrow keys to navigate|to navigate · Esc to cancel`)},
	{"error", regexp.MustCompile(`(?i)API Error|Unable to connect|ECONNREFUSED|Connection error|Retrying in`)},
	{"working", regexp.MustCompile(`(?i)esc to interrupt|\(\d+s ·|tokens\)`)},
	{"interrupted", regexp.MustCompile(`(?i)Interrupted by user|Interrupted ·`)},
	{"exited", regexp.MustCompile(`(?i)Resume this session with|^\$ $|machine .* (stopped|not running)`)},
}

func classify(screen string) string {
	// Only the bottom of the screen is the live UI.
	lines := strings.Split(strings.TrimRight(screen, "\n"), "\n")
	if len(lines) > 30 {
		lines = lines[len(lines)-30:]
	}
	tail := strings.Join(lines, "\n")
	var hit []string
	for _, c := range classes {
		if c.re.MatchString(tail) {
			hit = append(hit, c.name)
		}
	}
	if len(hit) == 0 {
		return "idle?"
	}
	return strings.Join(hit, "+")
}

func main() {
	sess := flag.String("s", "", "rex session")
	block := flag.String("b", "", "rex block")
	every := flag.Duration("every", 50*time.Millisecond, "poll interval")
	logPath := flag.String("log", "", "JSONL log of every screen change")
	rows := flag.Int("rows", 60, "how many bottom screen lines to keep per record")
	flag.Parse()
	var enc *json.Encoder
	if *logPath != "" {
		f, err := os.OpenFile(*logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		enc = json.NewEncoder(f)
	}
	args := []string{"capture", "--trim"}
	if *sess != "" {
		args = append(args, "-s", *sess)
	}
	if *block != "" {
		args = append(args, "-b", *block)
	}
	prev, prevCls := "", ""
	for {
		t0 := time.Now()
		out, err := exec.Command("rex", args...).Output()
		t1 := time.Now()
		if err == nil {
			scr := string(out)
			lines := strings.Split(strings.TrimRight(scr, "\n"), "\n")
			if len(lines) > *rows {
				lines = lines[len(lines)-*rows:]
			}
			scr = strings.Join(lines, "\n")
			if scr != prev {
				cls := classify(scr)
				// the capture happened somewhere in [t0,t1]; record the midpoint and the error bar
				mid := t0.Add(t1.Sub(t0) / 2)
				if enc != nil {
					enc.Encode(map[string]any{"t": mid.Format(time.RFC3339Nano), "capture_ms": float64(t1.Sub(t0).Microseconds()) / 1e3, "cls": cls, "screen": scr})
				}
				if cls != prevCls {
					fmt.Printf("%s  screen %-28s (capture %.0fms)\n", mid.Format("15:04:05.000000"), cls, float64(t1.Sub(t0).Microseconds())/1e3)
				}
				prev, prevCls = scr, cls
			}
		}
		time.Sleep(*every)
	}
}
