package main

// Daemon: one per host. Symmetric: both ends run the same code; the only
// difference is who dials (the side with `host:` in mesh config runs ssh).
// The daemon owns tasks independently of any link: a dropped link never
// aborts a task, and its reply waits in the outbox until a link is back.

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"smolmesh-spike/p7/wire"
)

type peer struct {
	id       string
	cur      *Session
	out      *Outbox
	sessions int
	// the peer's cards as we last saw them
	cardInc string
	cardVer int64
	cards   map[string]Card
	snapReq atomic.Bool
}

type rtask struct {
	p       TaskParams
	peer    string
	cancel  chan struct{}
	once    sync.Once
	resumed bool
}

type Counters struct {
	TasksRecv    atomic.Int64 // task requests received, dups included
	TasksDup     atomic.Int64
	TasksExec    atomic.Int64 // runner starts (restarts count again)
	Replies      atomic.Int64 // replies enqueued by us as owner
	RepliesRecv  atomic.Int64 // replies received as caller, dups included
	RepliesDup   atomic.Int64
	Progress     atomic.Int64
	ProgressDrop atomic.Int64
	ProgressRecv atomic.Int64
	CardNotes    atomic.Int64
	CardSnaps    atomic.Int64
	CardGaps     atomic.Int64
	Hellos       atomic.Int64
	Superseded   atomic.Int64
	CancelsRecv  atomic.Int64
}

type Daemon struct {
	HostID      string
	Inc         string
	Keepalive   time.Duration
	Misses      int
	Window      int
	j           *Journal
	logf        func(string, ...any)
	C           Counters

	mu       sync.Mutex
	peers    map[string]*peer
	seen     map[string]json.RawMessage // idempotency key → the ack we sent
	tasks    map[string]*rtask          // owned here, by task id
	execs    map[string]int
	busy     map[string]int
	cards    map[string]Card // own agents
	cardVer  int64
	replies  map[string]ReplyParams // as caller: first reply per task id

	OnReply    func(r ReplyParams, dup bool)
	OnProgress func(peer string, p ProgressParams)
	OnAck      func(peer, key string, res *wire.Message, it *outItem)
	OnFail     func(peer, key string, err *wire.Error)
	OnUp       func(peer string, s *Session)
}

func NewDaemon(hostID string, j *Journal, logf func(string, ...any)) *Daemon {
	return &Daemon{HostID: hostID, Inc: randID(4), j: j, logf: logf, Window: 256, Misses: 3,
		peers: map[string]*peer{}, seen: map[string]json.RawMessage{}, tasks: map[string]*rtask{},
		execs: map[string]int{}, busy: map[string]int{}, cards: map[string]Card{}, replies: map[string]ReplyParams{}}
}

// Restore replays the journal: dedupe table, unfinished tasks (re-run,
// flagged resumed), and unacked outbox items per peer.
func (d *Daemon) Restore(recs []jrec) {
	done := map[string]bool{}
	for _, r := range recs {
		switch r.Op {
		case "seen":
			d.seen[r.Key] = r.Result
		case "done":
			done[r.Key] = true
		case "exec":
			d.execs[r.Key]++
			d.C.TasksExec.Add(1)
		case "reply":
			var rp ReplyParams
			json.Unmarshal(r.Params, &rp)
			d.replies[rp.TaskID] = rp
		}
	}
	peersSeen := map[string]bool{}
	for _, r := range recs {
		if r.Peer != "" {
			peersSeen[r.Peer] = true
		}
	}
	for p := range peersSeen {
		n := d.peer(p).out.Restore(recs)
		d.logf("restore: %d unacked outbox items for %s", n, p)
	}
	for _, r := range recs {
		if r.Op == "task" && !done[r.Key] {
			var tp TaskParams
			json.Unmarshal(r.Params, &tp)
			t := &rtask{p: tp, peer: r.Peer, cancel: make(chan struct{}), resumed: true}
			d.tasks[tp.TaskID] = t
			go d.run(t)
		}
	}
}

