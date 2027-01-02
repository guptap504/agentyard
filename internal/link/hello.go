package link

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"time"

	"github.com/guptap504/agentyard/internal/bus"
	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/listen"
	"github.com/guptap504/agentyard/internal/wire"
)

// maxHello is the longest line of the opening; maxNoise how many lines of
// something else may come before it.
const (
	maxHello = 64 << 10
	maxNoise = 1000
)

// lines reads the opening's lines. What follows them stays in br, which it
// reads through: that's the message server's.
func lines(r io.Reader) (*bufio.Reader, *wire.Reader) {
	br := bufio.NewReaderSize(r, maxHello)
	return br, wire.NewReaderSize(br, maxHello)
}

// dialOnce links to p and holds the session until it ends. It returns how
// long it was up.
func (m *Manager) dialOnce(ctx context.Context, p *peer) (time.Duration, error) {
	m.mu.Lock()
	cfg := p.cfg
	m.mu.Unlock()
	conn, err := m.o.Dial(ctx, cfg)
	if err != nil {
		return 0, err
	}
	s, err := m.open(ctx, p, cfg, conn)
	if err != nil {
		return 0, err
	}
	<-s.ctx.Done()
	return time.Since(s.opened), nil
}

// open does the dialer's part of the opening.
// Is it linked already, it only shows that it can dial, and there's none.
func (m *Manager) open(ctx context.Context, p *peer, cfg config.Host, conn Conn) (s *session, err error) {
	heard := &counter{r: conn}
	br, in := lines(heard)
	wired := newWired(conn, br)
	ctx, cancel := context.WithTimeoutCause(ctx, m.o.HelloTimeout, fmt.Errorf("no hello answer from %s within %s", p.name, m.o.HelloTimeout))
	defer cancel()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	defer func() {
		if err == nil {
			return
		}
		if s != nil {
			s.close(err)
		}
		wired.Close()
		if ctx.Err() != nil {
			err = context.Cause(ctx)
		}
	}()

	id := randHex(8) // so that nothing else can pass for its answer
	h := hello{Proto: Proto, HostID: m.hostID, Name: cmp.Or(cfg.As, m.o.Self()), As: p.name, Computer: m.o.ID(), Linked: m.live(p) != nil, Build: m.o.Build}
	if req, err := wire.NewRequest(id, methodHello, h); err != nil {
		return nil, err
	} else if err := wire.NewWriter(wired).Send(req); err != nil {
		return nil, err
	}
	w, err := readWelcome(in, asJSON(id), p.name, conn)
	if err != nil {
		return nil, err
	}
	switch {
	case w.HostID == m.hostID:
		return nil, fmt.Errorf("%s is this agentyard home (same host id): hosts.%s points back at this machine", p.name, p.name)
	case w.Proto != Proto:
		return nil, fmt.Errorf("%s speaks link protocol %d, and this agentyard %d: run the same agentyard version on both", p.name, w.Proto, Proto)
	case !bus.ValidID(w.HostID):
		return nil, fmt.Errorf("%s says it's %q, which can't be a host id", p.name, w.HostID)
	case h.Linked:
		m.reached(p, w.HostID)
		return nil, errLinked
	}

	nc, err := bus.Dial(wired, m.hostID, w.Ticket)
	if err != nil {
		return nil, fmt.Errorf("%s's message server: %w", p.name, err)
	}
	s = m.newSession(p.name, w.HostID, w.Build, nc, &heard.n, func() { wired.Close(); nc.Close() })
	s.dialed = true
	go func() {
		<-wired.gone
		s.close(wired.cause)
	}()
	if err := m.listen(s); err != nil {
		return s, err
	}
	// It takes the link for up with this, and we with its answer.
	if _, err := s.call(ctx, methodUp, struct{}{}); err != nil {
		if err = refusal(p.name, err); errors.Is(err, errLinked) {
			m.reached(p, w.HostID)
		}
		return s, err
	}
	return s, m.register(p, s)
}

// refusal is err, said by name.
func refusal(name string, err error) error {
	if we, ok := errors.AsType[*wire.Error](err); ok {
		if we.Code == codeLinked {
			return errLinked
		}
		return fmt.Errorf("%s refused the link: %s", name, we.Message)
	}
	return err
}

// errLinked is a link that isn't needed: the other one dialled too, and its
// link is the one that stays.
var errLinked = errors.New("linked already")

