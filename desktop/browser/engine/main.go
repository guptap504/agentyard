// Command agentyard-browser shows web pages for the app's browser pane, with
// Chromium (CEF), which agentyard downloads apart from the app. The app
// starts it with its first page and talks to it over stdin and stdout
// (package wire); it ends when they close.
//
//	agentyard-browser run   --framework DIR --data DIR --port NAME [--ads DIR] [--dark] [--screen WxH] [--gpu GPU]
//	agentyard-browser check --framework DIR --data DIR [--ads DIR]
//
// DIR is Chromium's folder (internal/browsercheck's Framework), and where the profile is
// (cookies, sign-ins, caches). check paints a page and ends, to tell whether
// that Chromium works here, and with --ads that this ad blocker does.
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
	"path/filepath"
)

type options struct {
	framework, data, port string
	ads                   string // the ad blocker's folder; "": there's none
	check                 bool
	dark                  bool   // as the app is when it starts
	screen                string // Linux
	gpu                   string // Linux
}

// begin runs the program, and returns its exit code.
func begin(args []string) int {
	o, err := parse(args)
	if err == nil {
		err = run(o)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "agentyard-browser:", err)
		return 1
	}
	return 0
}

func parse(args []string) (options, error) {
	var o options
	if len(args) == 0 || args[0] != "run" && args[0] != "check" {
		return o, errors.New("usage: agentyard-browser run|check --framework DIR --data DIR [--port NAME]")
	}
	o.check = args[0] == "check"
	f := flag.NewFlagSet("agentyard-browser", flag.ContinueOnError)
	f.BoolVar(&o.dark, "dark", false, "the look that pages are told of")
	f.StringVar(&o.screen, "screen", "", "the main screen's size in points, as 1920x1080, where the engine can't ask for it")
	f.StringVar(&o.gpu, "gpu", "", "on Linux, the GPU that draws the app and how its pictures may be laid out, as /dev/dri/renderD128:0,1a (DRM's modifiers)")
	f.StringVar(&o.framework, "framework", "", "the Chromium Embedded Framework")
	f.StringVar(&o.data, "data", "", "where the profile is kept")
	f.StringVar(&o.ads, "ads", "", "the ad blocker, an extension's folder")
	f.StringVar(&o.port, "port", "", "where pictures go; none are sent without it")
	if err := f.Parse(args[1:]); err != nil {
		return o, err
	}
	if o.framework == "" || o.data == "" {
		return o, errors.New("it needs --framework and --data")
	}
	for _, p := range []*string{&o.framework, &o.data, &o.ads} {
		if *p == "" {
			continue
		}
		var err error
		if *p, err = filepath.Abs(*p); err != nil {
			return o, err
		}
	}
	return o, os.MkdirAll(o.data, 0o700)
}