func (d *Daemon) AddCard(c Card) {
	d.mu.Lock()
	d.cards[c.Name] = c
	d.cardVer++
	d.mu.Unlock()
}

func (d *Daemon) peer(id string) *peer {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.peerLocked(id)
}

func (d *Daemon) peerLocked(id string) *peer {
	p := d.peers[id]
	if p == nil {
		p = &peer{id: id, out: NewOutbox(id, d.j), cards: map[string]Card{}}
		p.out.OnAck = func(key string, res *wire.Message, it *outItem) {
			if d.OnAck != nil {
				d.OnAck(id, key, res, it)
			}
		}
		p.out.OnFail = func(key string, e *wire.Error) {
			d.logf("outbox %s: %s rejected permanently: %v", id, key, e)
			if d.OnFail != nil {
				d.OnFail(id, key, e)
			}
		}
		d.peers[id] = p
	}
	return p
}

func (d *Daemon) Peer(id string) *peer { return d.peer(id) }

// SendTask queues a task for peer (at-least-once; the key dedupes).
func (d *Daemon) SendTask(peerID string, tp TaskParams) {
	d.peer(peerID).out.Put(tp.Key, "task", tp)
}

func (d *Daemon) Cancel(peerID, taskID string) {
	d.peer(peerID).out.Put("cancel:"+taskID, "cancel", CancelParams{Key: "cancel:" + taskID, TaskID: taskID})
}

// ---- sessions ----

// Dial side: send hello, then run. Returns when the session ends.
func (d *Daemon) RunDialed(ctx context.Context, peerID string, s *Session, helloTimeout time.Duration) error {
	go s.Run(d.handle)
	// The hello result is checked inside the read loop (CallAsync's callback
	// runs there), so helloDone is set before the next line is read: the
	// peer's first requests arrive right behind its hello result.
	res := make(chan error, 1)
	s.CallAsync("hello", HelloParams{Proto: linkProto, MinProto: 1, HostID: d.HostID, Incarnation: d.Inc, Role: "dialer"}, func(m *wire.Message, err error) {
		if err != nil {
			res <- err
			return
		}
		var hr HelloResult
		if err := m.DecodeResult(&hr); err != nil {
			res <- fmt.Errorf("hello rejected: %w", err)
			return
		}
		if hr.HostID != peerID {
			res <- fmt.Errorf("hello: expected host %q, got %q", peerID, hr.HostID)
			return
		}
		s.PeerHost, s.PeerInc = hr.HostID, hr.Incarnation
		s.helloDone.Store(true)
		res <- nil
	})
	select {
	case err := <-res:
		if err != nil {
			s.Close(fmt.Errorf("hello: %w", err))
			return s.Cause()
		}
	case <-time.After(helloTimeout):
		s.Close(fmt.Errorf("hello: no answer in %s", helloTimeout))
		return s.Cause()
	case <-ctx.Done():
		s.Close(ctx.Err())
		return s.Cause()
	}
	d.up(peerID, s)
	<-s.Done()
	return s.Cause()
}

// Accept side: run; the dialer's hello attaches the session to a peer.
func (d *Daemon) Serve(rw io.ReadWriteCloser, name string) {
	s := NewSession(name, rw, rw, func() { rw.Close() }, d.logf)
	s.Run(d.handle)
}

func (d *Daemon) up(peerID string, s *Session) {
	d.mu.Lock()
	p := d.peerLocked(peerID)
	old := p.cur
	p.cur = s
	p.sessions++
	d.mu.Unlock()
	if old != nil && old != s {
		d.C.Superseded.Add(1)
		old.Close(fmt.Errorf("superseded by a newer session from %s", peerID))
	}
	d.sendSnapshot(s)
	go p.out.Pump(s, d.Window)
	go s.Keepalive(d.Keepalive, d.Misses, nil)
	go func() {
		<-s.Done()
		d.mu.Lock()
		if p.cur == s {
			p.cur = nil
		}
		d.mu.Unlock()
	}()
	if d.OnUp != nil {
		d.OnUp(peerID, s)
	}
}

