package crash

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestDo(t *testing.T) {
	boom := errors.New("boom")
	func() { // not asked for: a plain call
		defer func() {
			if recover() != boom {
				t.Error("the panic didn't go on")
			}
		}()
		_ = Do(func() error { panic(boom) })
	}()
	var heard []bool
	Handle(func(e *Error, told bool) { heard = append(heard, told); panic("the handler too") })
	defer Handle(nil)
	err := Do(func() error { panic(boom) })
	e, ok := errors.AsType[*Error](err)
	if !ok || !errors.Is(err, boom) || !strings.Contains(string(e.Stack), "TestDo") || err.Error() != "agentyard hit a bug: boom" {
		t.Errorf("%v", err)
	}
	if err := Do(func() error { return boom }); err != boom {
		t.Errorf("an error: %v", err)
	}
	if Run(func() { panic("x") }) || !Run(func() {}) {
		t.Error("Run")
	}
	if len(heard) != 2 || !heard[0] || heard[1] {
		t.Errorf("heard %v", heard)
	}
}

func TestKeep(t *testing.T) {
	defer func(a, b time.Duration) { keepMin, keepMax = a, b }(keepMin, keepMax)
	keepMin, keepMax = time.Millisecond, time.Hour
	Handle(func(*Error, bool) {})
	defer Handle(nil)
	n := 0
	began := time.Now()
	Keep(context.Background(), func() {
		if n++; n < 6 {
			panic("again")
		}
	})
	if n != 6 || time.Since(began) < 31*time.Millisecond { // 1+2+4+8+16
		t.Errorf("ran %d times in %v", n, time.Since(began))
	}
	ctx, cancel := context.WithCancel(context.Background())
	keepMin = time.Hour
	time.AfterFunc(10*time.Millisecond, cancel)
	Keep(ctx, func() { panic("ends with ctx") })
}

func TestLine(t *testing.T) {
	if s := Line("a\nb\x1b" + strings.Repeat("x", 400)); len([]rune(s)) != 300 || strings.ContainsAny(s, "\n\x1b") {
		t.Errorf("%q", s)
	}
	if s := Line("a\u202eb\u200b\u009b31m\xff"); s != "a b  31m?" {
		t.Errorf("%q", s)
	}
	if s := Line(strings.Repeat("\u0301", 50<<20)); len([]rune(s)) != 300 {
		t.Errorf("%d characters", len([]rune(s)))
	}
	if s := Line(bad{}); !strings.Contains(s, "PANIC=String method: no") {
		t.Errorf("%q", s)
	}
}

type bad struct{}

func (bad) String() string { panic("no") }
