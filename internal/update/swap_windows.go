package update

import (
	"fmt"
	"os"
	"path/filepath"
)

// swap moves root's entries into old and staged's into root, one by one:
// Windows can't rename a folder whose program runs, but it can move the
// running program's file.
func swap(root, staged, old string) error {
	if err := os.Mkdir(old, 0o755); err != nil {
		return err
	}
	cur, err := os.ReadDir(root)
	if err != nil {
		return err
	}
	var moved []string
	back := func() {
		for _, n := range moved {
			os.Rename(filepath.Join(old, n), filepath.Join(root, n))
		}
	}
	for _, e := range cur {
		if err := os.Rename(filepath.Join(root, e.Name()), filepath.Join(old, e.Name())); err != nil {
			back()
			return fmt.Errorf("moving %s aside: %w", e.Name(), err)
		}
		moved = append(moved, e.Name())
	}
	next, err := os.ReadDir(staged)
	if err != nil {
		back()
		return err
	}
	for i, e := range next {
		if err := os.Rename(filepath.Join(staged, e.Name()), filepath.Join(root, e.Name())); err != nil {
			for _, d := range next[:i] {
				os.Rename(filepath.Join(root, d.Name()), filepath.Join(staged, d.Name()))
			}
			back()
			return fmt.Errorf("putting %s in place: %w", e.Name(), err)
		}
	}
	os.Remove(staged)
	return nil
}
