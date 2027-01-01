package schedule

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestNext(t *testing.T) {
	at := func(s string) time.Time {
		x, err := time.Parse(time.RFC3339, s)
		if err != nil {
			t.Fatal(err)
		}
		return x
	}
	for _, c := range []struct {
		name string
		w    When
		now  string
		want string
	}{
		{"later today", When{At: "09:00", Zone: "UTC"}, "2027-01-01T08:59:59Z", "2027-01-01T09:00:00Z"},
		{"now is past", When{At: "09:00", Zone: "UTC"}, "2027-01-01T09:00:00Z", "2027-01-02T09:00:00Z"},
		{"a weekday, from a Friday", When{At: "09:00", Days: []time.Weekday{1, 2, 3, 4, 5}, Zone: "UTC"}, "2027-01-01T10:00:00Z", "2027-01-04T09:00:00Z"},
		{"a week on", When{At: "09:00", Days: []time.Weekday{5}, Zone: "UTC"}, "2027-01-01T10:00:00Z", "2027-01-08T09:00:00Z"},
		{"the 31st in February", When{At: "09:00", MonthDay: 31, Zone: "UTC"}, "2027-01-31T09:00:00Z", "2027-02-28T09:00:00Z"},
		{"the 29th in a leap year", When{At: "09:00", MonthDay: 29, Zone: "UTC"}, "2028-02-01T00:00:00Z", "2028-02-29T09:00:00Z"},
		{"the first, from the second", When{At: "00:00", MonthDay: 1, Zone: "UTC"}, "2027-07-01T00:00:00Z", "2027-08-01T00:00:00Z"},
		{"another zone", When{At: "09:00", Zone: "Asia/Kolkata"}, "2027-01-01T00:00:00Z", "2027-01-01T03:30:00Z"},
		{"its day, not ours", When{At: "01:00", Days: []time.Weekday{6}, Zone: "Asia/Tokyo"}, "2027-01-01T12:00:00Z", "2027-01-01T16:00:00Z"},
		{"clocks go forward over it", When{At: "02:30", Zone: "America/New_York"}, "2027-03-14T05:00:00Z", "2027-03-14T06:30:00Z"},
		{"and only once", When{At: "02:30", Zone: "America/New_York"}, "2027-03-14T06:30:00Z", "2027-03-15T06:30:00Z"},
		{"clocks go back: once", When{At: "01:30", Zone: "America/New_York"}, "2027-11-07T05:30:00Z", "2027-11-08T06:30:00Z"},
		{"the same hour after they changed", When{At: "09:00", Zone: "Europe/Berlin"}, "2027-03-27T08:00:00Z", "2027-03-28T07:00:00Z"},
		{"every", When{Every: 90}, "2027-01-01T00:00:00Z", "2027-01-01T01:30:00Z"},
	} {
		w, err := c.w.Tidy()
		if err != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		if got := w.Next(at(c.now)); !got.Equal(at(c.want)) {
			t.Errorf("%s: %s, want %s", c.name, got.UTC().Format(time.RFC3339), c.want)
		}
	}
	if x := (When{Every: 5}).Next(time.Now()); strings.Contains(x.String(), "m=") {
		t.Error("it has a clock that stops while the computer sleeps:", x)
	}
}

func TestTidy(t *testing.T) {
	for _, w := range []When{{}, {Every: 4}, {Every: -5}, {Every: MaxEvery + 1}, {Every: 60, At: "09:00"}, {At: "25:00"}, {At: "9"}, {At: "09:00:00"}, {At: "09:00", MonthDay: 32}, {At: "09:00", MonthDay: -1},
		{At: "09:00", MonthDay: 1, Days: []time.Weekday{1}}, {At: "09:00", Days: []time.Weekday{7}}, {At: "09:00", Days: []time.Weekday{-1}}, {At: "09:00", Zone: "Mars/Base"}, {At: "09:00", Zone: "../../etc/passwd"}} {
		if x, err := w.Tidy(); err == nil {
			t.Errorf("%+v passed as %+v", w, x)
		}
	}
	for want, w := range map[string]When{
		"every day at 09:00":                          {At: "9:00", Days: []time.Weekday{6, 5, 4, 3, 2, 1, 0}},
		"every weekday at 17:30":                      {At: "17:30", Days: []time.Weekday{5, 1, 2, 4, 3, 3}},
		"every Monday, Wednesday and Sunday at 08:00": {At: "08:00", Days: []time.Weekday{0, 3, 1}},
		"every Saturday and Sunday at 08:00":          {At: "08:00", Days: []time.Weekday{6, 0}},
		"on day 1 of every month at 08:00 (UTC)":      {At: "08:00", MonthDay: 1, Zone: "UTC"},
		"every hour":                                  {Every: 60},
		"every 45 minutes":                            {Every: 45},
		"every 6 hours":                               {Every: 360},
	} {
		x, err := w.Tidy()
		if err != nil || x.String() != want {
			t.Errorf("%q, %v; want %q", x, err, want)
		}
	}
}