// readWelcome waits for the answer to our hello, past what the other end's
// login shell prints.
func readWelcome(in *wire.Reader, id json.RawMessage, name string, conn Conn) (w welcome, err error) {
	noise := 0
	for {
		msg, err := in.Next()
		if le := (*wire.LineError)(nil); errors.As(err, &le) {
			if noise++; noise > maxNoise {
				conn.Close()
				return w, noiseError(name, noise)
			}
			continue
		}
		switch {
		case err != nil:
			conn.Close()
			if why := conn.Why(); why != "" {
				return w, errors.New(why)
			}
			if noise > 0 {
				return w, noiseError(name, noise)
			}
			if errors.Is(err, io.EOF) {
				err = errGone
			}
			return w, err
		case msg.Method == methodLinkError:
			var p LinkErrorParams
			_ = msg.DecodeParams(&p)
			return w, fmt.Errorf("%s: %s", name, p.Message)
		case !msg.IsResponse() || !bytes.Equal(msg.ID, id):
			continue
		case msg.Error != nil:
			return w, refusal(name, msg.Error)
		}
		return w, msg.DecodeResult(&w)
	}
}

var errGone = errors.New("the other end closed the link")

func noiseError(name string, n int) error {
	return fmt.Errorf("%s answers, but not as agentyard does (%d lines of something else): does its shell's startup file print or start something? ssh there with the command true prints nothing when it's right", name, n)
}

// meet takes note of a connection that hasn't said hello, to be closed when
// the link stops.
func (m *Manager) meet(c io.Closer) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.over {
		m.strangers[c] = true
	}
	return !m.over
}

func (m *Manager) met(c io.Closer) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.strangers, c)
}

// Serve takes the links other hosts open (through `agentyard link --stdio`
// on this host) until ctx ends.
func (m *Manager) Serve(ctx context.Context, ln net.Listener) {
	go func() { <-ctx.Done(); ln.Close() }()
	for {
		c, err := listen.Next(ln)
		if err != nil {
			return
		}
		m.Accept(c)
	}
}

// Accept runs a session another host opens over c.
func (m *Manager) Accept(c io.ReadWriteCloser) {
	go func() {
		if err := m.accept(c); err != nil {
			m.o.Log.Debug("link: a connection that came to nothing", "error", err.Error())
			c.Close()
		}
	}()
}

func (m *Manager) accept(c io.ReadWriteCloser) error {
	if !m.meet(c) {
		return errStopping
	}
	defer m.met(c)
	t := time.AfterFunc(m.o.HelloTimeout, func() { c.Close() })
	defer t.Stop()
	heard := &counter{r: c}
	br, in := lines(heard)
	var msg *wire.Message
	for noise := 0; msg == nil; {
		next, err := in.Next()
		if le := (*wire.LineError)(nil); errors.As(err, &le) && noise < maxNoise {
			noise++
			continue
		}
		if err != nil {
			return err
		}
		if next.IsRequest() && next.Method == methodHello {
			msg = next
		}
	}
	out := wire.NewWriter(c)
	var h hello
	err := msg.DecodeParams(&h)
	var s *session
	var w *welcome
	if err == nil {
		s, w, err = m.welcome(h, heard, c)
	}
	if err != nil {
		we, ok := errors.AsType[*wire.Error](err)
		if !ok {
			we = &wire.Error{Code: wire.CodeInternal, Message: err.Error()}
		}
		if we.Code != codeLinked {
			m.o.Log.Warn("link: refused a hello", "from", h.Name, "error", we.Message)
		}
		_ = out.Send(wire.NewError(msg.ID, we))
		// It reads why, and closes; one that doesn't isn't waited for.
		t.Reset(time.Second)
		_, _ = io.Copy(io.Discard, br)
		return err
	}
	res, err := wire.NewResult(msg.ID, w)
	if err == nil {
		err = out.Send(res)
	}
	if s == nil {
		t.Reset(time.Second)
		_, _ = io.Copy(io.Discard, br)
		return errLinked
	}
	if err != nil {
		s.close(err)
		return nil
	}
	go func() {
		_, err := io.Copy(s.conn, br)
		if err == nil {
			err = errGone
		}
		s.close(err)
	}()
	go func() {
		_, err := io.Copy(c, s.conn)
		if err == nil {
			err = errors.New("the message server closed the link")
		}
		s.close(err)
	}()
	select {
	case <-s.ready:
	case <-s.ctx.Done():
	case <-time.After(m.o.HelloTimeout):
		s.close(errors.New("no hello"))
	}
	return nil
}

