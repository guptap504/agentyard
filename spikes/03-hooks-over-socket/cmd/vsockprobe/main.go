//go:build linux

// vsockprobe (guest) looks for ways out of the VM other than its own
// /run/agentyard.sock: it tries AF_VSOCK connects to host-side CIDs over a
// port range (in parallel), and can speak JSON-RPC "whoami" to an open port
// to see which agent socket on the host it lands on.
//
//	vsockprobe scan <lo>-<hi> [cid...]   (default cids 1 2 3)
//	vsockprobe whoami <cid> <port>
package main

import (
	"bufio"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/unix"
)

func main() {
	if len(os.Args) >= 4 && os.Args[1] == "whoami" {
		cid, _ := strconv.Atoi(os.Args[2])
		port, _ := strconv.Atoi(os.Args[3])
		whoami(uint32(cid), uint32(port))
		return
	}
	if len(os.Args) < 3 || os.Args[1] != "scan" {
		fmt.Fprintln(os.Stderr, "usage: vsockprobe scan <lo>-<hi> [cid...] | whoami <cid> <port>")
		os.Exit(2)
	}
	lo, hi, _ := strings.Cut(os.Args[2], "-")
	minPort, _ := strconv.Atoi(lo)
	maxPort, _ := strconv.Atoi(hi)
	cids := []uint32{1, 2, 3}
	if len(os.Args) > 3 {
		cids = nil
		for _, a := range os.Args[3:] {
			n, _ := strconv.Atoi(a)
			cids = append(cids, uint32(n))
		}
	}
	for _, cid := range cids {
		t0 := time.Now()
		var mu sync.Mutex
		var open []int
		errs := map[string]int{}
		sem := make(chan struct{}, 1024)
		var wg sync.WaitGroup
		for p := minPort; p <= maxPort; p++ {
			wg.Add(1)
			sem <- struct{}{}
			go func(p int) {
				defer wg.Done()
				defer func() { <-sem }()
				fd, err := dial(uint32(cid), uint32(p))
				mu.Lock()
				defer mu.Unlock()
				if err == nil {
					unix.Close(fd)
					open = append(open, p)
				} else {
					errs[err.Error()]++
				}
			}(p)
		}
		wg.Wait()
		sort.Ints(open)
		fmt.Printf("cid=%d ports %d..%d: open=%v in %v; errors: %v\n", cid, minPort, maxPort, open, time.Since(t0).Round(time.Millisecond), errs)
	}
}

func dial(cid, port uint32) (int, error) {
	fd, err := unix.Socket(unix.AF_VSOCK, unix.SOCK_STREAM, 0)
	if err != nil {
		return -1, err
	}
	if err := unix.Connect(fd, &unix.SockaddrVM{CID: cid, Port: port}); err != nil {
		unix.Close(fd)
		return -1, err
	}
	return fd, nil
}

func whoami(cid, port uint32) {
	fd, err := dial(cid, port)
	if err != nil {
		fmt.Println("dial:", err)
		return
	}
	f := os.NewFile(uintptr(fd), "vsock")
	defer f.Close()
	fmt.Fprintln(f, `{"jsonrpc":"2.0","id":1,"method":"whoami"}`)
	line, err := bufio.NewReader(f).ReadString('\n')
	fmt.Printf("cid=%d port=%d reply=%q err=%v\n", cid, port, strings.TrimSpace(line), err)
}
