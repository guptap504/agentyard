package ports

import (
	"context"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/driver"
	"github.com/guptap504/agentyard/internal/testpath"
)

const tcp = `  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode
   0: 0100007F:1435 00000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 111 1 0000000000000000 100 0 0 10 0
   1: 00000000:0BB8 00000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 222 1 0000000000000000 100 0 0 10 0
   2: 0100007F:B89F 00000000:0000 0A 00000000:00000000 00:00000000 00000000     0        0 333 1 0000000000000000 100 0 0 10 0
   3: 0100007F:1435 0100007F:D2F0 01 00000000:00000000 00:00000000 00000000  1000        0 444 1 0000000000000000 100 0 0 10 0
`

const tcp6 = `  sl  local_address                         remote_address                        st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode
   0: 00000000000000000000000000000000:1F40 00000000000000000000000000000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 555 1 0000000000000000 100 0 0 10 0
   1: 0000000000000000FFFF00000100007F:22B8 00000000000000000000000000000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 666 1 0000000000000000 100 0 0 10 0
`

// fakeProc writes a /proc with these sockets and processes.
func fakeProc(t *testing.T, procs map[int][]string, fds map[int][]string) string {
	t.Helper()
	root := t.TempDir()
	os.MkdirAll(filepath.Join(root, "net"), 0o755)
	os.WriteFile(filepath.Join(root, "net", "tcp"), []byte(tcp), 0o644)
	os.WriteFile(filepath.Join(root, "net", "tcp6"), []byte(tcp6), 0o644)
	for pid, argv := range procs {
		d := filepath.Join(root, strconv.Itoa(pid))
		os.MkdirAll(filepath.Join(d, "fd"), 0o755)
		var cmd []byte
		for _, a := range argv {
			cmd = append(append(cmd, a...), 0)
		}
		os.WriteFile(filepath.Join(d, "cmdline"), cmd, 0o644)
		os.WriteFile(filepath.Join(d, "comm"), []byte(filepath.Base(argv[0])+"\n"), 0o644)
		for i, ino := range fds[pid] {
			os.Symlink("socket:["+ino+"]", filepath.Join(d, "fd", strconv.Itoa(i+3)))
		}
		os.Symlink("/dev/null", filepath.Join(d, "fd", "0"))
	}
	return root
}

// The listening sockets of /proc/net/tcp and tcp6 (not an established
// one), named by the process holding each: an interpreter by its script.
// The skipped pid's (the relay's own proxy) aren't listed.
func TestScan(t *testing.T) {
	testpath.NeedSymlinks(t)
	root := fakeProc(t, map[int][]string{
		10: {"/usr/bin/node", "/w/node_modules/vite/bin/vite.js", "--port", "5173"},
		11: {"python3", "-m", "http.server"},
		12: {"/opt/agentyard/agentyard", "guest", "relay"},
		13: {"-bash"},
	}, map[int][]string{10: {"111", "666"}, 11: {"555"}, 12: {"333"}, 13: {}})
	got, err := scan(root, 12)
	if err != nil {
		t.Fatal(err)
	}
	want := []driver.ListenPort{
		{Port: 3000, Address: "0.0.0.0"}, // its owner can't be seen (another user's)
		{Port: 5173, Address: "127.0.0.1", PID: 10, Process: "vite"},
		{Port: 8000, Address: "::", PID: 11, Process: "python3"},
		{Port: 8888, Address: "127.0.0.1", PID: 10, Process: "vite"}, // IPv4 mapped into IPv6
	}
	if !slices.Equal(got, want) {
		t.Fatalf("scan = %+v\nwant %+v", got, want)
	}
}

// Watch reports what listens at once, then only changes.
func TestWatch(t *testing.T) {
	root := fakeProc(t, nil, nil)
	old := procRoot
	procRoot = root
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	// Watch reads procRoot until it returns: put it back only after.
	defer func() { cancel(); <-done; procRoot = old }()
	got := make(chan []driver.ListenPort, 10)
	go func() {
		defer close(done)
		Watch(ctx, 10*time.Millisecond, 0, func(p []driver.ListenPort) {
			select {
			case got <- p:
			case <-ctx.Done():
			}
		})
	}()
	first := <-got
	if len(first) != 5 {
		t.Fatalf("first = %+v", first)
	}
	os.WriteFile(filepath.Join(root, "net", "tcp6"), []byte(""), 0o644)
	second := <-got
	if len(second) != 3 {
		t.Fatalf("after the tcp6 sockets closed: %+v", second)
	}
	select {
	case p := <-got:
		t.Fatalf("no change, but got %+v", p)
	case <-time.After(100 * time.Millisecond):
	}
}

// A real Scan, on Linux: a listener of this test's own shows, with this
// process's name.
func TestScanLive(t *testing.T) {
	if runtime.GOOS != "linux" {
		if _, err := Scan(); err != ErrUnsupported {
			t.Fatalf("Scan off Linux: %v", err)
		}
		t.Skip("needs Linux's /proc")
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	ps, err := Scan()
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range ps {
		if p.Port == Port(ln) && p.PID == os.Getpid() && p.Address == "127.0.0.1" {
			return
		}
	}
	t.Fatalf("own listener %d not in %+v", Port(ln), ps)
}

// A forward listens on loopback, on the port asked for when it's free
// and another when not, and joins each connection with what dial makes.
func TestListenServe(t *testing.T) {
	target, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer target.Close()
	go func() {
		for {
			c, err := target.Accept()
			if err != nil {
				return
			}
			go func() { io.Copy(c, c); c.Close() }() // echo
		}
	}()
	// The target's own port is taken (by it): another is picked.
	ln, err := Listen(Port(target))
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	if Port(ln) == Port(target) || ln.Addr().(*net.TCPAddr).IP.String() != "127.0.0.1" {
		t.Fatalf("listens on %s", ln.Addr())
	}
	go Serve(ln, func(ctx context.Context) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "tcp", target.Addr().String())
	})
	c, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.Write([]byte("ping"))
	buf := make([]byte, 4)
	if _, err := io.ReadFull(c, buf); err != nil || string(buf) != "ping" {
		t.Fatalf("read %q, %v", buf, err)
	}
	// A free port asked for is the one used.
	free := Port(ln) + 1
	if l2, err := Listen(free); err == nil {
		if Port(l2) != free {
			t.Errorf("asked for %d, got %d", free, Port(l2))
		}
		l2.Close()
	}
}