func (d *Daemon) snapshot() CardsParams {
	d.mu.Lock()
	defer d.mu.Unlock()
	cp := CardsParams{Incarnation: d.Inc, Version: d.cardVer}
	for _, c := range d.cards {
		cp.Cards = append(cp.Cards, c)
	}
	sort.Slice(cp.Cards, func(i, j int) bool { return cp.Cards[i].Name < cp.Cards[j].Name })
	return cp
}

func (d *Daemon) sendSnapshot(s *Session) {
	s.CallAsync("cards", d.snapshot(), func(*wire.Message, error) {})
}

func (d *Daemon) current(peerID string) *Session {
	d.mu.Lock()
	defer d.mu.Unlock()
	if p := d.peers[peerID]; p != nil && p.cur != nil && !p.cur.IsClosed() {
		return p.cur
	}
	return nil
}

func (d *Daemon) setBusy(agent string, delta int) {
	d.mu.Lock()
	d.busy[agent] += delta
	c, ok := d.cards[agent]
	if !ok {
		d.mu.Unlock()
		return
	}
	st := "idle"
	if d.busy[agent] > 0 {
		st = "working"
	}
	if c.State == st {
		d.mu.Unlock()
		return
	}
	c.State = st
	d.cards[agent] = c
	d.cardVer++
	note := CardParams{Incarnation: d.Inc, Version: d.cardVer, Card: c}
	var ss []*Session
	for _, p := range d.peers {
		if p.cur != nil {
			ss = append(ss, p.cur)
		}
	}
	// Queue under the lock so versions go out in order.
	for _, s := range ss {
		s.NotifyQ("card", note)
	}
	d.mu.Unlock()
}

