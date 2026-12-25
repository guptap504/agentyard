// Package auto drives the real app over the automation socket of an
// end-to-end build (go build -tags e2e; MYGO_AUTOMATION=<socket>), as a
// person's hands and eyes: what's on screen, clicks and keys.
package auto

import (
	"bufio"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"slices"
	"sync"
	"time"
)

// Node is an element on screen.
type Node struct {
	ID, Parent  string
	Role        string
	Label       string
	Value       string
	Description string
	States      []string
	Actions     []string
	Bounds      struct{ X, Y, Width, Height float64 }
}

func (n Node) Is(state string) bool { return slices.Contains(n.States, state) }

// Client is a connection to the app.
type Client struct {
	mu sync.Mutex
	c  net.Conn
	r  *bufio.Reader
	// Slow is the app's longest answer.
	Slow time.Duration
}

// Dial reaches the app at its socket.
func Dial(socket string) (*Client, error) {
	c, err := net.Dial("unix", socket)
	if err != nil {
		return nil, err
	}
	return &Client{c: c, r: bufio.NewReaderSize(c, 1<<20)}, nil
}

func (c *Client) Close() error { return c.c.Close() }

// Refused is an answer that says no: what was pressed went away, mostly.
type Refused string

func (r Refused) Error() string { return string(r) }

// Call asks the app, which answers on its main thread: no answer is a hang.
func (c *Client) Call(method string, params, out any) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	b, err := json.Marshal(map[string]any{"id": 1, "method": method, "params": params})
	if err != nil {
		return err
	}
	start := time.Now()
	_ = c.c.SetDeadline(start.Add(30 * time.Second))
	if _, err := c.c.Write(append(b, '\n')); err != nil {
		return fmt.Errorf("the app is gone: %w", err)
	}
	line, err := c.r.ReadBytes('\n')
	if err != nil {
		return fmt.Errorf("the app is gone, or hangs, at %s after %v: %w", method, time.Since(start), err)
	}
	if method != "idle" {
		c.Slow = max(c.Slow, time.Since(start))
	}
	var a struct {
		Result json.RawMessage
		Error  *struct{ Code, Message string }
	}
	if err := json.Unmarshal(line, &a); err != nil {
		return err
	}
	if a.Error != nil {
		return Refused(a.Error.Code + ": " + a.Error.Message)
	}
	if out != nil {
		return json.Unmarshal(a.Result, out)
	}
	return nil
}

// Tree is everything in the window, on screen or scrolled out of it.
func (c *Client) Tree() ([]Node, error) {
	var t struct{ Nodes []Node }
	err := c.Call("tree", map[string]any{"window": 0}, &t)
	return t.Nodes, err
}

// Input sends events as the system would.
func (c *Client) Input(evs ...map[string]any) error {
	return c.Call("input", map[string]any{"window": 0, "events": evs}, nil)
}

// Key presses a key, such as "CmdOrCtrl+K".
func (c *Client) Key(k string) error { return c.Input(map[string]any{"type": "key", "key": k}) }

// Act does an element's own action.
func (c *Client) Act(id, action, text string) error {
	return c.Call("act", map[string]any{"window": 0, "id": id, "action": action, "text": text}, nil)
}

// Idle waits until the window has settled, or for long.
func (c *Client) Idle(long time.Duration) {
	_ = c.Call("idle", map[string]any{"window": 0, "timeout": long.Milliseconds()}, nil)
}

// Picture writes the window to a PNG file.
func (c *Client) Picture(file string) error {
	var p struct{ PNG string }
	if err := c.Call("capture", map[string]any{"window": 0}, &p); err != nil {
		return err
	}
	b, err := base64.StdEncoding.DecodeString(p.PNG)
	if err != nil {
		return err
	}
	return os.WriteFile(file, b, 0o600)
}
