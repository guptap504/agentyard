package native

import "errors"

// On Windows a closed lid does what the power plan says, for every program
// alike: that's the user's to change, in Power Options.
func lidSwitch() (func(on bool) error, error) {
	return nil, errors.New("on Windows, what a closed lid does is set in Power Options")
}

func (system) HasLid() bool { return false }

func readBattery() (battery, bool) { return battery{}, false }
