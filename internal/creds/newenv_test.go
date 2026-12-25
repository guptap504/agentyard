package creds

import "testing"

func TestNewProgramEnv(t *testing.T) {
	own := map[string]string{"BOTH": "old", "TERMINAL": "mine", "LATER": ""}
	stored := map[string]string{"BOTH": "old"}
	asked := map[string]bool{}
	get := NewProgramEnv(func(k string) string { return own[k] }, func(k string) (string, bool) { asked[k] = true; v, ok := stored[k]; return v, ok })
	want := func(k, v string) {
		t.Helper()
		if got := get(k); got != v {
			t.Errorf("%s = %q, want %q", k, got, v)
		}
	}
	want("BOTH", "old")
	want("TERMINAL", "mine") // set for this process alone
	want("LATER", "")
	stored["LATER"] = "new" // setx, as this process runs
	want("LATER", "new")
	stored["BOTH"] = "changed"
	want("BOTH", "changed")
	stored["BOTH"] = "" // stored as empty is empty
	want("BOTH", "")
	delete(stored, "BOTH")
	want("BOTH", "") // removed: this process's is only older
	delete(stored, "LATER")
	want("LATER", "")
	if len(asked) != 3 {
		t.Errorf("read %v: only what's asked for", asked)
	}
}
