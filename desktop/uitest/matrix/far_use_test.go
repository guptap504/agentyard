package matrix

import (
	"bufio"
	"cmp"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/guptap504/agentyard/internal/config"
)

// What agentyard uses on the other machine: this test, built for it, runs
// there under the name farUse and writes the sampler's lines to its output.

const farUse = "matrix-use"

// useThere is that program: args are the home there and the agentyard folder
// in it, then an agent whose
// programs Rex knows are to be listed by PID; else it samples, and ends with
// its input.
func useThere(args []string) int {
	if len(args) < 2 || confined(args[0]) != "" || filepath.Base(args[1]) != args[1] {
		return 2
	}
	home, ay := args[0], args[0]+"/"+args[1]
	w := &world{dir: home, bin: ay + "/bin/agentyard", dirs: map[string]string{"h": home, "m": ay, "v": cmp.Or(config.SpaceVMs(ay), home+"/.smolvm"), "a": home + "/.tmp"}}
	if len(args) > 2 {
		for pid := range w.inRex(args[2]) {
			fmt.Println(pid)
		}
		return 0
	}
	go func() {
		_, _ = io.Copy(io.Discard, os.Stdin)
		os.Exit(0)
	}()
	s := &sampler{w: w, out: os.Stdout, began: time.Now()}
	for i := 0; ; i++ {
		s.once(i%15 == 0)
		fmt.Printf("0,machine,available,,%d,,,,\n", available()<<10)
		if mem, peak := sliceMemory(); mem > 0 {
			fmt.Printf("0,machine,slice (with file cache),,%d,%d,,,\n", mem>>10, peak>>10)
		}
		time.Sleep(2 * time.Second)
	}
}

// measured samples the far side until the test ends, to
// AGENTYARD_MATRIX_RES/<test>.far.csv. It needs this test built for that
// machine, linux-<arch>/matrix.test beside agentyard.
func (f *far) measured() error {
	w := f.w
	if w.s == nil || f.set.SSH == "" {
		return nil
	}
	uname, err := f.run("uname -sm", "")
	if err != nil {
		return err
	}
	arch := map[string]string{"Linux x86_64": "linux-amd64", "Linux aarch64": "linux-arm64"}[strings.TrimSpace(uname)]
	b, err := os.ReadFile(filepath.Join(filepath.Dir(w.bin), arch, "matrix.test"))
	if err != nil {
		return fmt.Errorf("what's used there can't be measured: %w", err)
	}
	at := f.in("b", farUse)
	if err := f.put(at, string(b)); err != nil {
		return err
	}
	out, err := os.Create(filepath.Join(os.Getenv("AGENTYARD_MATRIX_RES"), w.t.Name()+".far.csv"))
	if err != nil {
		return err
	}
	fmt.Fprintln(out, sampleHead)
	c := w.command(w.in("b", exe("ssh")), "-T", "-o", "BatchMode=yes", "--", "far", "chmod 700 "+quote(at)+" && exec "+quote(at)+" "+quote(f.set.Dir)+" "+f.home)
	c.Env = append(c.Env, cutFile+"=no")
	in, err := c.StdinPipe()
	if err != nil {
		return err
	}
	from, err := c.StdoutPipe()
	if err != nil {
		return err
	}
	if err := c.Start(); err != nil {
		return err
	}
	w.s.mu.Lock()
	w.s.there = out
	w.s.mu.Unlock()
	done := make(chan struct{})
	go func() {
		defer close(done)
		for sc := bufio.NewScanner(from); sc.Scan(); {
			if _, rest, ok := strings.Cut(sc.Text(), ","); ok {
				w.s.mu.Lock()
				fmt.Fprintf(out, "%.1f,%s\n", time.Since(w.s.began).Seconds(), rest) // this computer's clock, as the marks
				w.s.mu.Unlock()
			}
		}
	}()
	f.quiet = func() {
		_ = in.Close()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			_ = c.Process.Kill()
		}
		_ = c.Wait()
		w.s.mu.Lock()
		w.s.there = nil
		w.s.mu.Unlock()
		out.Close()
		f.quiet = nil
	}
	return nil
}

// sliceMemory is what the test's slice has now and had at most, in bytes.
func sliceMemory() (now, peak int64) {
	b, _ := os.ReadFile("/proc/self/cgroup")
	_, at, _ := strings.Cut(strings.TrimSpace(string(b)), "::")
	dir, _, ok := strings.Cut(at, slice)
	if !ok {
		return 0, 0
	}
	read := func(name string) (n int64) {
		b, _ := os.ReadFile(filepath.Join("/sys/fs/cgroup", dir, slice, name))
		_, _ = fmt.Sscan(string(b), &n)
		return n
	}
	return read("memory.current"), read("memory.peak")
}

// available is the machine's MemAvailable in MB, -1 if it doesn't say.
func available() int {
	b, _ := os.ReadFile("/proc/meminfo")
	for l := range strings.Lines(string(b)) {
		var n int
		if _, err := fmt.Sscanf(l, "MemAvailable: %d kB", &n); err == nil {
			return n >> 10
		}
	}
	return -1
}
