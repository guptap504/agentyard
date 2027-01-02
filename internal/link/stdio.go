package link

import (
	"context"
	"fmt"
	"io"
	"net"
	"path/filepath"
	"sync"
	"time"

	"github.com/guptap504/agentyard/internal/wire"
)

// SocketPath is the daemon's link endpoint: a socket of its own, apart
// from the control socket, that `agentyard link --stdio` pumps into.
func SocketPath(dir string) string { return filepath.Join(dir, "agentyardd-link.sock") }

// ExitNoDaemon is `link --stdio`'s exit code when no daemon answers.
const ExitNoDaemon = 3

// Stdio is `agentyard link --stdio`, what sshd runs on this host for the
// dialing daemon: a stateless byte pump between stdin/stdout and the
// local daemon's link socket. A dropped link ends only the pump, never a
// task.
//
// It writes a leading newline first, so a login shell's banner with no
// newline of its own can't run into the first message. With no daemon it
// prints one link_error line and returns ExitNoDaemon; autostart, if set,
// is tried first (and the socket waited for).
func Stdio(ctx context.Context, dir string, in io.Reader, out io.Writer, autostart func(ctx context.Context) error) int {
	if _, err := out.Write([]byte("\n")); err != nil {
		return 1
	}
	sock := SocketPath(dir)
	c, err := net.Dial("unix", sock)
	if err != nil && autostart != nil {
		if aerr := autostart(ctx); aerr != nil {
			err = fmt.Errorf("%v; starting one failed: %v", err, aerr)
		} else {
			deadline := time.Now().Add(15 * time.Second)
			for {
				if c, err = net.Dial("unix", sock); err == nil || time.Now().After(deadline) {
					break
				}
				time.Sleep(100 * time.Millisecond)
			}
		}
	}
	if err != nil {
		n, _ := wire.NewNotification(methodLinkError, LinkErrorParams{Message: "no agentyard daemon on this host (" + err.Error() + ")"})
		_ = wire.NewWriter(out).Send(n)
		return ExitNoDaemon
	}
	defer c.Close()
	var once sync.Once
	done := make(chan struct{})
	end := func() { once.Do(func() { close(done) }) }
	go func() {
		io.Copy(c, in) // stdin closed: the dialer went away
		if uc, ok := c.(*net.UnixConn); ok {
			uc.CloseWrite()
		}
		end()
	}()
	go func() {
		io.Copy(out, c) // the daemon closed the session
		end()
	}()
	select {
	case <-done:
	case <-ctx.Done():
	}
	return 0
}
