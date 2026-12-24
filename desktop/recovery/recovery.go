// Package recovery keeps copies of text that isn't saved, for when the app
// ends without asking: a crash, a kill, the power. Each open file with
// changes has one, in a folder of the app's own that only the user can read,
// written soon after they stop typing and every few seconds while they do. It
// goes as the text is saved or given up; those still there at the next start
// are what was lost (Store.Left).
//
// The text may hold secrets: it goes nowhere else, and into no error.
package recovery

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/guptap504/agentyard/internal/atomicfile"
	"github.com/guptap504/agentyard/internal/crash"
)

// Copy is a file's unsaved text.
type Copy struct {
	ID   string `json:"-"`
	Size int64  `json:"-"` // of its file

	Agent string `json:"agent"`
	Path  string `json:"path"` // in the agent's project
	// Base is the Hash of the text on disk that the changes were made to, ""
	// for a file that was gone.
	Base string    `json:"base"`
	At   time.Time `json:"at"`
	Text []byte    `json:"text"` // base64: any bytes come back as they were
}

// Hash names a text, to tell later whether another is the same.
func Hash(text string) string {
	h := sha256.Sum256([]byte(text))
	return hex.EncodeToString(h[:])
}

// Limits of a Store. Copies are written again whole, so a file's is that of
// one people edit by hand.
type Limits struct {
	Soon, Late time.Duration // after the last edit, and after the first not written yet
	File       int           // a text's bytes
	Total      int64         // all of the files'
	Count      int
	Age        time.Duration
}

var limits = Limits{Soon: time.Second, Late: 5 * time.Second, File: 16 << 20, Total: 128 << 20, Count: 200, Age: 30 * 24 * time.Hour}

const suffix = ".json"

// damaged ends the name of a file that was a copy: cut short by a disk that
// was full or failed, changed by someone, or a later version's. It stays a
// while, for what's in it.
const damaged = ".damaged"

// ours are the names of the files here (rand.Text's), damaged ones too, and atomicfile's before
// they have it.
var ours = regexp.MustCompile(`^([A-Z2-7]{26}\.(json|damaged)|\.[A-Z2-7]{26}\.json\.tmp-[0-9a-f]+)$`)

// Store is the folder. Only one app has it: the app runs once per folder.
type Store struct {
	dir string
	Limits
	// Failed hears that a copy of an agent's file couldn't be written, on any
	// goroutine, and with a nil error once it could again; nil hears nothing. Set it before the first Draft.
	Failed func(agent, path string, err error)

	// Damaged are the files Left found that hold no copy it can read.
	Damaged []string

	mu    sync.Mutex
	sizes map[string]int64 // the files there, by ID
}

// Open is the store in the app's folder. "" keeps nothing.
func Open(dir string) *Store {
	s := &Store{Limits: limits, sizes: map[string]int64{}}
	if dir != "" {
		s.dir = filepath.Join(dir, "recovery")
	}
	return s
}

func (s *Store) file(id string) string { return filepath.Join(s.dir, id+suffix) }

// Left reads what an earlier run of the app left, the newest first. Those too
// old go, and the oldest beyond the limits; what can't be read is put
// aside (Damaged). Call it before the first Draft.
func (s *Store) Left() []Copy {
	if s.dir == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	// Another program's folder, by a link, isn't one to delete in or write to.
	if fi, err := os.Lstat(s.dir); err == nil && !fi.IsDir() {
		_ = os.Rename(s.dir, s.dir+".old")
	}
	entries, _ := os.ReadDir(s.dir)
	var out []Copy
	for _, e := range entries {
		id, ok := strings.CutSuffix(e.Name(), suffix)
		info, err := e.Info()
		if err != nil || !info.Mode().IsRegular() || !ours.MatchString(e.Name()) {
			continue
		}
		var c Copy
		if ok && info.Size() <= s.Total {
			var b []byte
			if b, err = os.ReadFile(s.file(id)); err != nil {
				continue // it may be readable the next time
			}
			ok = json.Unmarshal(b, &c) == nil && c.Agent != "" && c.Path != ""
		}
		if strings.HasSuffix(e.Name(), damaged) && time.Since(info.ModTime()) < s.Age {
			continue
		}
		if name, was := strings.CutSuffix(e.Name(), suffix); was && !ok && info.Size() > 0 {
			to := filepath.Join(s.dir, name+damaged)
			if os.Rename(filepath.Join(s.dir, e.Name()), to) == nil {
				s.Damaged = append(s.Damaged, to)
			}
			continue
		}
		if !ok || time.Since(c.At) > s.Age { // a write that was cut off, too
			os.Remove(filepath.Join(s.dir, e.Name()))
			continue
		}
		c.ID, c.Size = id, info.Size()
		out = append(out, c)
	}
	slices.SortFunc(out, func(a, b Copy) int { return b.At.Compare(a.At) })
	total := int64(0)
	for i, c := range out {
		if total += c.Size; i >= s.Count || total > s.Total {
			for _, x := range out[i:] {
				os.Remove(s.file(x.ID))
			}
			out = out[:i]
			break
		}
		s.sizes[c.ID] = c.Size
	}
	return out
}

