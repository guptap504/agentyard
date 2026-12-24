// Package canvas is an agent's canvas: one Excalidraw scene per agent,
// kept as a plain .excalidraw file in its state dir, that the user draws on
// in the app and the agent reads and writes through its MCP tools.
//
// The file is the only state. The app and the broker each read it, change
// it and write it back under a lock file, and merge element by element the
// way Excalidraw's own collaboration does (reconcileElements): the higher
// version wins, and on a tie the lower versionNonce. Deleted elements stay
// in the file (isDeleted, with their version bumped) so that a deletion
// wins over an older copy of the element, as in Excalidraw.
package canvas

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"math/rand/v2"
	"os"
	"slices"
	"sort"
	"time"

	"github.com/guptap504/agentyard/internal/atomicfile"
	"github.com/guptap504/agentyard/internal/flock"
)

// File is the scene's file name in the agent's state dir.
const File = "canvas.excalidraw"

// lockFile serialises read-merge-write between the app and the broker
// (host processes only: host and guest don't share file locks).
const lockFile = ".canvas.lock"

// Limits on what is read or written: the state dir is the guest's to
// write, so the file may be anything.
const (
	MaxBytes    = 8 << 20
	MaxElements = 5000
)

// Element is one Excalidraw element, kept as decoded JSON so that fields
// this package doesn't know (new Excalidraw versions, customData) survive
// a round trip.
type Element map[string]any

func (e Element) str(k string) string {
	s, _ := e[k].(string)
	return s
}

func (e Element) num(k string) float64 {
	switch v := e[k].(type) {
	case float64:
		return v
	case int:
		return float64(v)
	case int64:
		return float64(v)
	case json.Number:
		f, _ := v.Float64()
		return f
	}
	return 0
}

// ID is the element's id.
func (e Element) ID() string { return e.str("id") }

// Type is the element's type (rectangle, text, arrow…).
func (e Element) Type() string { return e.str("type") }

// Version is Excalidraw's per-element version, bumped on every change.
func (e Element) Version() int64 { return int64(e.num("version")) }

// Nonce is the element's versionNonce, the tie-break between edits of the
// same version.
func (e Element) Nonce() int64 { return int64(e.num("versionNonce")) }

// Deleted reports whether the element is a tombstone.
func (e Element) Deleted() bool { b, _ := e["isDeleted"].(bool); return b }

// Scene is a .excalidraw file.
type Scene struct {
	Type     string         `json:"type"`
	Version  int            `json:"version"`
	Source   string         `json:"source"`
	Elements []Element      `json:"elements"`
	AppState map[string]any `json:"appState,omitempty"`
	Files    map[string]any `json:"files,omitempty"`
}

// New is an empty scene.
func New() *Scene {
	return &Scene{Type: "excalidraw", Version: 2, Source: "agentyard", Elements: []Element{},
		AppState: map[string]any{"viewBackgroundColor": "#ffffff", "gridSize": nil}, Files: map[string]any{}}
}

// ErrBroken is a canvas file that holds no scene.
var ErrBroken = errors.New("the canvas's file is broken")

// Parse reads a .excalidraw file's contents.
func Parse(data []byte) (*Scene, error) {
	if len(data) > MaxBytes {
		return nil, fmt.Errorf("%w: %d bytes, more than the %d it may be", ErrBroken, len(data), MaxBytes)
	}
	s := New()
	if err := json.Unmarshal(data, s); err != nil {
		return nil, fmt.Errorf("%w, it isn't an Excalidraw scene: %v", ErrBroken, err)
	}
	if s.Type != "excalidraw" {
		return nil, fmt.Errorf("%w, it isn't an Excalidraw scene (type %q)", ErrBroken, s.Type)
	}
	if len(s.Elements) > MaxElements {
		return nil, fmt.Errorf("%w: %d elements, more than the %d it may have", ErrBroken, len(s.Elements), MaxElements)
	}
	s.Elements = slices.DeleteFunc(s.Elements, func(e Element) bool { return e == nil || e.ID() == "" })
	if s.Elements == nil {
		s.Elements = []Element{}
	}
	return s, nil
}

