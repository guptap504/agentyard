package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
)

// rexCLI makes the project's extra windows (`windows:` in the spec). The
// agent window itself goes through the broker's Rex driver.
type rexCLI struct{ server string }

func (r *rexCLI) run(ctx context.Context, stdin []byte, args ...string) ([]byte, error) {
	var g []string
	if r.server != "" {
		g = append(g, "-S", r.server)
	}
	g = append(g, "--autostart=false")
	cmd := exec.CommandContext(ctx, "rex", append(g, args...)...)
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("rex %s: %v: %s", strings.Join(args[:min(len(args), 3)], " "), err, strings.TrimSpace(errb.String()))
	}
	return out.Bytes(), nil
}

// windows lists a session's window labels.
func (r *rexCLI) windows(ctx context.Context, sessionID string) ([]string, error) {
	in, _ := json.Marshal(map[string]string{"session_id": sessionID})
	out, err := r.run(ctx, in, "api", "call", "session.view", "-")
	if err != nil {
		return nil, err
	}
	var v struct {
		Windows []struct {
			Label string `json:"label"`
		} `json:"windows"`
	}
	if err := json.Unmarshal(out, &v); err != nil {
		return nil, fmt.Errorf("rex session.view: %w", err)
	}
	var labels []string
	for _, w := range v.Windows {
		labels = append(labels, w.Label)
	}
	return labels, nil
}

// newWindow adds a host window in the project folder; an empty command is
// a shell.
func (r *rexCLI) newWindow(ctx context.Context, sessionID, label, dir string, command []string) error {
	args := []string{"window", "new", "-s", sessionID, label, "--focus=false"}
	if dir != "" {
		args = append(args, "--cwd", dir)
	}
	if len(command) > 0 {
		args = append(append(args, "--"), command...)
	}
	_, err := r.run(ctx, nil, args...)
	return err
}

func flock(f *os.File) error { return syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) }
