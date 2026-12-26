package kit

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// NextFrame's function runs once, after a frame that it asks for; from a
// handler too, which nothing ends.
func TestNextFrame(t *testing.T) {
	ran, sizes := 0, []float32{}
	var box ui.Element
	high := ui.NewSignal(float32(10))
	tt := ui.NewTester(func() {
		box = ui.Box().Style(s.Width(10), s.Dynamic(func() s.Attr { return s.Height(high.Get()) }))
		ui.ButtonBase().Label("Go").Style(s.Size(40, 40)).OnClick(func() {
			high.Set(40)
			NextFrame(func() {
				ran++
				sizes = append(sizes, box.Bounds().H)
			})
		})
	}, 200, 200)
	defer tt.Close()
	tt.Frame()
	if err := tt.Click("Go"); err != nil {
		t.Fatal(err)
	}
	if !tt.FrameRequested() && ran == 0 {
		t.Error("no frame is asked for")
	}
	for range 5 {
		tt.Frame()
	}
	if ran != 1 || len(sizes) != 1 || sizes[0] != 40 {
		t.Errorf("it ran %d times and saw a height of %v, not once with 40", ran, sizes)
	}
	if tt.FrameRequested() {
		t.Error("it goes on asking for frames")
	}
}

// ui.AfterFrame runs after every frame: nothing of the app's calls it but
// App.TakeFocus, which ends itself and is made in views. The rest is
// NextFrame's.
func TestAfterFrameIsNextFrames(t *testing.T) {
	root := filepath.Join("..", "..") // desktop
	allowed := filepath.Join("ui", "app", "app.go")
	seen := 0
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		rel, _ := filepath.Rel(root, path)
		switch {
		case err != nil:
			return err
		case d.IsDir() && (rel == "third_party" || d.Name() == "node_modules" || d.Name() == "built"):
			return filepath.SkipDir
		case d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go"):
			return nil
		}
		src, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		seen++
		if n := strings.Count(string(src), "ui.AfterFrame("); n > 0 && rel != allowed {
			t.Errorf("%s calls ui.AfterFrame, which runs after every frame, and for good from a handler: kit.NextFrame runs once, App.TakeFocus gives the keyboard", rel)
		} else if rel == allowed && n != 1 {
			t.Errorf("%s calls ui.AfterFrame %d times, not once (TakeFocus)", rel, n)
		}
		return nil
	})
	if err != nil || seen < 100 {
		t.Fatalf("read %d files: %v", seen, err)
	}
}
