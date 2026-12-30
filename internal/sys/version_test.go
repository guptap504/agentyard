package sys

import (
	"strings"
	"testing"
)

func TestOSVersion(t *testing.T) {
	v := OSVersion()
	t.Log(v)
	if !strings.ContainsAny(v, "0123456789") || strings.ContainsAny(v, "\n\"") {
		t.Errorf("OSVersion is %q", v)
	}
}
