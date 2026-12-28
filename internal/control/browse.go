package control

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"time"

	"github.com/guptap504/agentyard/internal/crash"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/wire"
)

// Agents' browsing, for the app that has the browser (a Browser daemon only):
//   - MethodBrowse: {} → {}, and then a "browse" notification (BrowseNews)
//     for each call of an agent's, until the connection closes.
//   - MethodBrowsed: wire.BrowseAnswer → {}: what came of one.
const (
	MethodBrowse  = "browse"
	MethodBrowsed = "browsed"
)

// BrowseNews is a call to do, or the id of one that nobody waits for now.
type BrowseNews struct {
	Call   *wire.BrowseCall `json:"call,omitempty"`
	Cancel string           `json:"cancel,omitempty"`
}

// Browser is a daemon that gives an app its agents' browsing.
type Browser interface {
	BrowseIn(send func(BrowseNews) error) (stop func())
	Browsed(a wire.BrowseAnswer) error
}

func handleBrowse(ctx context.Context, d Daemon, m *wire.Message, w *wire.Writer) (any, error) {
	b, ok := d.(Browser)
	if !ok {
		return nil, fmt.Errorf("unknown method %s", m.Method)
	}
	if m.Method == MethodBrowsed {
		var a wire.BrowseAnswer
		if err := m.DecodeParams(&a); err != nil {
			return nil, err
		}
		return struct{}{}, b.Browsed(a)
	}
	stop := b.BrowseIn(func(x BrowseNews) error {
		n, err := wire.NewNotification(MethodBrowse, x)
		if err != nil {
			return err
		}
		return w.Send(n)
	})
	context.AfterFunc(ctx, stop)
	return struct{}{}, nil
}

// Browse does agents' browsing with do, each call in a goroutine of its own,
// until ctx ends or the daemon goes away. progress.ErrUnsupported: an older
// daemon, which has none.
func (c *Client) Browse(ctx context.Context, do func(context.Context, wire.BrowseCall) wire.BrowseAnswer) error {
	conn, err := c.conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer context.AfterFunc(ctx, func() { conn.Close() })()
	req, err := wire.NewRequest(1, MethodBrowse, struct{}{})
	if err != nil {
		return err
	}
	if err := wire.NewWriter(conn).Send(req); err != nil {
		return err
	}
	stops := map[string]context.CancelFunc{} // this goroutine's
	r := wire.NewReader(conn)
	for {
		m, err := r.Next()
		if err != nil {
			if _, ok := errors.AsType[*wire.LineError](err); ok {
				continue
			}
			if ctx.Err() == nil && !errors.Is(err, net.ErrClosed) {
				return errors.New("the agentyard daemon went away")
			}
			return ctx.Err()
		}
		var n BrowseNews
		switch {
		case m.IsResponse() && m.Error != nil:
			if strings.HasPrefix(m.Error.Message, "unknown method") {
				return progress.ErrUnsupported
			}
			return errors.New(m.Error.Message)
		case m.IsResponse() || m.Method != MethodBrowse || m.DecodeParams(&n) != nil:
		case n.Call != nil:
			call := *n.Call
			one, stop := context.WithCancel(ctx)
			stops[call.ID] = stop
			crash.Go(func() {
				defer stop()
				a := do(one, call)
				a.ID = call.ID
				tell, end := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
				defer end()
				_ = c.call(tell, MethodBrowsed, a, nil)
			})
		case stops[n.Cancel] != nil:
			stops[n.Cancel]()
			delete(stops, n.Cancel)
		}
	}
}
