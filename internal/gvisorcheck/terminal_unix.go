//go:build !windows

package gvisorcheck

import (
	"bytes"
	"fmt"
	"os/exec"
	"time"

	"github.com/creack/pty"
)

// onTerminal runs cmd on a terminal of that size, waits until it showed all
// of first, then types each line's first string and waits for its second.
// The program has to end by itself after the last.
func onTerminal(cmd *exec.Cmd, rows, cols uint16, first []string, then [][2]string) error {
	f, err := pty.StartWithSize(cmd, &pty.Winsize{Rows: rows, Cols: cols})
	if err != nil {
		return err
	}
	defer f.Close()
	read := make(chan []byte)
	go func() {
		defer close(read)
		for {
			b := make([]byte, 4096)
			n, err := f.Read(b)
			if n > 0 {
				read <- b[:n]
			}
			if err != nil {
				return
			}
		}
	}()
	var got []byte
	until := func(want string) error {
		late := time.After(10 * time.Second)
		for !bytes.Contains(got, []byte(want)) {
			select {
			case b, ok := <-read:
				if !ok {
					return fmt.Errorf("it said %.300q, without %q", got, want)
				}
				got = append(got, b...)
			case <-late:
				_ = cmd.Process.Kill()
				return fmt.Errorf("it said %.300q, without %q", got, want)
			}
		}
		return nil
	}
	defer func() {
		go func() {
			for range read { // so that it can end
			}
		}()
		_ = cmd.Wait()
	}()
	for _, w := range first {
		if err := until(w); err != nil {
			return err
		}
	}
	for _, l := range then {
		time.Sleep(100 * time.Millisecond)
		if _, err := f.WriteString(l[0]); err != nil {
			return err
		}
		if err := until(l[1]); err != nil {
			return err
		}
	}
	late := time.AfterFunc(10*time.Second, func() { _ = cmd.Process.Kill() })
	defer late.Stop()
	return nil
}
