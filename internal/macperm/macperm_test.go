package macperm

import "testing"

func TestBundleOf(t *testing.T) {
	for exe, want := range map[string]string{
		"/Applications/agentyard.app/Contents/MacOS/agentyard-gui":                 "/Applications/agentyard.app",
		"/Applications/kitty.app/Contents/MacOS/kitty":                             "/Applications/kitty.app",
		"/Applications/Rex.app/Contents/Helpers/Rex Server.rex/Contents/MacOS/rex": "/Applications/Rex.app",
		"/opt/homebrew/bin/agentyard":                                              "",
		"":                                                                         "",
	} {
		if got := bundleOf(exe); got != want {
			t.Errorf("bundleOf(%q) = %q, want %q", exe, got, want)
		}
	}
	if nameOf("/Applications/agentyard.app") != "agentyard" || nameOf("/Applications/Rex.app/Contents/Helpers/Rex Server.rex") != "Rex Server" {
		t.Error("nameOf")
	}
}

func TestParseCheck(t *testing.T) {
	var st Status
	ParseCheck(&st, "some banner\nax=true sr=false\n")
	if !st.Checked || !st.Accessibility || st.ScreenRecording {
		t.Errorf("%+v", st)
	}
	st = Status{}
	ParseCheck(&st, "error")
	if st.Checked {
		t.Errorf("%+v", st)
	}
}
