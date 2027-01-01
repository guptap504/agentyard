// Package schedule keeps the tasks an agent is given again and again: a
// message, who gets it, and when (When). Each machine keeps its own agents',
// in schedules.json in its agentyard folder; the broker sends them.
package schedule

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	_ "time/tzdata" // Windows has no zones of its own that Go reads
)

// The least and most minutes between two runs of Every.
const (
	MinEvery = 5
	MaxEvery = 7 * 24 * 60
)

// When is how often: every so many minutes, or at a time of day, on some
// days of the week or one of the month.
type When struct {
	Every    int            `json:"every_minutes,omitempty"`
	At       string         `json:"at,omitempty"`        // 24-hour, as 09:00
	Days     []time.Weekday `json:"days,omitempty"`      // 0 is Sunday; none: every day
	MonthDay int            `json:"month_day,omitempty"` // 1 to 31: that day, or the month's last
	// Zone is the time zone At is in, by its IANA name. "": the machine's.
	Zone string `json:"zone,omitempty"`
}

// Tidy checks it, and puts its days in order.
func (w When) Tidy() (When, error) {
	if w.Every != 0 {
		switch {
		case w.At != "" || len(w.Days) > 0 || w.MonthDay != 0:
			return w, errors.New("it's either every so many minutes or at a time of day, not both")
		case w.Every < MinEvery:
			return w, fmt.Errorf("it can run every %d minutes at the most often", MinEvery)
		case w.Every > MaxEvery:
			return w, errors.New("for more than a week between runs, choose a time and a day")
		}
		w.Zone = ""
		return w, nil
	}
	if w.At == "" {
		return w, errors.New("say when it runs: a time of day, or every so many minutes")
	}
	t, err := time.Parse("15:04", w.At)
	if err != nil {
		return w, fmt.Errorf("%q isn't a time of day: write it as 09:00 or 17:30", w.At)
	}
	w.At = t.Format("15:04")
	if w.MonthDay < 0 || w.MonthDay > 31 {
		return w, fmt.Errorf("a month has no day %d", w.MonthDay)
	}
	if w.MonthDay > 0 && len(w.Days) > 0 {
		return w, errors.New("choose days of the week or a day of the month, not both")
	}
	for _, d := range w.Days {
		if d < time.Sunday || d > time.Saturday {
			return w, fmt.Errorf("%d isn't a day of the week: 0 is Sunday, 6 is Saturday", d)
		}
	}
	days := slices.Clone(w.Days)
	slices.Sort(days)
	if days = slices.Compact(days); len(days) == 7 {
		days = nil
	}
	w.Days = days
	if w.Zone == "Local" {
		w.Zone = ""
	}
	if _, err := time.LoadLocation(w.Zone); err != nil || strings.ContainsAny(w.Zone, `\`) {
		return w, fmt.Errorf("there's no time zone %q", w.Zone)
	}
	return w, nil
}

func (w When) location() *time.Location {
	if w.Zone != "" {
		if l, err := time.LoadLocation(w.Zone); err == nil {
			return l
		}
	}
	return time.Local
}

// Next is the first run after now. It has no monotonic clock, which stands
// still while a computer sleeps.
func (w When) Next(now time.Time) time.Time {
	now = now.Round(0)
	if w.Every > 0 {
		return now.Add(time.Duration(w.Every) * time.Minute)
	}
	at, err := time.Parse("15:04", w.At)
	if err != nil {
		return time.Time{}
	}
	here := now.In(w.location())
	for i := range 64 { // the same day of the month is at most 62 days away
		y, m, d := here.Date()
		day := time.Date(y, m, d+i, at.Hour(), at.Minute(), 0, 0, here.Location())
		if w.on(y, m, d+i) && day.After(now) {
			return day
		}
	}
	return time.Time{}
}

// on reports whether it runs on that day. It goes by noon: a zone may have no
// midnight, or no At, on the day its clocks change.
func (w When) on(y int, m time.Month, d int) bool {
	day := time.Date(y, m, d, 12, 0, 0, 0, time.UTC)
	if w.MonthDay > 0 {
		last := time.Date(day.Year(), day.Month()+1, 0, 12, 0, 0, 0, time.UTC).Day()
		return day.Day() == min(w.MonthDay, last)
	}
	return len(w.Days) == 0 || slices.Contains(w.Days, day.Weekday())
}

var week = []time.Weekday{time.Monday, time.Tuesday, time.Wednesday, time.Thursday, time.Friday, time.Saturday, time.Sunday}

// String is it in words: "every weekday at 09:00".
func (w When) String() string {
	if w.Every > 0 {
		switch {
		case w.Every == 60:
			return "every hour"
		case w.Every == 24*60:
			return "every 24 hours"
		case w.Every%60 == 0:
			return fmt.Sprintf("every %d hours", w.Every/60)
		}
		return fmt.Sprintf("every %d minutes", w.Every)
	}
	var out string
	switch {
	case w.MonthDay > 0:
		out = "on day " + fmt.Sprint(w.MonthDay) + " of every month"
	case len(w.Days) == 0:
		out = "every day"
	case slices.Equal(w.Days, []time.Weekday{1, 2, 3, 4, 5}):
		out = "every weekday"
	case slices.Equal(w.Days, []time.Weekday{0, 6}):
		out = "every Saturday and Sunday"
	default:
		var names []string
		for _, d := range week {
			if slices.Contains(w.Days, d) {
				names = append(names, d.String())
			}
		}
		out = "every " + names[0]
		if n := len(names); n > 1 {
			out = "every " + strings.Join(names[:n-1], ", ") + " and " + names[n-1]
		}
	}
	out += " at " + w.At
	if w.Zone != "" {
		out += " (" + w.Zone + ")"
	}
	return out
}
