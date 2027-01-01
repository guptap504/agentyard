package schedule

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/guptap504/agentyard/internal/sys"
)

// File is the file's name in agentyard's folder.
const File = "schedules.json"

// Limits.
const (
	Max        = 200
	maxName    = 80
	maxMessage = 64 << 10
	keepRuns   = 10
	// GiveUp is how many runs fail in a row before it's paused.
	GiveUp = 3
)

// Schedule is one.
type Schedule struct {
	ID      string `json:"id"`
	Agent   string `json:"agent"` // who gets it: web, or web/report
	Name    string `json:"name"`
	Message string `json:"message"`
	When    When   `json:"when"`
	// By is the agent that asked for it, "" for the user.
	By      string    `json:"by,omitempty"`
	Created time.Time `json:"created"`
	Next    time.Time `json:"next"`
	// Paused: it doesn't run. Why says so when it's agentyard that paused it,
	// not the user.
	Paused bool   `json:"paused,omitempty"`
	Why    string `json:"why,omitempty"`
	Failed int    `json:"failed,omitempty"` // runs that failed, since one that didn't
	Runs   []Run  `json:"runs,omitempty"`   // the newest first
}

// How a run is going, or went.
const (
	Running = "running"
	Done    = "done"
	Failed  = "failed"
	Skipped = "skipped" // the one before was still under way
	Ended   = "ended"   // cancelled, or nobody knows
)

// Run is one of its runs.
type Run struct {
	At   time.Time `json:"at"`
	Task string    `json:"task,omitempty"`
	How  string    `json:"how"`
	Note string    `json:"note,omitempty"`
}

// Open is the run that's under way, nil for none.
func (s *Schedule) Open() *Run {
	for i := range s.Runs {
		if s.Runs[i].How == Running {
			return &s.Runs[i]
		}
	}
	return nil
}

// Add puts a run first. A later skip takes the place of the one before, or a
// long run would push out all that matters.
func (s *Schedule) Add(r Run) {
	if r.How == Skipped && len(s.Runs) > 0 && s.Runs[0].How == Skipped {
		s.Runs[0] = r
		return
	}
	s.Runs = append([]Run{r}, s.Runs...)
	if len(s.Runs) > keepRuns {
		i := len(s.Runs) - 1
		if s.Runs[i].How == Running { // it has still to be heard of
			i--
		}
		s.Runs = slices.Delete(s.Runs, i, i+1)
	}
}

// ErrNone is a schedule that isn't there (any more).
var ErrNone = errors.New("there's no such scheduled task: it may have been deleted")

// Store is the schedules of a machine. All its methods may be called at once.
type Store struct {
	path string
	now  func() time.Time

	mu   sync.Mutex
	all  []Schedule
	last int   // the last number given out
	err  error // the file can't be read: nothing is written over it
}

type file struct {
	Last      int        `json:"last"`
	Schedules []Schedule `json:"schedules"`
}

// Open reads the schedules in home.
func Open(home string, now func() time.Time) *Store {
	s := &Store{path: filepath.Join(home, File), now: now}
	b, err := os.ReadFile(s.path)
	if errors.Is(err, fs.ErrNotExist) {
		return s
	}
	var f file
	if err == nil {
		err = json.Unmarshal(b, &f)
	}
	if err != nil {
		s.err = fmt.Errorf("the scheduled tasks can't be read (%s): %w. Repair the file or move it away, then restart agentyard's background process", s.path, err)
		return s
	}
	s.last = f.Last
	for _, x := range f.Schedules {
		w, err := x.When.Tidy()
		if x.ID == "" || err != nil {
			s.err = fmt.Errorf("the scheduled tasks can't be read (%s): %s: %v", s.path, x.ID, err)
			s.all = nil
			return s
		}
		if x.When = w; w.Every == 0 && x.Next.After(now()) || x.Next.IsZero() {
			x.Next = w.Next(now()) // the machine may have another time zone by now
		}
		s.all = append(s.all, x)
	}
	return s
}

// Carry is a schedules file as a backup of the settings has it: without the
// runs, and counted anew from when it's read. It fails for one that isn't
// right, and gives nil where there are none.
func Carry(raw []byte) ([]byte, error) {
	var f file
	if err := json.Unmarshal(raw, &f); err != nil {
		return nil, err
	}
	if len(f.Schedules) == 0 {
		return nil, nil
	}
	if len(f.Schedules) > Max {
		return nil, errors.New("there are too many scheduled tasks in it")
	}
	seen := map[int]bool{}
	for i, x := range f.Schedules {
		n, err := strconv.Atoi(strings.TrimPrefix(x.ID, "s-"))
		if err != nil || n < 1 || x.ID != "s-"+strconv.Itoa(n) || seen[n] {
			return nil, fmt.Errorf("%q isn't the id of a scheduled task, or there are two of it", x.ID)
		}
		seen[n], f.Last = true, max(f.Last, n)
		if x, err = x.Check(); err != nil {
			return nil, fmt.Errorf("%s: %w", x.ID, err)
		}
		x.Next, x.Failed, x.Runs = time.Time{}, 0, nil
		f.Schedules[i] = x
	}
	b, err := json.MarshalIndent(f, "", "  ")
	return append(b, '\n'), err
}

// List is all of them, the next to run first and the paused last.
func (s *Store) List() ([]Schedule, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Schedule, len(s.all))
	for i, x := range s.all {
		out[i] = x.clone()
	}
	Sort(out)
	return out, s.err
}

