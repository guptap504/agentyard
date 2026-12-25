package creds

import (
	"context"
	"errors"
	"os/exec"
	"regexp"
	"time"
)

// itemWritten is when the macOS Keychain item of a service was last
// written (tests replace it). It asks for the item's attributes, never its
// value, so macOS shows no dialog whoever made the item.
var itemWritten = func(ctx context.Context, service string) (at time.Time, there bool, err error) {
	return ItemWritten(ctx, HostRunner, service)
}

var mdat = regexp.MustCompile(`"mdat"<timedate>=(?:0x[0-9A-Fa-f]+ +)?"(\d{14})Z`)

// ItemWritten is when the Keychain item of a service was last written, and
// whether there is one, as `security` says.
func ItemWritten(ctx context.Context, run Runner, service string) (at time.Time, there bool, err error) {
	out, err := run(ctx, "security", "find-generic-password", "-s", service)
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 44 {
		return time.Time{}, false, nil
	}
	if err != nil {
		return time.Time{}, false, err
	}
	m := mdat.FindSubmatch(out)
	if m == nil {
		return time.Time{}, true, errors.New("security didn't say when the item was written")
	}
	at, err = time.Parse("20060102150405", string(m[1]))
	return at, true, err
}
