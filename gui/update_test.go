package main

import (
	"errors"
	"testing"
)

// apply is "installing" while it swaps the update in, so nothing offers
// it twice, and "error" (saying why) when the swap fails: no stale Restart
// to update is left behind.
func TestApplyInstallingThenError(t *testing.T) {
	old := swap
	defer func() { swap = old }()
	u := &updater{info: UpdateInfo{Current: "0.5.5", Latest: "0.5.6", State: "ready"}, root: t.TempDir(), staged: t.TempDir()}
	var during []string
	swap = func(root, staged string) error {
		during = append(during, u.snapshot().State)
		return errors.New("disk full")
	}
	var changed []string
	err := u.apply(func() { changed = append(changed, u.snapshot().State) })
	if err == nil || err.Error() != "disk full" {
		t.Fatalf("apply: %v, want the swap's error", err)
	}
	if len(changed) != 1 || changed[0] != "installing" || len(during) != 1 || during[0] != "installing" {
		t.Fatalf("changed saw %v, the swap saw %v: want installing", changed, during)
	}
	if i := u.snapshot(); i.State != "error" || i.Error != "disk full" || u.staged != "" {
		t.Fatalf("after a failed swap: %+v (staged %q)", i, u.staged)
	}
	if err := u.apply(func() { t.Error("changed called with nothing to install") }); err == nil {
		t.Fatal("a second apply succeeded")
	}
}

func TestApplyNotReady(t *testing.T) {
	for _, st := range []string{"idle", "checking", "downloading", "installing", "error", "off"} {
		u := &updater{info: UpdateInfo{State: st}, staged: "x"}
		if err := u.apply(func() { t.Errorf("%s: changed called", st) }); err == nil {
			t.Errorf("%s: apply succeeded", st)
		}
		if u.snapshot().State != st {
			t.Errorf("%s: state became %s", st, u.snapshot().State)
		}
	}
}

func TestUpdateMenuLabel(t *testing.T) {
	for _, c := range []struct {
		u    UpdateInfo
		want string
	}{
		{UpdateInfo{}, "Check for Updates…"},
		{UpdateInfo{State: "idle", Latest: "0.5.5"}, "Check for Updates…"},
		{UpdateInfo{State: "downloading", Latest: "0.5.6"}, "Check for Updates…"},
		{UpdateInfo{State: "error", Latest: "0.5.6"}, "Check for Updates…"},
		{UpdateInfo{State: "ready", Latest: "0.5.6"}, "Restart to Update to 0.5.6"},
		{UpdateInfo{State: "installing", Latest: "0.5.6"}, "Installing 0.5.6…"},
	} {
		if got := updateMenuLabel(c.u); got != c.want {
			t.Errorf("%+v: %q, want %q", c.u, got, c.want)
		}
	}
}
