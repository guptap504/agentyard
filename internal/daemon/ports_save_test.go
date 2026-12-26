package daemon

import (
	"io"
	"log/slog"
	"os"
	"strings"
	"sync"
	"testing"
)

// A forward you close while it is still coming up stays forgotten, and the
// file of forwards ends as the newest list however two saves fall: the
// reopened forward's own save used to be able to put the forward back, in
// the list or only in the file, after your close had taken it out.
func TestClosedForwardStaysForgotten(t *testing.T) {
	m := &portsMgr{
		d:      &Daemon{o: Options{Dir: t.TempDir()}, log: slog.New(slog.NewTextHandler(io.Discard, nil))},
		wanted: map[fwdKey]int{},
	}
	k := fwdKey{"web", 5173}
	file := func() string {
		b, _ := os.ReadFile(m.file())
		return string(b)
	}

	// Opened, then up: remembered with its port here.
	m.wanted[k] = 0
	m.remember(k, 5173, false)
	if !strings.Contains(file(), `"local": 5173`) {
		t.Fatalf("an opened forward isn't remembered: %s", file())
	}
	// Closed (as Forward does), and only then does the forward that was
	// coming up say its port: not wanted any more, so not kept.
	delete(m.wanted, k)
	m.save()
	m.remember(k, 5173, false)
	if _, back := m.wanted[k]; back || strings.Contains(file(), "5173") {
		t.Fatalf("a closed forward came back: wanted %v, file %s", m.wanted, file())
	}
	// An automatic one is never kept.
	m.remember(fwdKey{"web", 3000}, 3000, true)
	if strings.Contains(file(), "3000") {
		t.Errorf("an automatic forward was remembered: %s", file())
	}

	// Two saves at once, one from before the close and one from after:
	// whichever writes last, the file is the list as it is now.
	for i := range 100 {
		m.mu.Lock()
		m.wanted[k] = 5173
		m.mu.Unlock()
		var wg sync.WaitGroup
		wg.Add(1)
		go func() { defer wg.Done(); m.save() }() // the reopened forward's
		m.mu.Lock()
		delete(m.wanted, k)
		m.mu.Unlock()
		m.save() // your close's
		wg.Wait()
		if strings.Contains(file(), "5173") {
			t.Fatalf("round %d: the file ended as the older list: %s", i, file())
		}
	}
}
