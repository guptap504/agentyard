package ports

import (
	"bufio"
	"bytes"
	"encoding/hex"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"github.com/guptap504/agentyard/internal/driver"
)

// procRoot is /proc (tests point it at a copy).
var procRoot = "/proc"

// interpreters run a script named by their first argument: the script
// names the process (vite, not node), as Rex does.
var interpreters = []string{"node", "nodejs", "bun", "deno", "python", "python3", "ruby", "perl", "php"}

// socket is one listening socket from /proc/net.
type socket struct {
	port  int
	addr  string
	inode string
}

func scan(root string, skip int) ([]driver.ListenPort, error) {
	if runtime.GOOS != "linux" && root == "/proc" {
		return nil, ErrUnsupported
	}
	var ls []socket
	for _, f := range []string{"tcp", "tcp6"} {
		b, err := os.ReadFile(filepath.Join(root, "net", f))
		if err != nil {
			if f == "tcp6" {
				continue // no IPv6
			}
			return nil, err
		}
		ls = append(ls, parseNet(b, f == "tcp6")...)
	}
	owner := owners(root, ls)
	out := []driver.ListenPort{}
	for _, l := range ls {
		pid := owner[l.inode]
		if skip != 0 && pid == skip {
			continue
		}
		p := driver.ListenPort{Port: l.port, Address: l.addr, PID: pid}
		if pid != 0 {
			p.Process = label(root, pid)
		}
		if !slices.Contains(out, p) {
			out = append(out, p)
		}
	}
	slices.SortFunc(out, func(a, b driver.ListenPort) int {
		if a.Port != b.Port {
			return a.Port - b.Port
		}
		return strings.Compare(a.Address, b.Address)
	})
	return out, nil
}

// parseNet reads /proc/net/tcp or tcp6: the sockets in state 0A
// (LISTEN), with their local address and inode.
func parseNet(b []byte, six bool) []socket {
	var out []socket
	sc := bufio.NewScanner(bytes.NewReader(b))
	sc.Scan() // the header
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) < 10 || f[3] != "0A" {
			continue
		}
		host, port, ok := strings.Cut(f[1], ":")
		if !ok {
			continue
		}
		pn, err := strconv.ParseUint(port, 16, 16)
		if err != nil || pn == 0 {
			continue
		}
		ip := procIP(host, six)
		if ip == nil {
			continue
		}
		a := ip.String()
		if v4 := ip.To4(); v4 != nil && six {
			a = v4.String() // an IPv4 address mapped into IPv6, as Rex gives it
		}
		out = append(out, socket{port: int(pn), addr: a, inode: f[9]})
	}
	return out
}

// procIP decodes /proc/net's address: 32-bit words in host order (little
// endian on every CPU agentyard runs on).
func procIP(h string, six bool) net.IP {
	b, err := hex.DecodeString(h)
	if err != nil || (len(b) != 4 && len(b) != 16) || (six != (len(b) == 16)) {
		return nil
	}
	ip := make(net.IP, len(b))
	for i := 0; i < len(b); i += 4 {
		ip[i], ip[i+1], ip[i+2], ip[i+3] = b[i+3], b[i+2], b[i+1], b[i]
	}
	return ip
}

// owners maps each socket inode to the first process (lowest pid) whose
// descriptors hold it. A process whose fds can't be read is skipped.
func owners(root string, ls []socket) map[string]int {
	want := map[string]bool{}
	for _, l := range ls {
		want["socket:["+l.inode+"]"] = true
	}
	out := map[string]int{}
	if len(want) == 0 {
		return out
	}
	ents, err := os.ReadDir(root)
	if err != nil {
		return out
	}
	var pids []int
	for _, e := range ents {
		if pid, err := strconv.Atoi(e.Name()); err == nil && pid > 0 {
			pids = append(pids, pid)
		}
	}
	slices.Sort(pids)
	for _, pid := range pids {
		dir := filepath.Join(root, strconv.Itoa(pid), "fd")
		fds, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, fd := range fds {
			t, err := os.Readlink(filepath.Join(dir, fd.Name()))
			if err != nil || !want[t] {
				continue
			}
			ino := strings.TrimSuffix(strings.TrimPrefix(t, "socket:["), "]")
			if _, ok := out[ino]; !ok {
				out[ino] = pid
			}
		}
	}
	return out
}

// label names a process: its script for an interpreter, else argv0, else
// its comm (driver.ProcessLabel).
func label(root string, pid int) string {
	b, _ := os.ReadFile(filepath.Join(root, strconv.Itoa(pid), "cmdline"))
	argv := strings.Split(strings.TrimRight(string(b), "\x00"), "\x00")
	comm, _ := os.ReadFile(filepath.Join(root, strconv.Itoa(pid), "comm"))
	name := strings.TrimSpace(string(comm))
	script := ""
	if len(argv) > 1 && argv[1] != "" && !strings.HasPrefix(argv[1], "-") {
		base := filepath.Base(argv[0])
		for _, in := range interpreters {
			if base == in || strings.HasPrefix(base, in) && strings.Trim(base[len(in):], "0123456789.") == "" {
				script = argv[1]
				break
			}
		}
	}
	argv0 := ""
	if len(argv) > 0 {
		argv0 = argv[0]
	}
	return driver.ProcessLabel(script, argv0, name)
}
