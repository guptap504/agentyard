package matrix

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/unix"

	"github.com/guptap504/agentyard/internal/rexhome"
)

const confinedVar = "AGENTYARD_MATRIX_CONFINED"

// confine starts this process anew so that it and all it starts can write,
// make, rename and delete only in the test's folders (Landlock, which needs no
// administrator). It comes back only with an error, or where
// there is no folder to make a world in.
func confine() error {
	const writes = unix.LANDLOCK_ACCESS_FS_WRITE_FILE | unix.LANDLOCK_ACCESS_FS_TRUNCATE
	const all = writes | unix.LANDLOCK_ACCESS_FS_REFER | unix.LANDLOCK_ACCESS_FS_REMOVE_DIR | unix.LANDLOCK_ACCESS_FS_REMOVE_FILE |
		unix.LANDLOCK_ACCESS_FS_MAKE_BLOCK | unix.LANDLOCK_ACCESS_FS_MAKE_CHAR | unix.LANDLOCK_ACCESS_FS_MAKE_DIR | unix.LANDLOCK_ACCESS_FS_MAKE_FIFO |
		unix.LANDLOCK_ACCESS_FS_MAKE_REG | unix.LANDLOCK_ACCESS_FS_MAKE_SOCK | unix.LANDLOCK_ACCESS_FS_MAKE_SYM
	runtime.LockOSThread() // the limits are this thread's, and those of what it becomes
	defer runtime.UnlockOSThread()
	handled := uint64(all)
	rules, _, e := syscall.Syscall(unix.SYS_LANDLOCK_CREATE_RULESET, uintptr(unsafe.Pointer(&handled)), unsafe.Sizeof(handled), 0)
	if e != 0 {
		return fmt.Errorf("this kernel has no Landlock: %w", e)
	}
	allow := func(at string, access uint64) error {
		fd, err := unix.Open(at, unix.O_PATH|unix.O_CLOEXEC, 0)
		if err != nil {
			return fmt.Errorf("%s: %w", at, err)
		}
		defer unix.Close(fd)
		var b [12]byte // struct landlock_path_beneath_attr, which is packed
		*(*uint64)(unsafe.Pointer(&b[0])) = access
		*(*int32)(unsafe.Pointer(&b[8])) = int32(fd)
		if _, _, e := syscall.Syscall6(unix.SYS_LANDLOCK_ADD_RULE, rules, 1, uintptr(unsafe.Pointer(&b[0])), 0, 0, 0); e != 0 {
			return fmt.Errorf("%s: %w", at, e)
		}
		return nil
	}
	dirs := []string{os.Getenv("AGENTYARD_MATRIX_DIR"), os.Getenv("AGENTYARD_MATRIX_RES")}
	for _, a := range os.Args {
		if log, ok := strings.CutPrefix(a, "-test.testlogfile="); ok { // go test's own
			dirs = append(dirs, filepath.Dir(log))
		}
	}
	if dirs[0] == "" {
		return nil // no world is made without it
	}
	if home, err := ownHome(); err != nil || filepath.Clean(dirs[0]) == filepath.Clean(home) {
		return errors.Join(err, fmt.Errorf("%s is the account's own home", dirs[0]))
	}
	for _, d := range dirs {
		if d == "" {
			continue
		}
		if err := errors.Join(os.MkdirAll(d, 0o700), allow(d, all)); err != nil {
			return err
		}
	}
	// Rex keeps a server's start lock here whatever XDG_RUNTIME_DIR says, in a
	// folder named after its address: only that of the test's own server.
	if run := fmt.Sprintf("/run/user/%d", os.Getuid()); exists(run) {
		at, err := filepath.EvalSymlinks(os.Getenv("AGENTYARD_MATRIX_DIR"))
		if err != nil {
			return err
		}
		lock := filepath.Join(run, "rex", "servers", fmt.Sprintf("%x", sha256.Sum256([]byte(rexhome.Addr(filepath.Join(at, "m"))))))
		if err := errors.Join(os.MkdirAll(lock, 0o700), allow(lock, all)); err != nil {
			return err
		}
	}
	for _, f := range []string{"/dev/null", "/dev/zero", "/dev/full", "/dev/tty", "/dev/ptmx", "/dev/pts"} {
		if err := allow(f, writes); err != nil {
			return err
		}
	}
	if err := unix.Prctl(unix.PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0); err != nil {
		return err
	}
	if _, _, e := syscall.Syscall(unix.SYS_LANDLOCK_RESTRICT_SELF, rules, 0, 0); e != 0 {
		return e
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	own := filepath.Join(dirs[0], "c") // this process's own home: it runs Rex's client, which writes there
	env := slices.DeleteFunc(os.Environ(), func(v string) bool { return strings.HasPrefix(v, "XDG_") })
	env = append(env, confinedVar+"=1", "HOME="+own, "TMPDIR="+filepath.Join(own, "tmp"))
	if err := os.MkdirAll(filepath.Join(own, "tmp"), 0o700); err != nil {
		return err
	}
	return syscall.Exec(self, os.Args, env)
}

func isConfined() bool { return os.Getenv(confinedVar) != "" }

// confinedNow proves it: making a file in the account's own home, or where
// anybody may write, is refused. It names the folders it tried.
func confinedNow() ([]string, error) {
	home, err := ownHome()
	if err != nil {
		return nil, err
	}
	closed := []string{home, "/tmp", "/var/tmp", "/dev/shm"}
	return closed, mustNotWrite(closed...)
}

// programOf is a process's program: a command line may give only its name.
func programOf(pid int, command string) string {
	if at, err := os.Readlink(fmt.Sprintf("/proc/%d/exe", pid)); err == nil {
		return at
	}
	return command
}

// ownHome is the account's own home, whatever HOME says.
func ownHome() (string, error) {
	u, err := user.LookupId(strconv.Itoa(os.Getuid()))
	if err != nil {
		return "", err
	}
	return u.HomeDir, nil
}