// Marshal is the scene as a .excalidraw file.
func (s *Scene) Marshal() ([]byte, error) { return json.MarshalIndent(s, "", "  ") }

// SceneVersion is the sum of the element versions, deleted ones included:
// Excalidraw's getSceneVersion. Any change to any element changes it.
func (s *Scene) SceneVersion() int64 {
	var v int64
	for _, e := range s.Elements {
		v += e.Version()
	}
	return v
}

// byID indexes the elements, deleted ones included.
func (s *Scene) byID() map[string]Element {
	m := make(map[string]Element, len(s.Elements))
	for _, e := range s.Elements {
		m[e.ID()] = e
	}
	return m
}

// Get is the live (not deleted) element with this id.
func (s *Scene) Get(id string) (Element, bool) {
	for _, e := range s.Elements {
		if e.ID() == id && !e.Deleted() {
			return e, true
		}
	}
	return nil, false
}

// Live are the elements that aren't deleted, in z-order.
func (s *Scene) Live() []Element {
	out := make([]Element, 0, len(s.Elements))
	for _, e := range s.Elements {
		if !e.Deleted() {
			out = append(out, e)
		}
	}
	return out
}

// wins reports whether a should replace b: Excalidraw's rule (higher
// version, then lower versionNonce).
func wins(a, b Element) bool {
	if a.Version() != b.Version() {
		return a.Version() > b.Version()
	}
	return a.Nonce() < b.Nonce()
}

// Merge folds incoming into cur, element by element: each id keeps the
// copy that wins (Excalidraw's reconcileElements rule), so merging the
// same two scenes either way round gives the same elements. Order follows
// the elements' fractional index where they have one; an element without
// one stays after the element before it.
func Merge(cur, incoming []Element) []Element {
	out := make([]Element, 0, len(cur)+len(incoming))
	at := map[string]int{}
	for _, e := range cur {
		if i, ok := at[e.ID()]; ok {
			if wins(e, out[i]) {
				out[i] = e
			}
			continue
		}
		at[e.ID()] = len(out)
		out = append(out, e)
	}
	for _, e := range incoming {
		if i, ok := at[e.ID()]; ok {
			if wins(e, out[i]) {
				out[i] = e
			}
			continue
		}
		at[e.ID()] = len(out)
		out = append(out, e)
	}
	return orderByIndex(out)
}

// orderByIndex sorts by fractional index (Excalidraw's keys sort as plain
// strings: their digits are 0-9A-Za-z in ASCII order). An element with no
// index takes the key of the one before it, so it keeps its place.
func orderByIndex(els []Element) []Element {
	type keyed struct {
		e   Element
		key string
		pos int
	}
	ks := make([]keyed, len(els))
	prev := ""
	for i, e := range els {
		k := e.str("index")
		if k == "" {
			k = prev
		}
		prev = k
		ks[i] = keyed{e, k, i}
	}
	sort.SliceStable(ks, func(i, j int) bool { return ks[i].key < ks[j].key })
	out := make([]Element, len(els))
	for i, k := range ks {
		out[i] = k.e
	}
	return out
}

// Load reads the agent's canvas from its state dir: an empty scene if it
// has none yet.
func Load(dir string) (*Scene, error) {
	root, err := openRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	return read(root)
}

func read(root *os.Root) (*Scene, error) {
	if fi, err := root.Lstat(File); err == nil && fi.Mode().IsRegular() && fi.Size() > MaxBytes {
		return nil, fmt.Errorf("%w: %d bytes, more than the %d it may be", ErrBroken, fi.Size(), MaxBytes)
	}
	data, ok, err := atomicfile.ReadRegular(root, File)
	if err != nil {
		return nil, err
	}
	if !ok {
		return New(), nil
	}
	return Parse(data)
}