func (d *Daemon) handle(s *Session, m *wire.Message) {
	if m.Method == "link_error" {
		// the remote `link --stdio` couldn't reach its daemon
		var e struct{ Message string `json:"message"` }
		m.DecodeParams(&e)
		s.Close(fmt.Errorf("remote: %s", e.Message))
		return
	}
	if m.Method != "hello" && !s.helloDone.Load() {
		if m.IsRequest() {
			s.RespondErr(m.ID, codeNotReady, "hello first")
		}
		return
	}
	switch m.Method {
	case "hello":
		var hp HelloParams
		if err := m.DecodeParams(&hp); err != nil || hp.HostID == "" {
			s.RespondErr(m.ID, wire.CodeInvalidParams, "bad hello")
			return
		}
		if hp.MinProto > linkProto || hp.Proto < 1 {
			s.RespondErr(m.ID, -32003, fmt.Sprintf("no common protocol: we speak 1..%d", linkProto))
			return
		}
		d.C.Hellos.Add(1)
		s.PeerHost, s.PeerInc = hp.HostID, hp.Incarnation
		d.mu.Lock()
		p := d.peers[hp.HostID]
		sup := p != nil && p.cur != nil && !p.cur.IsClosed()
		d.mu.Unlock()
		s.Respond(m.ID, HelloResult{Proto: linkProto, HostID: d.HostID, Incarnation: d.Inc, Superseded: sup})
		s.helloDone.Store(true)
		d.up(hp.HostID, s)
	case "ping":
		if m.IsRequest() {
			s.Respond(m.ID, map[string]int64{"t": time.Now().UnixNano()})
		}
	case "cards":
		var cp CardsParams
		m.DecodeParams(&cp)
		d.C.CardSnaps.Add(1)
		p := d.peer(s.PeerHost)
		d.mu.Lock()
		p.cardInc, p.cardVer = cp.Incarnation, cp.Version
		p.cards = map[string]Card{}
		for _, c := range cp.Cards {
			c.Address = c.Name + "@" + s.PeerHost
			p.cards[c.Name] = c
		}
		d.mu.Unlock()
		p.snapReq.Store(false)
		s.Respond(m.ID, map[string]int64{"version": cp.Version})
	case "card":
		var cp CardParams
		m.DecodeParams(&cp)
		d.C.CardNotes.Add(1)
		p := d.peer(s.PeerHost)
		d.mu.Lock()
		switch {
		case cp.Incarnation != p.cardInc || cp.Version > p.cardVer+1:
			d.mu.Unlock()
			d.C.CardGaps.Add(1)
			if p.snapReq.CompareAndSwap(false, true) {
				s.CallAsync("cards.get", nil, func(r *wire.Message, err error) {
					if err == nil {
						var snap CardsParams
						if r.DecodeResult(&snap) == nil {
							d.mu.Lock()
							if snap.Version >= p.cardVer || snap.Incarnation != p.cardInc {
								p.cardInc, p.cardVer = snap.Incarnation, snap.Version
								p.cards = map[string]Card{}
								for _, c := range snap.Cards {
									c.Address = c.Name + "@" + s.PeerHost
									p.cards[c.Name] = c
								}
							}
							d.mu.Unlock()
						}
					}
					p.snapReq.Store(false)
				})
			}
			return
		case cp.Version <= p.cardVer:
			// stale or duplicate
		default:
			cp.Card.Address = cp.Card.Name + "@" + s.PeerHost
			p.cards[cp.Card.Name] = cp.Card
			p.cardVer = cp.Version
		}
		d.mu.Unlock()
	case "cards.get":
		s.Respond(m.ID, d.snapshot())
	case "task":
		d.onTask(s, m)
	case "cancel":
		var cp CancelParams
		m.DecodeParams(&cp)
		d.C.CancelsRecv.Add(1)
		d.mu.Lock()
		if r, ok := d.seen[cp.Key]; ok {
			d.mu.Unlock()
			s.Respond(m.ID, r)
			return
		}
		t := d.tasks[cp.TaskID]
		st := "unknown"
		if t != nil {
			st = "canceling"
			t.once.Do(func() { close(t.cancel) })
		} else if _, ok := d.seen[cp.TaskID]; ok {
			st = "already-done"
		}
		res, _ := json.Marshal(map[string]string{"task_id": cp.TaskID, "state": st})
		d.seen[cp.Key] = res
		d.mu.Unlock()
		d.j.Append(jrec{Op: "seen", Key: cp.Key, Result: res})
		s.Respond(m.ID, json.RawMessage(res))
	case "reply":
		var rp ReplyParams
		if err := m.DecodeParams(&rp); err != nil {
			s.RespondErr(m.ID, wire.CodeInvalidParams, err.Error())
			return
		}
		d.C.RepliesRecv.Add(1)
		d.mu.Lock()
		_, dup := d.replies[rp.TaskID]
		if !dup {
			d.replies[rp.TaskID] = rp
		}
		d.mu.Unlock()
		if dup {
			d.C.RepliesDup.Add(1)
		} else {
			raw, _ := json.Marshal(rp)
			d.j.Append(jrec{Op: "reply", Key: rp.Key, Params: raw})
		}
		// Ack only after recording (journaled): at-least-once, deduped here.
		s.Respond(m.ID, map[string]bool{"ok": true, "dup": dup})
		if d.OnReply != nil {
			d.OnReply(rp, dup)
		}
	case "progress":
		var pp ProgressParams
		m.DecodeParams(&pp)
		d.C.ProgressRecv.Add(1)
		if d.OnProgress != nil {
			d.OnProgress(s.PeerHost, pp)
		}
	case "stats":
		s.Respond(m.ID, d.Stats())
	default:
		if m.IsRequest() {
			s.RespondErr(m.ID, wire.CodeMethodNotFound, "unknown method "+m.Method)
		}
	}
}