// welcome lets the host that says h in, if it may, and ends its older
// session: the newest wins.
func (m *Manager) welcome(h hello, heard *counter, c io.Closer) (*session, *welcome, error) {
	self := m.o.Self()
	switch {
	case h.Proto != Proto:
		return nil, nil, Refused("link protocol %d isn't supported here (%s speaks %d): run the same agentyard version on both hosts", h.Proto, self, Proto)
	case h.HostID == m.hostID:
		return nil, nil, Refused("that's this agentyard home: a host can't link to itself")
	case !bus.ValidID(h.HostID):
		return nil, nil, Refused("%q can't be a host id", h.HostID)
	}
	m.opening.Lock() // one at a time, so that each finds the one before
	defer m.opening.Unlock()
	p, err := m.dialer(h)
	if err != nil {
		return nil, nil, err
	}
	if p == nil {
		return nil, nil, &wire.Error{Code: CodeUnknownHost, Message: fmt.Sprintf("%s has no host named %q in its mesh.yaml: add `%s: {}` under hosts: there (or set self: on the dialing host to the name %s knows it by)", self, h.Name, h.Name, self)}
	}
	w := &welcome{Proto: Proto, HostID: m.hostID, Name: self, Build: m.o.Build}
	if h.Linked {
		if s := m.live(p); s == nil || s.id != h.HostID {
			return nil, nil, &wire.Error{Code: CodeBusy, Message: "not linked: dial again"}
		}
		m.dialledIn(p, h.HostID)
		return nil, w, nil
	}
	conn, ticket, leave, err := m.o.Bus.Join(h.HostID, m.hostID)
	if err != nil {
		return nil, nil, err
	}
	s := m.newSession(p.name, h.HostID, h.Build, m.nc, &heard.n, func() { c.Close(); leave() })
	s.conn, s.as = conn, h.As
	m.mu.Lock()
	over := m.over || m.peers[p.name] != p
	old := []*session{p.cur, p.next}
	if !over {
		p.next = s
		if h.Computer != "" {
			p.computer = h.Computer
		}
	}
	m.mu.Unlock()
	if over {
		s.close(errStopping)
		return nil, nil, &wire.Error{Code: CodeBusy, Message: errStopping.Error()}
	}
	for _, old := range old {
		if old != nil && !old.dialed { // of one dialled from here, register says which stays
			old.close(fmt.Errorf("superseded by a newer session with %s", p.name))
		}
	}
	context.AfterFunc(s.ctx, func() { m.ended(p, s) })
	if err := m.listen(s); err != nil {
		s.close(err)
		return nil, nil, err
	}
	w.Ticket = ticket
	return s, w, nil
}

// dialer is the host a hello is from: by its computer's id, else by its
// name (nil: none is). That name may be another computer's here: one with
// another id, or one that's linked now. (By name alone the two would throw
// each other's links out in turns, as the newest wins.)
func (m *Manager) dialer(h hello) (*peer, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p := m.peers[h.Name]
	known := false
	if h.Computer != "" {
		for _, q := range m.peers {
			if q.cfg.ID == h.Computer {
				p, known = q, true
			}
		}
	}
	if p == nil {
		return nil, nil
	}
	if h.Computer != "" && !known {
		s := cmp.Or(p.next, p.cur)
		if p.cfg.ID != "" || s != nil && p.computer != "" && p.computer != h.Computer {
			return nil, Refused("%s knows another computer as %q: add this machine again (Machines, or agentyard host add) and it gives yours a name of its own", m.o.Self(), h.Name)
		}
	}
	// One home under two names would do the same: two links that throw each
	// other out.
	for _, q := range m.peers {
		s := cmp.Or(q.next, q.cur)
		if s == nil || s.id != h.HostID || q == p && (s.dialed || s.as == h.As) {
			continue
		}
		if q == p {
			return nil, Refused("that agentyard home is linked to %s already, and calls it %s: one of its hosts %s and %s is enough", m.o.Self(), s.as, s.as, h.As)
		}
		return nil, Refused("%s is linked to that agentyard home already, as %s", m.o.Self(), q.name)
	}
	return p, nil
}

func asJSON(v any) json.RawMessage {
	raw, _ := json.Marshal(v)
	return raw
}
