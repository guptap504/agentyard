package native

import (
	"bytes"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"sync"

	"github.com/ebitengine/purego"
	"github.com/guptap504/agentyard/internal/sys"
)

// setClamshellSleepState is kPMSetClamshellSleepState (IOPMLibDefs.h): 1
// keeps a closed lid from putting the Mac to sleep, 0 has it do so again, at
// once if it's closed. It needs no administrator.
const setClamshellSleepState = 12

func lidSwitch() (func(on bool) error, error) {
	kit, err := purego.Dlopen("/System/Library/Frameworks/IOKit.framework/IOKit", purego.RTLD_GLOBAL|purego.RTLD_NOW)
	if err != nil {
		return nil, err
	}
	var find func(mainPort uint32) uint32
	var call func(conn, selector uint32, in *uint64, n uint32, out *uint64, outN *uint32) int32
	purego.RegisterLibFunc(&find, kit, "IOPMFindPowerManagement")
	purego.RegisterLibFunc(&call, kit, "IOConnectCallScalarMethod")
	conn := find(0)
	if conn == 0 {
		return nil, errors.New("macOS gave no access to power management")
	}
	return func(on bool) error {
		var v uint64
		if on {
			v = 1
		}
		if e := call(conn, setClamshellSleepState, &v, 1, nil, nil); e != 0 {
			return fmt.Errorf("macOS refused to change what a closed lid does (%#x)", uint32(e))
		}
		return nil
	}, nil
}

var hasLid = sync.OnceValue(func() bool {
	out, err := sys.Command("/usr/sbin/ioreg", "-r", "-k", "AppleClamshellState", "-d", "1").Output()
	return err == nil && bytes.Contains(out, []byte(`"AppleClamshellState"`))
})

func (system) HasLid() bool { return hasLid() }

func readBattery() (battery, bool) {
	out, err := sys.Command("/usr/bin/pmset", "-g", "batt").Output()
	if err != nil {
		return battery{}, false
	}
	return parseBattery(out)
}

var percent = regexp.MustCompile(`(\d+)%;`)

func parseBattery(pmset []byte) (battery, bool) {
	m := percent.FindSubmatch(pmset)
	if m == nil {
		return battery{}, false
	}
	n, err := strconv.Atoi(string(m[1]))
	return battery{n, bytes.Contains(pmset, []byte("'Battery Power'"))}, err == nil
}