func (d *Daemon) onTask(s *Session, m *wire.Message) {
	var tp TaskParams
	if err := m.DecodeParams(&tp); err != nil || tp.Key == "" || tp.TaskID == "" {
		s.RespondErr(m.ID, wire.CodeInvalidParams, "task needs key and task_id")
		return
	}
	d.C.TasksRecv.Add(1)
	d.mu.Lock()
	if r, ok := d.seen[tp.Key]; ok {
		d.mu.Unlock()
		d.C.TasksDup.Add(1)
		var a TaskAck
		json.Unmarshal(r, &a)
		a.Dup = true
		if t := d.tasks[tp.TaskID]; t == nil {
			a.State = "done"
		}
		s.Respond(m.ID, a)
		return
	}
	if tp.PayloadSHA256 != "" && sha(tp.Payload) != tp.PayloadSHA256 {
		d.mu.Unlock()
		s.RespondErr(m.ID, wire.CodeInvalidParams, "payload checksum mismatch")
		return
	}
	if _, ok := d.cards[tp.To]; !ok {
		d.mu.Unlock()
		s.RespondErr(m.ID, wireCodeToolErrorLink, "no agent "+tp.To+" on "+d.HostID)
		return
	}
	a := TaskAck{TaskID: tp.TaskID, State: "working", Accepted: time.Now().UnixNano()}
	res, _ := json.Marshal(a)
	d.seen[tp.Key] = res
	t := &rtask{p: tp, peer: s.PeerHost, cancel: make(chan struct{})}
	d.tasks[tp.TaskID] = t
	d.mu.Unlock()
	// Persist before acking: once acked, the sender forgets the task.
	raw, _ := json.Marshal(tp)
	d.j.Append(jrec{Op: "task", Key: tp.Key, Peer: s.PeerHost, Params: raw})
	d.j.Append(jrec{Op: "seen", Key: tp.Key, Result: res})
	s.Respond(m.ID, json.RawMessage(res))
	go d.run(t)
}

const wireCodeToolErrorLink = -32000

// run executes a task. It never looks at the link that delivered it: the
// daemon owns the task, progress goes to whichever session is current, and
// the reply goes into the outbox.
func (d *Daemon) run(t *rtask) {
	d.C.TasksExec.Add(1)
	d.mu.Lock()
	d.execs[t.p.Key]++
	d.mu.Unlock()
	d.j.Append(jrec{Op: "exec", Key: t.p.Key})
	d.setBusy(t.p.To, +1)
	work := time.Duration(t.p.WorkMs) * time.Millisecond
	var tick <-chan time.Time
	if t.p.ProgressMs > 0 {
		tk := time.NewTicker(time.Duration(t.p.ProgressMs) * time.Millisecond)
		defer tk.Stop()
		tick = tk.C
	}
	timer := time.NewTimer(work)
	defer timer.Stop()
	start := time.Now()
	state, seq, sent, dropped := "completed", 0, 0, 0
loop:
	for {
		select {
		case <-t.cancel:
			state = "canceled"
			break loop
		case <-timer.C:
			break loop
		case <-tick:
			seq++
			pct := int(100 * time.Since(start) / max(work, 1))
			d.C.Progress.Add(1)
			if s := d.current(t.peer); s != nil && s.NotifyQ("progress", ProgressParams{TaskID: t.p.TaskID, Seq: seq, Pct: min(pct, 99)}) {
				sent++
			} else {
				dropped++
				d.C.ProgressDrop.Add(1)
			}
		}
	}
	d.setBusy(t.p.To, -1)
	rp := ReplyParams{Key: "reply:" + t.p.TaskID, TaskID: t.p.TaskID, State: state,
		Text: "done: " + truncate(t.p.Text, 60), PayloadLen: len(t.p.Payload), Progresses: sent, ProgressDropped: dropped,
		Resumed: t.resumed, DoneNs: time.Now().UnixNano()}
	if t.p.Payload != "" {
		rp.PayloadSHA256 = sha(t.p.Payload)
	}
	d.C.Replies.Add(1)
	d.peer(t.peer).out.Put(rp.Key, "reply", rp)
	d.mu.Lock()
	delete(d.tasks, t.p.TaskID)
	d.mu.Unlock()
	d.j.Append(jrec{Op: "done", Key: t.p.Key})
}

