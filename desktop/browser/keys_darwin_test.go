package browser

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestKeyOf(t *testing.T) {
	for _, x := range []struct {
		code  uint16
		typed string
		want  ui.Key
	}{
		{0x24, "\r", ui.KeyEnter}, {0x7b, "", ui.KeyLeft}, {0, "a", ui.KeyA}, {0, "Z", ui.KeyZ}, {0, "0", ui.Key0}, {0, "9", ui.Key9},
		{0, "+", ui.KeyEqual}, {0, "[", ui.KeyBracketLeft}, {0, "é", ui.KeyUnknown}, {0, "", ui.KeyUnknown},
	} {
		if got := keyOf(x.code, x.typed); got != x.want {
			t.Errorf("%#x %q is %v, not %v", x.code, x.typed, got, x.want)
		}
	}
	if m := modifiers(flagShift | flagCommand | flagCaps); m != ui.Shift|ui.Cmd {
		t.Error(m)
	}
	if f := cefFlags(flagShift | flagControl | flagOption | flagCommand | flagCaps); f != 1<<0|1<<1|1<<2|1<<3|1<<7 {
		t.Errorf("%b", f)
	}
}
