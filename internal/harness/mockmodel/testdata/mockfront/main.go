// Command mockfront plays every model provider at once, for trying the
// whole agentyard with no account: agents, their sandboxes, the swap proxy
// and the logins are all as they always are, and only the providers aren't
// themselves. It's a name server, which answers for the providers' hosts
// with this machine's address and passes the rest on, and an HTTPS server
// for those hosts with a certificate authority made here. Run it on a
// machine or container of its own (never on yours): its resolv.conf names
// 127.0.0.1 and its trust store has <dir>/ca.pem.
//
//	mockfront -dir /tmp/front -ip 172.17.0.2 -keys keys.txt -peers a,b
//
// A request without one of the keys in -keys (lines "name value", the
// fake keys of the host's logins) is refused with a 401, so a placeholder
// that isn't swapped shows. <dir>/log has a line for each request (the
// host, the path, the answer's status) and for each question to a model,
// with the key's name, never a key; <dir>/body.<name> is its last one. It answers "ping-one" with "pong one", "peers-please" with
// a2a_list_peers, "ask-<peer>" with a waiting a2a_send_task to it, a task
// "[a2a · … · task t-N]" with a2a_reply, and "refuse-<status>" with that
// status. It's in testdata so ./... doesn't build it.
package main

import (
	"flag"
	"log"
	"net"
	"os"
	"slices"
	"strings"
	"time"

	_ "github.com/guptap504/agentyard/internal/harness/all"
	"github.com/guptap504/agentyard/internal/harness/mockmodel/front"
)

func main() {
	dir := flag.String("dir", "", "where the CA and the log go")
	ip := flag.String("ip", "", "this machine's address, as the sandboxes reach it")
	upstream := flag.String("upstream", "8.8.8.8:53", "the name server for every other name")
	keys := flag.String("keys", "", `the logins' fake keys, lines of "name value"`)
	peers := flag.String("peers", "", "agents that ask-<peer> sends a task to, with commas")
	flag.Parse()
	b, err := os.ReadFile(*keys)
	if err != nil || *dir == "" || net.ParseIP(*ip).To4() == nil {
		log.Fatal("-dir, -ip and -keys are needed: ", err)
	}
	f := &front.Front{Dir: *dir, Keys: map[string]string{}, Peers: strings.FieldsFunc(*peers, func(r rune) bool { return r == ',' })}
	for l := range strings.Lines(string(b)) {
		if name, v, ok := strings.Cut(strings.TrimSpace(l), " "); ok {
			f.Keys[v] = name
		}
	}
	if err := f.Start(); err != nil {
		log.Fatal(err)
	}
	go names(f, net.ParseIP(*ip).To4(), *upstream)
	ln, err := net.Listen("tcp", ":443")
	if err != nil {
		log.Fatal(err)
	}
	log.Fatal(f.Serve(ln))
}

// names answers DNS on :53 for the hosts played, and passes every other
// question on.
func names(f *front.Front, ip net.IP, upstream string) {
	pc, err := net.ListenPacket("udp", ":53")
	if err != nil {
		log.Fatal(err)
	}
	for {
		buf := make([]byte, 1500)
		n, from, err := pc.ReadFrom(buf)
		if err != nil {
			log.Fatal(err)
		}
		go func() {
			q := buf[:n]
			if a := answer(f, q, ip); a != nil {
				_, _ = pc.WriteTo(a, from)
				return
			}
			c, err := net.DialTimeout("udp", upstream, 3*time.Second)
			if err != nil {
				return
			}
			defer c.Close()
			_ = c.SetDeadline(time.Now().Add(5 * time.Second))
			if _, err := c.Write(q); err != nil {
				return
			}
			b := make([]byte, 4096)
			if n, err := c.Read(b); err == nil {
				_, _ = pc.WriteTo(b[:n], from)
			}
		}()
	}
}

// answer is the reply to q when it asks for a host played here: ip for an
// A question, nothing for any other. nil: not ours.
func answer(f *front.Front, q []byte, ip net.IP) []byte {
	if len(q) < 17 {
		return nil
	}
	var labels []string
	i := 12
	for i < len(q) && q[i] != 0 {
		l := int(q[i])
		if l > 63 || i+1+l > len(q) {
			return nil
		}
		labels = append(labels, string(q[i+1:i+1+l]))
		i += 1 + l
	}
	if i+5 > len(q) || !f.Played(strings.Join(labels, ".")) {
		return nil
	}
	a := slices.Clone(q[:i+5])
	a[2], a[3] = 0x81, 0x80 // an answer, recursion available
	copy(a[4:12], []byte{0, 1, 0, 0, 0, 0, 0, 0})
	if q[i+1] == 0 && q[i+2] == 1 { // A
		a[7] = 1
		a = append(a, 0xc0, 12, 0, 1, 0, 1, 0, 0, 0, 30, 0, 4)
		a = append(a, ip...)
	}
	return a
}
