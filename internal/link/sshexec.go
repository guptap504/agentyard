// Running ssh: SSHCommand runs the system ssh with stdio it can use on
// every OS.
//
// Windows' ssh.exe (Win32-OpenSSH) does its own asynchronous I/O on its
// standard handles, and on an anonymous pipe (what os.Pipe and exec.Cmd
// make) it stops: it prints the command's output and never exits, or it
// sends nothing at all. On pipes opened for overlapped I/O it works. So
// on Windows each of ssh's pipes here is a named pipe whose end in ssh is
// overlapped; elsewhere it's os.Pipe.

package link

import (
	"context"
	"io"
	"os"
	"os/exec"
	"sync"
	"time"

	"github.com/guptap504/agentyard/internal/sys"
)

// SSHPipe is os.Pipe for a child process's stdio: the end ssh gets works
// with Windows' ssh.exe. childReads says which way the data goes: true
// for its stdin (it reads child, we write ours), false for its stdout or
// stderr (it writes child, we read ours). Close child once the process
// has started.
func SSHPipe(childReads bool) (ours, child *os.File, err error) {
	return sshPipe(childReads)
}

// SSHCommand is exec.CommandContext(ctx, "ssh", args...), by internal/sys's
// rule: hidden from the desktop when this process has no console (the app
// on Windows would otherwise show a console window for it).
func SSHCommand(ctx context.Context, args ...string) *exec.Cmd {
	return sys.CommandContext(ctx, "ssh", args...)
}

// SCPCommand is SSHCommand for scp: Windows' sshd is reliable for files only
// through its sftp server (PowerShell there loses a stream on stdin).
func SCPCommand(ctx context.Context, args ...string) *exec.Cmd {
	return sys.CommandContext(ctx, "scp", args...)
}

// RunSSH is cmd.Run with cmd's readers and writers carried over SSHPipes.
func RunSSH(cmd *exec.Cmd) error {
	wait, err := StartSSH(cmd)
	if err != nil {
		return err
	}
	return wait()
}

// StartSSH is cmd.Start with cmd's Stdin, Stdout and Stderr that aren't
// files (an io.Reader or io.Writer) carried over SSHPipes. wait is
// cmd.Wait, which also waits for that copying; once the process has
// exited, it waits at most a second more for the output, as
// exec.Cmd.WaitDelay would (a mux master ssh starts can hold stderr open).
func StartSSH(cmd *exec.Cmd) (wait func() error, err error) {
	var (
		closeAfterStart []*os.File
		closeOnFail     []*os.File
		copies          sync.WaitGroup
		outputs         []func()
	)
	fail := func(err error) (func() error, error) {
		for _, f := range append(closeAfterStart, closeOnFail...) {
			f.Close()
		}
		return nil, err
	}
	if r := cmd.Stdin; r != nil {
		if _, isFile := r.(*os.File); !isFile {
			ours, child, err := SSHPipe(true)
			if err != nil {
				return fail(err)
			}
			cmd.Stdin = child
			closeAfterStart = append(closeAfterStart, child)
			closeOnFail = append(closeOnFail, ours)
			outputs = append(outputs, func() {
				go func() { io.Copy(ours, r); ours.Close() }()
			})
		}
	}
	// One writer for both (as CombinedOutput sets) gets one pipe.
	shared := cmd.Stdout != nil && cmd.Stderr == cmd.Stdout
	for _, w := range []*io.Writer{&cmd.Stdout, &cmd.Stderr} {
		if *w == nil || (shared && w == &cmd.Stderr) {
			continue
		}
		if _, isFile := (*w).(*os.File); isFile {
			continue
		}
		ours, child, err := SSHPipe(false)
		if err != nil {
			return fail(err)
		}
		dst := *w
		*w = child
		closeAfterStart = append(closeAfterStart, child)
		closeOnFail = append(closeOnFail, ours)
		outputs = append(outputs, func() {
			copies.Add(1)
			go func() { defer copies.Done(); io.Copy(dst, ours); ours.Close() }()
		})
	}
	if shared {
		cmd.Stderr = cmd.Stdout
	}
	if err := cmd.Start(); err != nil {
		return fail(err)
	}
	for _, f := range closeAfterStart {
		f.Close()
	}
	for _, f := range outputs {
		f()
	}
	return func() error {
		err := cmd.Wait()
		done := make(chan struct{})
		go func() { copies.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(time.Second):
		}
		return err
	}, nil
}