// Sort puts the next to run first, and the paused last.
func Sort(l []Schedule) {
	slices.SortStableFunc(l, func(a, b Schedule) int {
		if a.Paused != b.Paused {
			if a.Paused {
				return 1
			}
			return -1
		}
		if a.Paused {
			return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
		}
		return a.Next.Compare(b.Next)
	})
}

func (s Schedule) clone() Schedule {
	s.Runs = slices.Clone(s.Runs)
	s.When.Days = slices.Clone(s.When.Days)
	return s
}

// Get is one.
func (s *Store) Get(id string) (Schedule, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if i := s.index(id); i >= 0 {
		return s.all[i].clone(), nil
	}
	return Schedule{}, or(s.err, ErrNone)
}

func (s *Store) index(id string) int {
	return slices.IndexFunc(s.all, func(x Schedule) bool { return x.ID == id })
}

// Check is what the user or an agent wrote of one, tidied.
func (s Schedule) Check() (Schedule, error) {
	s.Message = strings.TrimSpace(s.Message)
	s.Name = strings.Join(strings.Fields(s.Name), " ")
	if s.Message == "" {
		return s, errors.New("say what it should do each time")
	}
	if len(s.Message) > maxMessage {
		return s, errors.New("the message is too long: put it in a file of the project and say where it is")
	}
	if s.Name == "" {
		s.Name = firstWords(s.Message)
	}
	if utf8.RuneCountInString(s.Name) > maxName {
		return s, fmt.Errorf("the name is too long: %d characters at most", maxName)
	}
	if s.Agent == "" {
		return s, errors.New("say which agent does it")
	}
	var err error
	s.When, err = s.When.Tidy()
	return s, err
}

func firstWords(text string) string {
	line, _, _ := strings.Cut(text, "\n")
	line = strings.Join(strings.Fields(line), " ")
	const most = 48
	if utf8.RuneCountInString(line) <= most {
		return line
	}
	cut := string([]rune(line)[:most])
	if i := strings.LastIndexByte(cut, ' '); i > most/2 {
		cut = cut[:i]
	}
	return cut + "…"
}

// Put adds x, or with an ID changes that one: who, what, its name and when.
// Its next run is counted from now if when changed.
func (s *Store) Put(x Schedule) (Schedule, error) {
	x, err := x.Check()
	if err != nil {
		return x, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return x, s.err
	}
	now := s.now().Round(0)
	all := slices.Clone(s.all)
	if x.ID != "" {
		i := s.index(x.ID)
		if i < 0 {
			return x, ErrNone
		}
		old := all[i].clone()
		if !equal(old.When, x.When) {
			old.Next = x.When.Next(now)
		}
		if old.Why != "" && old.Agent != x.Agent {
			old.Paused, old.Why, old.Failed, old.Next = false, "", 0, x.When.Next(now) // what was wrong was its agent
		}
		old.Agent, old.Name, old.Message, old.When = x.Agent, x.Name, x.Message, x.When
		all[i] = old
		return old.clone(), s.save(all, s.last)
	}
	if len(all) >= Max {
		return x, fmt.Errorf("there are %d scheduled tasks already, as many as there can be: delete one first", Max)
	}
	x = Schedule{ID: "s-" + strconv.Itoa(s.last+1), Agent: x.Agent, Name: x.Name, Message: x.Message, When: x.When, By: x.By, Created: now, Next: x.When.Next(now)}
	return x.clone(), s.save(append(all, x), s.last+1)
}

func equal(a, b When) bool {
	return a.Every == b.Every && a.At == b.At && a.MonthDay == b.MonthDay && a.Zone == b.Zone && slices.Equal(a.Days, b.Days)
}

// Change changes one in place. What f changes stays so even if the file can't
// be written, which the error says: a run must not happen twice for that.
func (s *Store) Change(id string, f func(x *Schedule)) (Schedule, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := s.index(id)
	if i < 0 {
		return Schedule{}, or(s.err, ErrNone)
	}
	all := slices.Clone(s.all)
	x := all[i].clone()
	f(&x)
	all[i] = x
	err := s.save(all, s.last)
	s.all = all
	return x.clone(), err
}

// Pause stops it from running, or has it run again, from now.
func (s *Store) Pause(id string, on bool) (Schedule, error) {
	return s.Change(id, func(x *Schedule) {
		if x.Paused == on {
			return
		}
		x.Paused, x.Why = on, ""
		if !on {
			x.Failed, x.Next = 0, x.When.Next(s.now())
		}
	})
}

// Delete deletes one.
func (s *Store) Delete(id string) (Schedule, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := s.index(id)
	if i < 0 {
		return Schedule{}, or(s.err, ErrNone)
	}
	x := s.all[i]
	return x, s.save(slices.Delete(slices.Clone(s.all), i, i+1), s.last)
}

// save writes them, and takes them over once they're written. Callers hold mu.
func (s *Store) save(all []Schedule, last int) error {
	if s.err != nil {
		return s.err
	}
	b, err := json.MarshalIndent(file{last, all}, "", "  ")
	if err != nil {
		return err
	}
	if err := sys.WriteAtomic(s.path, append(b, '\n'), 0o600); err != nil {
		return fmt.Errorf("saving the scheduled tasks: %w", err)
	}
	s.all, s.last = all, last
	return nil
}

func or(a, b error) error {
	if a != nil {
		return a
	}
	return b
}

// Busy reports whether any is due at now, or has a run under way: if not,
// there's nothing to do for them.
func (s *Store) Busy(now time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.err == nil && slices.ContainsFunc(s.all, func(x Schedule) bool {
		return !x.Paused && !x.Next.After(now) || x.Open() != nil
	})
}
