package sys

import (
	"fmt"

	"golang.org/x/sys/windows"
)

func osVersion() string {
	v := windows.RtlGetVersion()
	name := "Windows 10"
	if v.BuildNumber >= 22000 {
		name = "Windows 11"
	}
	if v.ProductType != 1 {
		name = "Windows Server"
	}
	return fmt.Sprintf("%s, build %d", name, v.BuildNumber)
}