func TestStore(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2027, 1, 1, 8, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	s := Open(dir, clock)
	daily := When{At: "09:00", Zone: "UTC"}
	a, err := s.Put(Schedule{Agent: "web", Message: "  Run the tests and tell me what broke, then look at the open issues\nand more ", When: daily})
	if err != nil || a.ID != "s-1" || a.Name != "Run the tests and tell me what broke, then look…" || !a.Next.Equal(now.Add(time.Hour)) {
		t.Fatalf("%+v, %v", a, err)
	}
	b, err := s.Put(Schedule{Agent: "web/report", Name: "Report", Message: "Report.", When: When{Every: 30}})
	if err != nil {
		t.Fatal(err)
	}
	if l, _ := s.List(); len(l) != 2 || l[0].ID != b.ID {
		t.Errorf("the next one isn't first: %+v", l)
	}
	for _, x := range []Schedule{{Agent: "web", When: daily}, {Message: "x", When: daily}, {Agent: "web", Message: "x"}, {ID: "s-9", Agent: "web", Message: "x", When: daily}, {Agent: "web", Message: "x", Name: strings.Repeat("n", 81), When: daily}} {
		if _, err := s.Put(x); err == nil {
			t.Errorf("took %+v", x)
		}
	}
	// A change of its words keeps its time; one of its time begins anew.
	now = now.Add(10 * time.Minute)
	b.Message = "Report briefly."
	if x, err := s.Put(b); err != nil || !x.Next.Equal(b.Next) {
		t.Errorf("%+v, %v", x, err)
	}
	b.When.Every = 60
	if x, err := s.Put(b); err != nil || !x.Next.Equal(now.Add(time.Hour)) {
		t.Errorf("%+v, %v", x, err)
	}
	if x, err := s.Pause(a.ID, true); err != nil || !x.Paused {
		t.Errorf("%+v, %v", x, err)
	}
	// As the next daemon has it; a number isn't used twice.
	s = Open(dir, clock)
	if _, err := s.Delete(b.ID); err != nil {
		t.Fatal(err)
	}
	s = Open(dir, clock)
	c, err := s.Put(Schedule{Agent: "web", Message: "x", When: daily})
	if l, _ := s.List(); err != nil || c.ID != "s-3" || len(l) != 2 || l[1].ID != a.ID || !l[1].Paused {
		t.Errorf("%+v, %v; %+v", c, err, l)
	}
	now = now.Add(48 * time.Hour)
	if x, err := s.Pause(a.ID, false); err != nil || x.Paused || !x.Next.After(now) {
		t.Errorf("it would catch up on what it was paused for: %+v, %v", x, err)
	}
	if _, err := s.Get("s-2"); err != ErrNone {
		t.Error(err)
	}

	// A file that can't be read is never written over.
	p := filepath.Join(dir, File)
	for _, bad := range []string{"{", `{"schedules":[{"id":"s-1","agent":"web","when":{"every_minutes":1}}]}`} {
		if err := os.WriteFile(p, []byte(bad), 0o600); err != nil {
			t.Fatal(err)
		}
		s = Open(dir, clock)
		if _, err := s.List(); err == nil {
			t.Error("no word of it")
		}
		if _, err := s.Put(Schedule{Agent: "web", Message: "x", When: daily}); err == nil {
			t.Error("it was written over")
		}
		if b, _ := os.ReadFile(p); string(b) != bad {
			t.Errorf("now %s", b)
		}
	}
}

func TestRuns(t *testing.T) {
	var x Schedule
	x.Add(Run{Task: "t-1", How: Running})
	for range 30 {
		x.Add(Run{How: Skipped})
	}
	if len(x.Runs) != 2 || x.Open() == nil || x.Open().Task != "t-1" {
		t.Fatalf("%+v", x.Runs)
	}
	for range 30 {
		x.Add(Run{How: Done})
	}
	if len(x.Runs) != keepRuns || x.Open() == nil {
		t.Errorf("the one under way was let go: %+v", x.Runs)
	}
}
