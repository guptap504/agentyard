// p7: SSH link spike. Subcommands:
//
//	p7 remoted -sock S -host devbox [-journal J] [-keepalive 1s]   the remote host's daemon (stub)
//	p7 link --stdio -sock S [-autostart -host devbox -journal J]   what `ssh devbox agentyard link --stdio` runs
//	p7 test <scenario> [flags]                                      the local daemon + scenarios (test.go)
package main

import (
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"
)

var home, _ = os.UserHomeDir()
var scratch = filepath.Join(home, ".agentyard-spike", "p7")

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: p7 remoted|link|test …")
		os.Exit(2)
	}
	switch os.Args[1] {
	case "remoted":
		cmdRemoted(os.Args[2:])
	case "link":
		cmdLink(os.Args[2:])
	case "test":
		cmdTest(os.Args[2:])
	default:
		fmt.Fprintln(os.Stderr, "unknown subcommand", os.Args[1])
		os.Exit(2)
	}
}

func cmdRemoted(args []string) {
	fs := flag.NewFlagSet("remoted", flag.ExitOnError)
	sock := fs.String("sock", filepath.Join(scratch, "remote.sock"), "unix socket")
	host := fs.String("host", "devbox", "this host's id")
	jpath := fs.String("journal", "", "journal file (empty: memory only)")
	fsync := fs.Bool("fsync", false, "fsync every journal append")
	ka := fs.Duration("keepalive", 0, "app-level ping interval (0: off)")
	fs.Parse(args)
	logger := log.New(os.Stderr, "remoted ", log.Lmicroseconds)
	j, recs, err := OpenJournal(*jpath, *fsync)
	if err != nil {
		logger.Fatal(err)
	}
	d := NewDaemon(*host, j, logger.Printf)
	d.Keepalive = *ka
	d.AddCard(Card{Name: "trainer", Description: "PyTorch training repo on the GPU box", Harness: "claude", State: "idle", Accepts: "auto"})
	d.AddCard(Card{Name: "builder", Description: "CI image builder", Harness: "claude", State: "idle", Accepts: "auto"})
	d.Restore(recs)
	os.Remove(*sock)
	ln, err := net.Listen("unix", *sock)
	if err != nil {
		logger.Fatal(err)
	}
	os.Chmod(*sock, 0o600)
	logger.Printf("listening on %s host=%s inc=%s pid=%d", *sock, *host, d.Inc, os.Getpid())
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)
	go func() { <-sig; ln.Close(); os.Remove(*sock); os.Exit(0) }()
	n := 0
	for {
		c, err := ln.Accept()
		if err != nil {
			logger.Fatal(err)
		}
		n++
		go d.Serve(c, fmt.Sprintf("conn%d", n))
	}
}

// cmdLink is a dumb byte pump between stdio and the host daemon's socket. It
// holds no state: the daemon outlives it, so a dropped ssh connection kills
// only this process, never a task.
func cmdLink(args []string) {
	fs := flag.NewFlagSet("link", flag.ExitOnError)
	fs.Bool("stdio", true, "speak on stdin/stdout")
	sock := fs.String("sock", filepath.Join(scratch, "remote.sock"), "daemon socket")
	auto := fs.Bool("autostart", false, "start the daemon if it isn't running")
	host := fs.String("host", "devbox", "host id for an autostarted daemon")
	jpath := fs.String("journal", "", "journal for an autostarted daemon")
	noNL := fs.Bool("no-leading-newline", false, "test only: skip the leading newline")
	fs.Parse(args)
	c, err := net.Dial("unix", *sock)
	if err != nil && *auto {
		self, _ := os.Executable()
		logf, _ := os.OpenFile(filepath.Join(filepath.Dir(*sock), "remoted-auto.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		cmd := exec.Command(self, "remoted", "-sock", *sock, "-host", *host, "-journal", *jpath)
		cmd.Stdout, cmd.Stderr = logf, logf
		cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true} // out of sshd's session: survives the link
		if err2 := cmd.Start(); err2 == nil {
			cmd.Process.Release()
			for i := 0; i < 60 && err != nil; i++ {
				time.Sleep(50 * time.Millisecond)
				c, err = net.Dial("unix", *sock)
			}
		}
	}
	if err != nil {
		// One JSON-RPC line the dialer can show, then a non-zero exit.
		fmt.Printf("\n{\"jsonrpc\":\"2.0\",\"method\":\"link_error\",\"params\":{\"message\":%q}}\n", "no agentyard daemon on this host: "+err.Error())
		fmt.Fprintln(os.Stderr, "agentyard link:", err)
		os.Exit(3)
	}
	// A leading newline ends any partial line a login shell printed (a
	// banner without '\n'), so the first JSON line always parses.
	if !*noNL {
		os.Stdout.Write([]byte("\n"))
	}
	go func() {
		io.Copy(c, os.Stdin)
		c.(*net.UnixConn).CloseWrite()
	}()
	io.Copy(os.Stdout, c)
	os.Exit(0)
}
