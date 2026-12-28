package native

import "testing"

func TestParseBattery(t *testing.T) {
	for out, want := range map[string]battery{
		"Now drawing from 'Battery Power'\n -InternalBattery-0 (id=1)\t89%; discharging; (no estimate) present: true\n": {89, true},
		"Now drawing from 'AC Power'\n -InternalBattery-0 (id=1)\t7%; charging; 1:02 remaining present: true\n":         {7, false},
	} {
		if got, ok := parseBattery([]byte(out)); !ok || got != want {
			t.Errorf("%q: %+v, %v", out, got, ok)
		}
	}
	if _, ok := parseBattery([]byte("Now drawing from 'AC Power'\n")); ok {
		t.Error("a Mac with no battery has one")
	}
}
