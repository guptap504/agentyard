package sys

import "testing"

func TestBattery(t *testing.T) {
	percent, on := battery()
	if percent < 0 || percent > 100 {
		t.Errorf("%d%%, on battery: %v", percent, on)
	}
	_ = LowBattery()
}
