package native

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"github.com/guptap504/agentyard/internal/sys"
)

// lidSwitch has systemd-logind leave a closed lid alone while systemd-inhibit
// runs, which ends with the pipe it reads. A desktop that handles the lid
// itself may still put the computer to sleep.
func lidSwitch() (func(on bool) error, error) {
	if _, err := exec.LookPath("systemd-inhibit"); err != nil {
		return nil, err
	}
	var in io.Closer
	var ended chan struct{}
	return func(on bool) error {
		if in != nil {
			select {
			case <-ended: // refused, or stopped
				in = nil
			default:
			}
		}
		switch {
		case on && in == nil:
			cmd := sys.Command("systemd-inhibit", "--what=handle-lid-switch", "--mode=block", "--who=agentyard", "--why=Agents go on with the lid closed", "cat")
			pipe, err := cmd.StdinPipe()
			if err != nil {
				return err
			}
			if err := cmd.Start(); err != nil {
				return err
			}
			done := make(chan struct{})
			in, ended = pipe, done
			go func() { _ = cmd.Wait(); close(done) }()
		case !on && in != nil:
			_ = in.Close()
			<-ended
			in = nil
		}
		return nil
	}, nil
}

var hasLid = sync.OnceValue(func() bool {
	lids, _ := filepath.Glob("/proc/acpi/button/lid/*")
	_, err := exec.LookPath("systemd-inhibit")
	return len(lids) > 0 && err == nil
})

func (system) HasLid() bool { return hasLid() }

func readBattery() (battery, bool) { return batteryIn("/sys/class/power_supply") }

// batteryIn is the computer's first battery (a mouse's has scope Device).
func batteryIn(dir string) (battery, bool) {
	read := func(d, f string) string {
		b, _ := os.ReadFile(filepath.Join(d, f))
		return strings.TrimSpace(string(b))
	}
	all, _ := filepath.Glob(filepath.Join(dir, "*"))
	for _, d := range all {
		if read(d, "type") != "Battery" || read(d, "scope") == "Device" {
			continue
		}
		if n, err := strconv.Atoi(read(d, "capacity")); err == nil {
			return battery{n, read(d, "status") == "Discharging"}, true
		}
	}
	return battery{}, false
}
