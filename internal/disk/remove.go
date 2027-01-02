package disk

import (
	"errors"
	"io/fs"
	"os"
	"runtime"
	"time"
)

// How often, and how long apart, Gone tries: about 5 s in all.
var (
	tries = 20
	apart = 250 * time.Millisecond
)

// Going ends the name of a folder that's being deleted.
const Going = "~deleting"

// Gone deletes a folder whose programs may still be writing to it: one that
// has just been ended, or one that it left working in the background, which
// may be at it for minutes. Such a folder gets another name, so that what
// they write has nowhere to go. On Windows one may hold a file a moment
// longer.
func Gone(dir string) error { return gone(files{os.RemoveAll, os.Rename}, dir) }

// GoneIn is Gone for a folder in r, by its path there.
func GoneIn(r *os.Root, dir string) error { return gone(files{r.RemoveAll, r.Rename}, dir) }

type files struct {
	remove func(string) error
	rename func(from, to string) error
}

// gone tries until it's deleted. What may not be deleted isn't tried again,
// but on Windows, which says that of a file in use too.
func gone(f files, dir string) error {
	err, renamed := f.remove(dir), false
	for n := 1; err != nil && n < tries && (runtime.GOOS == "windows" || !errors.Is(err, fs.ErrPermission)); n++ {
		// Windows renames no folder with a file in it open, which may be for a
		// moment only.
		if to := dir + Going; !renamed && f.remove(to) == nil && f.rename(dir, to) == nil {
			dir, renamed = to, true
		} else {
			time.Sleep(apart)
		}
		err = f.remove(dir)
	}
	return err
}
