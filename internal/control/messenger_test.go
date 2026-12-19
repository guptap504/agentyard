package control

import (
	"context"
	"errors"
	"net"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/guptap504/agentyard/internal/registry"
	"github.com/guptap504/agentyard/internal/wire"
)

// messengerDaemon has the task list's own calls.
type messengerDaemon struct {
	fakeDaemon
	sent []string
}

func (d *messengerDaemon) TaskDetail(id string) (wire.Task, error) {
	if id != "t-1" {
		return wire.Task{}, errors.New("no task " + id)
	}
	return wire.Task{TaskID: "t-1", Message: strings.Repeat("long ", 50), Summary: "done", Created: "2026-12-19T10:00:00Z"}, nil
}

func (d *messengerDaemon) Forget(ids []string) ([]string, []string) {
	if len(ids) == 0 {
		return []string{"t-1", "t-2"}, nil
	}
	return nil, []string{ids[0] + " is still working"}
}

func (d *messengerDaemon) SendFromUser(to, message string) (wire.Task, error) {
	d.sent = append(d.sent, to+": "+message)
	return wire.Task{TaskID: "t-3", From: "the user", To: to, Status: wire.TaskSubmitted}, nil
}

func TestMessengerCalls(t *testing.T) {
	dir, err := os.MkdirTemp("", "smc")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	ln, err := net.Listen("unix", SocketPath(dir))
	if err != nil {
		t.Fatal(err)
	}
	d := &messengerDaemon{fakeDaemon: fakeDaemon{live: map[string]registry.Live{}}}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go Serve(ctx, ln, d)
	c, err := Dial(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	if task, err := c.Task(ctx, "t-1"); err != nil || len(task.Message) != 250 || task.Created == "" {
		t.Fatalf("task: %+v %v", task, err)
	}
	if _, err := c.Task(ctx, "t-9"); err == nil || !strings.Contains(err.Error(), "no task t-9") {
		t.Fatalf("missing task: %v", err)
	}
	if r, err := c.Forget(ctx, nil); err != nil || !slices.Equal(r.Removed, []string{"t-1", "t-2"}) {
		t.Fatalf("forget all: %+v %v", r, err)
	}
	if r, err := c.Forget(ctx, []string{"t-5"}); err != nil || len(r.Removed) != 0 || len(r.Kept) != 1 {
		t.Fatalf("forget one: %+v %v", r, err)
	}
	if task, err := c.Send(ctx, "backend", "hi"); err != nil || task.TaskID != "t-3" || !slices.Equal(d.sent, []string{"backend: hi"}) {
		t.Fatalf("send: %+v %v %v", task, err, d.sent)
	}
}

// A daemon from before the task list's calls says so.
func TestMessengerCallsOnAnOlderDaemon(t *testing.T) {
	_, dir := serve(t)
	c, err := Dial(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Send(context.Background(), "backend", "hi"); err == nil || !strings.Contains(err.Error(), "unknown method send") {
		t.Fatalf("send to an older daemon: %v", err)
	}
}
