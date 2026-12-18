// g16 is P16's helper: one static binary, run on the host (pull, certs,
// proxy, upstream, udsecho) or inside the gVisor sandbox (fwd, udsdial, probe).
package main

import (
	"fmt"
	"os"
)

func main() {
	if len(os.Args) < 2 {
		usage()
	}
	args := os.Args[2:]
	var err error
	switch os.Args[1] {
	case "pull":
		err = cmdPull(args)
	case "certs":
		err = cmdCerts(args)
	case "proxy":
		err = cmdProxy(args)
	case "upstream":
		err = cmdUpstream(args)
	case "fwd":
		err = cmdFwd(args)
	case "udsecho":
		err = cmdUDSEcho(args)
	case "udsdial":
		err = cmdUDSDial(args)
	case "probe":
		err = cmdProbe(args)
	default:
		usage()
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "g16:", err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, `usage: g16 <cmd> ...
  pull IMAGE DIR                 pull a linux/arm64 OCI image (no docker, no root) and flatten it into DIR
  certs DIR HOST...              write a proxy CA (ca.pem, ca.key) and a self-signed upstream cert for HOST
  proxy [flags]                  egress proxy on a Unix socket: CONNECT allowlist, TLS MITM + token swap
  upstream [flags]               fake HTTPS upstream that logs the auth headers it receives
  fwd LISTEN UNIXSOCK            (in sandbox) relay TCP LISTEN to UNIXSOCK
  udsecho PATH                   (host) Unix socket echo server
  udsdial PATH MSG               (in sandbox) connect, send MSG, print the reply
  probe                          (in sandbox) try raw TCP, UDP and DNS out`)
	os.Exit(2)
}
