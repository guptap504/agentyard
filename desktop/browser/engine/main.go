// Command agentyard-browser shows web pages for the app's browser pane, with
// Chromium (CEF), which agentyard downloads apart from the app. The app
// starts it with its first page and talks to it over stdin and stdout
// (package wire); it ends when they close.
//
//	agentyard-browser run   --framework DIR --data DIR --port NAME
//	agentyard-browser check --framework DIR --data DIR
//
// DIR is "Chromium Embedded Framework.framework", and where the profile is
// (cookies, sign-ins, caches). check paints a page and ends, to tell whether
// that Chromium works here.
//
// Chromium runs a page, the GPU and the network each in a process of its own,
// shut in a sandbox. All of them are this program too, started by Chromium
// with --type.
package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"
)

type options struct {
	framework, data, port string
	check                 bool
}

func main() {
	for _, a := range os.Args[1:] {
		if strings.HasPrefix(a, "--type=") {
			os.Exit(helper())
		}
	}
	o, err := parse(os.Args[1:])
	if err == nil {
		err = run(o)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "agentyard-browser:", err)
		os.Exit(1)
	}
}

func parse(args []string) (options, error) {
	var o options
	if len(args) == 0 || args[0] != "run" && args[0] != "check" {
		return o, errors.New("usage: agentyard-browser run|check --framework DIR --data DIR [--port NAME]")
	}
	o.check = args[0] == "check"
	f := flag.NewFlagSet("agentyard-browser", flag.ContinueOnError)
	f.StringVar(&o.framework, "framework", "", "the Chromium Embedded Framework")
	f.StringVar(&o.data, "data", "", "where the profile is kept")
	f.StringVar(&o.port, "port", "", "where pictures go")
	if err := f.Parse(args[1:]); err != nil {
		return o, err
	}
	if o.framework == "" || o.data == "" || o.port == "" && !o.check {
		return o, errors.New("it needs --framework, --data and, to run, --port")
	}
	return o, nil
}