// Drop deletes a copy.
func (s *Store) Drop(id string) error {
	if s.dir == "" || id == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.sizes, id)
	if err := os.Remove(s.file(id)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func (s *Store) write(id string, c Copy) error {
	if len(c.Text) > s.File {
		return fmt.Errorf("it's larger than %d MB", s.File>>20)
	}
	b, err := json.Marshal(c)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	total := int64(len(b))
	for other, n := range s.sizes {
		if other != id {
			total += n
		}
	}
	if _, has := s.sizes[id]; total > s.Total || !has && len(s.sizes) >= s.Count {
		return errors.New("there are too many of them")
	}
	if err := atomicfile.Write(s.file(id), b, 0o600); err != nil {
		return err
	}
	s.sizes[id] = int64(len(b))
	return nil
}

// Draft is the copy of one open file. The zero of its methods' work is
// theirs: they return at once, but for Flush and Drop, which wait for a write
// under way.
type Draft struct {
	s *Store

	mu    sync.Mutex // the fields'
	id    string
	next  func() Copy // what's to write, nil for nothing
	first time.Time   // when the first of what's to write came
	timer *time.Timer
	told  bool // Failed heard of it

	writing sync.Mutex // held as the file changes; before mu
}

// Draft starts one, which has no file until its first Put.
func (s *Store) Draft() *Draft { return &Draft{s: s} }

// Adopt makes a copy that was left the draft's own, which it writes over and
// drops: nothing is lost in between.
func (d *Draft) Adopt(id string) {
	d.writing.Lock()
	defer d.writing.Unlock()
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.id != "" && d.id != id {
		_ = d.s.Drop(d.id)
	}
	d.id = id
}

// Put has the file's text now, as get gives it (on another goroutine),
// written soon.
func (d *Draft) Put(get func() Copy) {
	if d.s.dir == "" {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	now := time.Now()
	if d.next == nil {
		d.first = now
	}
	d.next = get
	wait := min(d.s.Soon, max(0, d.s.Late-now.Sub(d.first)))
	if d.timer == nil {
		d.timer = crash.AfterFunc(wait, d.Flush)
		return
	}
	d.timer.Reset(wait)
}

// Flush writes what waits, now.
func (d *Draft) Flush() {
	d.writing.Lock()
	defer d.writing.Unlock()
	d.mu.Lock()
	get, id := d.next, d.id
	d.next = nil
	if get != nil && id == "" {
		id = rand.Text()
		d.id = id
	}
	d.mu.Unlock()
	if get == nil {
		return
	}
	c := get()
	c.At = time.Now()
	err := d.s.write(id, c)
	d.mu.Lock()
	tell := (err != nil) != d.told
	d.told = err != nil
	d.mu.Unlock()
	if tell && d.s.Failed != nil {
		d.s.Failed(c.Agent, c.Path, err)
	}
}

// Drop deletes the copy: the text was saved, or given up.
func (d *Draft) Drop() {
	d.mu.Lock()
	idle := d.next == nil && d.id == ""
	d.next = nil
	d.mu.Unlock()
	if idle {
		return
	}
	d.writing.Lock()
	defer d.writing.Unlock()
	d.mu.Lock()
	id := d.id
	d.id, d.told = "", false
	d.mu.Unlock()
	_ = d.s.Drop(id)
}
