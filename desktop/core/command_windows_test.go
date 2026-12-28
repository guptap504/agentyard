package core

import (
	"os"
	"testing"

	"golang.org/x/sys/windows/registry"
)

func TestAddToPath(t *testing.T) {
	const name = `Software\agentyard-test-path`
	k, _, err := registry.CreateKey(registry.CURRENT_USER, name, registry.ALL_ACCESS)
	if err != nil {
		t.Fatal(err)
	}
	defer registry.DeleteKey(registry.CURRENT_USER, name)
	defer k.Close()
	const dir = `C:\Users\me\agentyard\app`
	t.Setenv("AY_TEST_DIR", `C:\Users\me`)
	for _, c := range []struct {
		old   string
		kind  uint32 // 0: there's none
		want  string
		added bool
	}{
		{"", 0, dir, true},
		{`%USERPROFILE%\bin;C:\x;`, registry.EXPAND_SZ, `%USERPROFILE%\bin;C:\x;` + dir, true},
		{`C:\x`, registry.SZ, `C:\x;` + dir, true},
		{`C:\x;c:\users\ME\agentyard\app\;D:\y`, registry.SZ, `C:\x;c:\users\ME\agentyard\app\;D:\y`, false},
		{`%AY_TEST_DIR%\agentyard\app`, registry.EXPAND_SZ, `%AY_TEST_DIR%\agentyard\app`, false},
	} {
		_ = k.DeleteValue("Path")
		switch c.kind {
		case registry.SZ:
			err = k.SetStringValue("Path", c.old)
		case registry.EXPAND_SZ:
			err = k.SetExpandStringValue("Path", c.old)
		}
		if err != nil {
			t.Fatal(err)
		}
		added, err := addToPath(k, dir)
		got, kind, _ := k.GetStringValue("Path")
		if err != nil || added != c.added || got != c.want || c.kind != 0 && kind != c.kind {
			t.Errorf("%q: %v, %v; now %q (kind %d)", c.old, added, err, got, kind)
		}
	}
	if addUserPath(os.Args[0]) == nil {
		t.Error("a test's program was put on the PATH")
	}
}