// Stat is the canvas file's size and change time, to watch it cheaply
// (zero if there's none).
func Stat(dir string) (size int64, mod time.Time) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return 0, time.Time{}
	}
	defer root.Close()
	fi, err := root.Lstat(File)
	if err != nil || !fi.Mode().IsRegular() {
		return 0, time.Time{}
	}
	return fi.Size(), fi.ModTime()
}

// lockWait is how long Update waits for the other writer's lock.
var lockWait = 3 * time.Second

// Update reads the canvas, lets fn change it, and writes it back if fn
// returns nil, all under the lock file, so the app's and the broker's
// writes never undo each other. It returns the scene as written.
func Update(dir string, fn func(*Scene) error) (*Scene, error) {
	root, err := openRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	deadline := time.Now().Add(lockWait)
	// Two writers creating the lock file at once can see ENOENT on darwin
	// (os.Root's create path): try again.
	var lf *os.File
	for {
		if lf, err = root.OpenFile(lockFile, os.O_RDWR|os.O_CREATE, 0o600); err == nil || time.Now().After(deadline) {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if err != nil {
		return nil, err
	}
	defer lf.Close()
	for {
		if err = flock.TryLock(lf); err == nil {
			break
		}
		if time.Now().After(deadline) {
			return nil, errors.New("the canvas is locked by another writer: try again")
		}
		time.Sleep(10 * time.Millisecond)
	}
	defer flock.Unlock(lf)
	s, err := read(root)
	if errors.Is(err, ErrBroken) {
		// Nobody can draw on it again: put it aside, whole, so that what's
		// drawn now is kept too.
		aside := fmt.Sprintf("canvas-broken-%s.excalidraw", time.Now().UTC().Format("20060102-150405.000"))
		if err := root.Rename(File, aside); err != nil {
			return nil, err
		}
		s, err = New(), nil
	}
	if err != nil {
		return nil, err
	}
	if err := fn(s); err != nil {
		return nil, err
	}
	s.fit()
	if len(s.Elements) > MaxElements {
		return nil, fmt.Errorf("the canvas would have %d elements, more than the %d it may have", len(s.Elements), MaxElements)
	}
	data, err := s.Marshal()
	if err != nil {
		return nil, err
	}
	if len(data) > MaxBytes && s.prune(time.Time{}) {
		if data, err = s.Marshal(); err != nil {
			return nil, err
		}
	}
	if len(data) > MaxBytes {
		return nil, fmt.Errorf("the canvas would be %d bytes, more than the %d it may be", len(data), MaxBytes)
	}
	return s, atomicfile.WriteIn(root, File, data, 0o600)
}

// keepDeleted is how long a deleted element stays for sure, as Excalidraw
// keeps it.
const keepDeleted = 24 * time.Hour

// fit makes room in a scene with too many elements: the deleted ones go,
// the old first. Without it a canvas drawn on for long enough took no
// change any more, and erasing only added to it.
func (s *Scene) fit() {
	if len(s.Elements) > MaxElements {
		s.prune(time.Now().Add(-keepDeleted))
	}
	if len(s.Elements) > MaxElements {
		s.prune(time.Time{})
	}
}

// prune forgets the elements deleted before then (zero: every deleted one)
// and the pictures nothing shows any more. It says whether it did any.
func (s *Scene) prune(then time.Time) bool {
	n, files := len(s.Elements), len(s.Files)
	s.Elements = slices.DeleteFunc(s.Elements, func(e Element) bool {
		return e.Deleted() && (then.IsZero() || int64(e.num("updated")) < then.UnixMilli())
	})
	used := map[string]bool{}
	for _, e := range s.Elements {
		used[e.str("fileId")] = true
	}
	maps.DeleteFunc(s.Files, func(id string, _ any) bool { return !used[id] })
	return len(s.Elements) < n || len(s.Files) < files
}

func openRoot(dir string) (*os.Root, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return nil, err
	}
	return os.OpenRoot(dir)
}

// nonce is a new versionNonce or seed (Excalidraw uses 31-bit integers).
func nonce() int64 { return rand.Int64N(1<<31-1) + 1 }