func truncate(s string, n int) string {
	if len(s) > n {
		return s[:n] + "…"
	}
	return s
}

type Stats struct {
	Host          string           `json:"host"`
	Inc           string           `json:"incarnation"`
	TasksRecv     int64            `json:"tasks_recv"`
	TasksDup      int64            `json:"tasks_dup"`
	TasksUnique   int              `json:"tasks_unique"`
	TasksExec     int64            `json:"tasks_exec"`
	MultiExec     int              `json:"keys_executed_more_than_once"`
	Running       int              `json:"running"`
	Replies       int64            `json:"replies_enqueued"`
	RepliesRecv   int64            `json:"replies_recv"`
	RepliesDup    int64            `json:"replies_dup"`
	Progress      int64            `json:"progress"`
	ProgressDrop  int64            `json:"progress_dropped"`
	Hellos        int64            `json:"hellos"`
	Superseded    int64            `json:"superseded"`
	CardVersion   int64            `json:"card_version"`
	CardGaps      int64            `json:"card_gaps"`
	Outbox        map[string]int   `json:"outbox"`
	Resends       map[string]int64 `json:"resends"`
	Cards         []Card           `json:"cards"`
	MaxMsgGapMs   map[string]int64 `json:"current_session_max_gap_between_whole_messages_ms"`
}

func (d *Daemon) Stats() Stats {
	snap := d.snapshot()
	d.mu.Lock()
	defer d.mu.Unlock()
	st := Stats{Host: d.HostID, Inc: d.Inc, TasksRecv: d.C.TasksRecv.Load(), TasksDup: d.C.TasksDup.Load(),
		TasksExec: d.C.TasksExec.Load(), Running: len(d.tasks), Replies: d.C.Replies.Load(),
		RepliesRecv: d.C.RepliesRecv.Load(), RepliesDup: d.C.RepliesDup.Load(), Progress: d.C.Progress.Load(),
		ProgressDrop: d.C.ProgressDrop.Load(), Hellos: d.C.Hellos.Load(), Superseded: d.C.Superseded.Load(),
		CardVersion: d.cardVer, CardGaps: d.C.CardGaps.Load(), Outbox: map[string]int{}, Resends: map[string]int64{}, Cards: snap.Cards}
	for k, n := range d.execs {
		_ = k
		if n > 1 {
			st.MultiExec++
		}
	}
	st.TasksUnique = len(d.execs)
	for id, p := range d.peers {
		st.Outbox[id] = p.out.Len()
		st.Resends[id] = p.out.Resends.Load()
		if p.cur != nil {
			if st.MaxMsgGapMs == nil {
				st.MaxMsgGapMs = map[string]int64{}
			}
			st.MaxMsgGapMs[id] = p.cur.MaxMsgGap.Load() / 1e6
		}
	}
	return st
}

// PeerCards returns our view of peer's cards (for checking sync).
func (d *Daemon) PeerCards(id string) (string, int64, []Card) {
	d.mu.Lock()
	defer d.mu.Unlock()
	p := d.peers[id]
	if p == nil {
		return "", 0, nil
	}
	var cs []Card
	for _, c := range p.cards {
		cs = append(cs, c)
	}
	sort.Slice(cs, func(i, j int) bool { return cs[i].Name < cs[j].Name })
	return p.cardInc, p.cardVer, cs
}
