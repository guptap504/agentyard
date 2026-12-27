package sys

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

var getSystemPowerStatus = windows.NewLazySystemDLL("kernel32.dll").NewProc("GetSystemPowerStatus")

func battery() (percent int, onBattery bool) {
	var st struct { // SYSTEM_POWER_STATUS
		ACLineStatus, BatteryFlag, BatteryLifePercent, SystemStatusFlag byte
		BatteryLifeTime, BatteryFullLifeTime                            uint32
	}
	if ok, _, _ := getSystemPowerStatus.Call(uintptr(unsafe.Pointer(&st))); ok == 0 || st.BatteryLifePercent > 100 { // 255: not known
		return 0, false
	}
	return int(st.BatteryLifePercent), st.ACLineStatus == 0
}
