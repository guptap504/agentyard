package sys

// lowBattery is the charge, in percent, below which work that can wait does.
const lowBattery = 20

// LowBattery reports whether this machine runs on a battery that's nearly
// empty (false when it has none, or that can't be told).
func LowBattery() bool {
	percent, onBattery := battery()
	return onBattery && percent < lowBattery
}
