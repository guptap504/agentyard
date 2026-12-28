package native

import (
	"os"
	"path/filepath"
	"testing"
)

func TestBatteryIn(t *testing.T) {
	dir := t.TempDir()
	put := func(name string, files map[string]string) {
		os.MkdirAll(filepath.Join(dir, name), 0o755)
		for f, v := range files {
			os.WriteFile(filepath.Join(dir, name, f), []byte(v+"\n"), 0o644)
		}
	}
	put("AC", map[string]string{"type": "Mains"})
	put("A-mouse", map[string]string{"type": "Battery", "scope": "Device", "capacity": "3", "status": "Discharging"})
	if _, ok := batteryIn(dir); ok {
		t.Error("a mouse's battery is the computer's")
	}
	put("BAT0", map[string]string{"type": "Battery", "capacity": "42", "status": "Discharging"})
	if b, ok := batteryIn(dir); !ok || b != (battery{42, true}) {
		t.Errorf("%+v, %v", b, ok)
	}
}
