package userns

import (
	"reflect"
	"testing"
)

func TestHostUID(t *testing.T) {
	m := "         0       1000          1\n         1     100000      65536\n"
	for in, want := range map[int]int{0: 1000, 1: 100000, 1000: 100999, 70: 100069, 65536: 165535, 65537: -1} {
		if got := HostUID(m, in); got != want {
			t.Errorf("uid %d: %d, want %d", in, got, want)
		}
	}
}

// The merge keeps what was there, replaces our uid's entry, and makes
// the mask cover every named entry.
func TestMergedACL(t *testing.T) {
	es := merged(nil, 0o640, map[uint32]uint16{100999: 6}, true)
	want := []entry{{tagUserObj, 6, undefined}, {tagGroupObj, 4, undefined}, {tagOther, 0, undefined}, {tagUser, 6, 100999}, {tagMask, 6, undefined}}
	if !reflect.DeepEqual(es, want) {
		t.Fatalf("%v", es)
	}
	back, err := decode(encode(es))
	if err != nil || len(back) != 5 || back[0].tag != tagUserObj || back[1].tag != tagUser || back[3].tag != tagMask || back[4].tag != tagOther {
		t.Fatalf("round trip: %v %v", back, err)
	}
	again := merged(back, 0o640, map[uint32]uint16{100999: 7, 1000: 7}, false)
	n := 0
	for _, e := range again {
		if e.tag == tagUser {
			n++
		}
		if e.tag == tagMask && e.perm != 7 {
			t.Errorf("mask %o", e.perm)
		}
	}
	if n != 2 {
		t.Errorf("named users: %v", again)
	}
}

// A file nobody runs gets no x through the mask, even when an entry it
// inherited (the owner's, from a folder's default ACL) has rwx.
func TestMergedACLNoExec(t *testing.T) {
	old := []entry{{tagUserObj, 6, undefined}, {tagUser, 7, 1000}, {tagGroupObj, 7, undefined}, {tagMask, 7, undefined}, {tagOther, 4, undefined}}
	for _, e := range merged(old, 0o664, map[uint32]uint16{100999: 6}, true) {
		if e.tag == tagMask && e.perm != 6 {
			t.Errorf("mask %o, want 6", e.perm)
		}
	}
}
