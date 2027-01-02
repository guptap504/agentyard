package disk

import (
	"errors"
	"io/fs"
	"runtime"
	"time"
)

// How often, and how long apart, Gone tries: about 5 s in all.
var (
	tries = 20
	apart = 250 * time.Millisecond
)

// Gone calls remove (os.RemoveAll of a folder) until it's done. A program of
// the folder's that has just been ended, or one it left working in the
// background, may put a file there while it's being emptied, or hold one a
// moment longer on Windows. What may not be deleted isn't tried again, but
// for there: Windows says that of a file in use too.
func Gone(remove func() error) error {
	err := remove()
	for n := 1; err != nil && n < tries && (runtime.GOOS == "windows" || !errors.Is(err, fs.ErrPermission)); n++ {
		time.Sleep(apart)
		err = remove()
	}
	return err
}
