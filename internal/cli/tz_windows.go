package cli

import (
	"syscall"
	"unsafe"
)

// icu is Windows' own ICU (Windows 10 1903 and later), which knows the
// system's zone by its IANA name; earlier builds have it as icuin.dll.
var icu = func() *syscall.LazyProc {
	for _, dll := range []string{"icu.dll", "icuin.dll"} {
		if p := syscall.NewLazyDLL(dll).NewProc("ucal_getDefaultTimeZone"); p.Find() == nil {
			return p
		}
	}
	return nil
}()

// systemTZ is Windows' time zone as an IANA name (Asia/Kolkata for India
// Standard Time), for the VMs' TZ, or "" if ICU can't say.
func systemTZ() string {
	if icu == nil {
		return ""
	}
	buf := make([]uint16, 128)
	var status int32 // UErrorCode: <= 0 is success
	n, _, _ := icu.Call(uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)), uintptr(unsafe.Pointer(&status)))
	if status > 0 || int32(n) <= 0 || int(n) > len(buf) {
		return ""
	}
	zone := syscall.UTF16ToString(buf[:n])
	if zone == "Etc/Unknown" {
		return ""
	}
	if now, ok := cldrRenamed[zone]; ok {
		return now
	}
	return zone
}

// cldrRenamed: the zones CLDR (so ICU) still names as they were, by
// their IANA names now. The old ones are only links in tzdata, which
// newer Linux releases may leave out of the base package.
var cldrRenamed = map[string]string{
	"Africa/Asmera":        "Africa/Asmara",
	"America/Buenos_Aires": "America/Argentina/Buenos_Aires",
	"America/Catamarca":    "America/Argentina/Catamarca",
	"America/Cordoba":      "America/Argentina/Cordoba",
	"America/Godthab":      "America/Nuuk",
	"America/Indianapolis": "America/Indiana/Indianapolis",
	"America/Jujuy":        "America/Argentina/Jujuy",
	"America/Louisville":   "America/Kentucky/Louisville",
	"America/Mendoza":      "America/Argentina/Mendoza",
	"Asia/Calcutta":        "Asia/Kolkata",
	"Asia/Katmandu":        "Asia/Kathmandu",
	"Asia/Rangoon":         "Asia/Yangon",
	"Asia/Saigon":          "Asia/Ho_Chi_Minh",
	"Atlantic/Faeroe":      "Atlantic/Faroe",
	"Europe/Kiev":          "Europe/Kyiv",
	"Pacific/Enderbury":    "Pacific/Kanton",
	"Pacific/Ponape":       "Pacific/Pohnpei",
	"Pacific/Truk":         "Pacific/Chuuk",
}
