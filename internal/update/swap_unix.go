//go:build !windows

package update

import (
	"fmt"
	"os"
)

// swap renames root to old and staged to root: the running app keeps its
// open files, and the next launch runs the new one.
func swap(root, staged, old string) error {
	if err := os.Rename(root, old); err != nil {
		return fmt.Errorf("moving the current app aside: %w", err)
	}
	if err := os.Rename(staged, root); err != nil {
		if rerr := os.Rename(old, root); rerr != nil {
			return fmt.Errorf("putting the update in place: %v; and putting the old app back: %v (it's at %s)", err, rerr, old)
		}
		return fmt.Errorf("putting the update in place: %w", err)
	}
	return nil
}
