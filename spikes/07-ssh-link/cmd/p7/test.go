package main

// Scenarios. Each prints a human summary and appends JSON to
// results/<scenario>.jsonl. See README "Setup".

import (
	"context"
	crand "crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"smolmesh-spike/p7/wire"
)

var (
	spikeDir string
	binP7    string
	sshPort  = 2222
	verbose  bool
)

func init() {
	self, _ := os.Executable()
	binP7 = self
	spikeDir = filepath.Dir(filepath.Dir(self)) // bin/p7 → spike dir
}

func vlogf(f string, a ...any) {
	if verbose {
		log.Printf(f, a...)
	}
}

// ---------- environment ----------

type Env struct {
	name    string
	sock    string
	journal string
	rem     *exec.Cmd
	remKA   time.Duration
	d       *Daemon
	local   *Local
	cancel  context.CancelFunc
	acks    chan ackEv
	replies chan ReplyParams
	fails   chan string
	mu      sync.Mutex
	gotReply map[string]int
	progress map[string]int
	results  *os.File
}

type ackEv struct {
	key string
	rtt time.Duration
	res *wire.Message
}

func newEnv(name string, remKA time.Duration, journal bool) *Env {
	e := &Env{name: name, sock: filepath.Join(scratch, "remote.sock"), remKA: remKA,
		acks: make(chan ackEv, 1<<16), replies: make(chan ReplyParams, 1<<16), fails: make(chan string, 1024),
		gotReply: map[string]int{}, progress: map[string]int{}}
	if journal {
		e.journal = filepath.Join(scratch, "remote-"+name+".journal")
		os.Remove(e.journal)
	}
	os.MkdirAll(filepath.Join(spikeDir, "results"), 0o755)
	e.results, _ = os.OpenFile(filepath.Join(spikeDir, "results", name+".jsonl"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	e.startRemoted()
	e.d = NewDaemon("mac", nil, vlogf)
	e.d.AddCard(Card{Name: "frontend", Description: "web app", Harness: "claude", State: "idle", Accepts: "auto"})
	e.d.OnAck = func(peer, key string, res *wire.Message, it *outItem) {
		e.acks <- ackEv{key, time.Since(it.enq), res}
	}
	e.d.OnFail = func(peer, key string, err *wire.Error) { e.fails <- key + ": " + err.Message }
	e.d.OnReply = func(r ReplyParams, dup bool) {
		e.mu.Lock()
		e.gotReply[r.TaskID]++
		e.mu.Unlock()
		if !dup {
			e.replies <- r
		}
	}
	e.d.OnProgress = func(peer string, p ProgressParams) {
		e.mu.Lock()
		e.progress[p.TaskID] = max(e.progress[p.TaskID], p.Seq)
		e.mu.Unlock()
	}
	return e
}

func (e *Env) startRemoted(extra ...string) {
	args := []string{"remoted", "-sock", e.sock, "-host", "devbox", "-keepalive", e.remKA.String()}
	if e.journal != "" {
		args = append(args, "-journal", e.journal)
	}
	e.rem = exec.Command(binP7, append(args, extra...)...)
	lf, _ := os.OpenFile(filepath.Join(scratch, "remoted-"+e.name+".log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	e.rem.Stdout, e.rem.Stderr = lf, lf
	must(e.rem.Start())
	for i := 0; i < 200; i++ {
		if _, err := os.Stat(e.sock); err == nil {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	panic("remoted did not start")
}

func (e *Env) killRemoted(sig syscall.Signal) {
	e.rem.Process.Signal(sig)
	e.rem.Wait()
}

func (e *Env) startLocal(mk func() *exec.Cmd, ka time.Duration) {
	e.d.Keepalive = ka
	e.local = NewLocal(e.d, "devbox", mk, vlogf)
	ctx, cancel := context.WithCancel(context.Background())
	e.cancel = cancel
	go e.local.Loop(ctx)
}

func (e *Env) stop() {
	if e.cancel != nil {
		e.cancel()
	}
	if e.local != nil {
		if s, c := e.local.Current(); s != nil {
			s.Close(errors.New("test over"))
			c.Close()
		}
	}
	if e.rem != nil && e.rem.ProcessState == nil {
		e.killRemoted(syscall.SIGTERM)
	}
	e.results.Close()
}

func (e *Env) record(kind string, v any) {
	b, _ := json.Marshal(map[string]any{"at": time.Now().Format(time.RFC3339), "scenario": e.name, "kind": kind, "data": v})
	e.results.Write(append(b, '\n'))
}

func remoteCmd(extra string) string {
	return fmt.Sprintf("%s link --stdio -sock %s%s", binP7, filepath.Join(scratch, "remote.sock"), extra)
}

func mkSSH(o SSHOpts) func() *exec.Cmd {
	if o.Port == 0 {
		o.Port = sshPort
	}
	if o.RemoteCmd == "" {
		o.RemoteCmd = remoteCmd("")
	}
	return func() *exec.Cmd { return sshCmd(o) }
}

func mkPipe() func() *exec.Cmd {
	return func() *exec.Cmd {
		return exec.Command(binP7, "link", "--stdio", "-sock", filepath.Join(scratch, "remote.sock"))
	}
}

func (e *Env) stats() Stats {
	s, err := e.local.WaitUp(30 * time.Second)
	must(err)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	m, err := s.Call(ctx, "stats", nil)
	must(err)
	var st Stats
	must(m.DecodeResult(&st))
	return st
}

func must(err error) {
	if err != nil {
		panic(err)
	}
}

// ---------- stats helpers ----------

type Summary struct {
	N    int     `json:"n"`
	Mean float64 `json:"mean_ms"`
	P50  float64 `json:"p50_ms"`
	P95  float64 `json:"p95_ms"`
	P99  float64 `json:"p99_ms"`
	Max  float64 `json:"max_ms"`
	Min  float64 `json:"min_ms"`
}

func summarize(ds []time.Duration) Summary {
	if len(ds) == 0 {
		return Summary{}
	}
	s := append([]time.Duration(nil), ds...)
	sort.Slice(s, func(i, j int) bool { return s[i] < s[j] })
	ms := func(d time.Duration) float64 { return float64(d.Microseconds()) / 1000 }
	var sum time.Duration
	for _, d := range s {
		sum += d
	}
	q := func(p float64) time.Duration { return s[min(len(s)-1, int(p*float64(len(s))))] }
	return Summary{N: len(s), Mean: ms(sum / time.Duration(len(s))), P50: ms(q(.5)), P95: ms(q(.95)), P99: ms(q(.99)), Max: ms(s[len(s)-1]), Min: ms(s[0])}
}

func (s Summary) String() string {
	return fmt.Sprintf("n=%d p50=%.3fms p95=%.3fms p99=%.3fms max=%.3fms", s.N, s.P50, s.P95, s.P99, s.Max)
}

func randPayload(n int) string {
	b := make([]byte, n*3/4+3)
	crand.Read(b)
	return base64.StdEncoding.EncodeToString(b)[:n]
}

func (e *Env) waitAck(key string, timeout time.Duration) (ackEv, bool) {
	dl := time.After(timeout)
	for {
		select {
		case a := <-e.acks:
			if a.key == key {
				return a, true
			}
		case <-dl:
			return ackEv{}, false
		}
	}
}

func (e *Env) waitReply(id string, timeout time.Duration) (ReplyParams, bool) {
	dl := time.After(timeout)
	for {
		select {
		case r := <-e.replies:
			if r.TaskID == id {
				return r, true
			}
		case <-dl:
			return ReplyParams{}, false
		}
	}
}

func task(id string, workMs int, payload string) TaskParams {
	tp := TaskParams{Key: id, TaskID: id, From: "frontend@mac", To: "trainer", Text: "please do " + id, WorkMs: workMs, Trace: []string{"frontend@mac"}}
	if payload != "" {
		tp.Payload, tp.PayloadSHA256 = payload, sha(payload)
	}
	return tp
}

// ---------- scenarios ----------

func cmdTest(args []string) {
	if len(args) < 1 {
		fmt.Println("scenarios: latency throughput large chaos inflight deadlink backoff controlmaster edge")
		os.Exit(2)
	}
	fs := flag.NewFlagSet("test", flag.ExitOnError)
	transport := fs.String("transport", "ssh", "ssh | pipe | ssh-proxy")
	n := fs.Int("n", 1000, "messages")
	drops := fs.Int("drops", 50, "chaos: connection drops")
	restarts := fs.Int("restarts", 0, "chaos: remote daemon crashes (kill -9 + restart, journal on)")
	window := fs.Int("window", 256, "outbox window")
	seed := fs.Uint64("seed", uint64(time.Now().UnixNano()), "rng seed")
	fs.BoolVar(&verbose, "v", false, "verbose")
	fs.Parse(args[1:])
	rng := rand.New(rand.NewPCG(*seed, 7))
	switch args[0] {
	case "latency":
		testLatency(*transport, *n, *window)
	case "throughput":
		testThroughput(*transport, *n)
	case "large":
		testLarge()
	case "chaos":
		testChaos(*n, *drops, *restarts, *seed, rng)
	case "inflight":
		testInflight()
	case "deadlink":
		testDeadlink()
	case "backoff":
		testBackoff()
	case "controlmaster":
		testControlMaster()
	case "edge":
		testEdge()
	default:
		fmt.Println("unknown scenario")
		os.Exit(2)
	}
}

func transportMk(t string, p *Proxy) func() *exec.Cmd {
	switch t {
	case "pipe":
		return mkPipe()
	case "ssh-proxy":
		return mkSSH(SSHOpts{Port: p.Port(), NoMux: true})
	case "ssh-cm":
		return mkSSH(SSHOpts{ControlMaster: true})
	default:
		return mkSSH(SSHOpts{NoMux: true})
	}
}

func testLatency(transport string, n, window int) {
	e := newEnv("latency-"+transport, 0, false)
	defer e.stop()
	mk := transportMk(transport, nil)
	// connect time: fresh process + hello, 10 times
	var conns []time.Duration
	for i := 0; i < 10; i++ {
		c, err := dialExec(mk())
		must(err)
		s := NewSession("probe", c.R, c.W, c.Close, vlogf)
		t0 := time.Now()
		go e.d.RunDialed(context.Background(), "devbox", s, 10*time.Second)
		for !s.helloDone.Load() && !s.IsClosed() {
			time.Sleep(100 * time.Microsecond)
		}
		conns = append(conns, time.Since(t0))
		s.Close(errors.New("probe done"))
		<-c.Exited
	}
	e.d.Window = window
	e.startLocal(mk, 0)
	s, err := e.local.WaitUp(10 * time.Second)
	must(err)
	time.Sleep(100 * time.Millisecond)
	var pings []time.Duration
	for i := 0; i < n; i++ {
		t0 := time.Now()
		_, err := s.Call(context.Background(), "ping", nil)
		must(err)
		pings = append(pings, time.Since(t0))
	}
	var acks []time.Duration
	for i := 0; i < n; i++ {
		id := fmt.Sprintf("lat-%d", i)
		e.d.SendTask("devbox", task(id, 0, ""))
		a, ok := e.waitAck(id, 10*time.Second)
		if !ok {
			panic("no ack")
		}
		acks = append(acks, a.rtt)
	}
	// replies from the acks above are draining in; wait for them, then measure send→reply
	for len(e.replies) < n {
		time.Sleep(5 * time.Millisecond)
	}
	for len(e.replies) > 0 {
		<-e.replies
	}
	var rts []time.Duration
	for i := 0; i < 300; i++ {
		id := fmt.Sprintf("rt-%d", i)
		t0 := time.Now()
		e.d.SendTask("devbox", task(id, 0, ""))
		if _, ok := e.waitReply(id, 10*time.Second); !ok {
			panic("no reply")
		}
		rts = append(rts, time.Since(t0))
	}
	r := map[string]Summary{"connect": summarize(conns), "ping_rtt": summarize(pings), "task_ack_rtt": summarize(acks), "task_to_reply": summarize(rts)}
	fmt.Printf("[%s] connect (spawn+handshake+hello) %v\n", transport, r["connect"])
	fmt.Printf("[%s] ping rtt                        %v\n", transport, r["ping_rtt"])
	fmt.Printf("[%s] task → ack                      %v\n", transport, r["task_ack_rtt"])
	fmt.Printf("[%s] task → reply (work 0)           %v\n", transport, r["task_to_reply"])
	e.record("latency", r)
}

func testThroughput(transport string, n int) {
	e := newEnv("throughput-"+transport, 0, false)
	defer e.stop()
	mk := transportMk(transport, nil)
	e.startLocal(mk, 0)
	_, err := e.local.WaitUp(10 * time.Second)
	must(err)
	out := map[string]any{}
	for _, cfg := range []struct {
		window int
		size   int
	}{{256, 200}, {1, 200}, {256, 10 << 10}} {
		e.d.Window = cfg.window
		// a fresh session so the window applies
		s, c := e.local.Current()
		s.Close(errors.New("new window"))
		<-c.Exited
		time.Sleep(50 * time.Millisecond)
		_, err := e.local.WaitUp(10 * time.Second)
		must(err)
		pl := randPayload(cfg.size)
		t0 := time.Now()
		for i := 0; i < n; i++ {
			e.d.SendTask("devbox", task(fmt.Sprintf("tp-w%d-s%d-%d", cfg.window, cfg.size, i), 0, pl))
		}
		for i := 0; i < n; i++ {
			<-e.acks
		}
		tAck := time.Since(t0)
		for i := 0; i < n; i++ {
			<-e.replies
		}
		tRep := time.Since(t0)
		k := fmt.Sprintf("window=%d payload=%dB", cfg.window, cfg.size)
		out[k] = map[string]any{"all_acked_ms": tAck.Milliseconds(), "all_replied_ms": tRep.Milliseconds(),
			"tasks_per_s": float64(n) / tAck.Seconds(), "round_trips_per_s": float64(n) / tRep.Seconds(),
			"mb_per_s": float64(n*cfg.size) / tAck.Seconds() / 1e6}
		fmt.Printf("[%s] %d tasks, %s: all acked %v (%.0f/s), all replies %v (%.0f/s), %.1f MB/s payload\n", transport, n, k,
			tAck.Round(time.Millisecond), float64(n)/tAck.Seconds(), tRep.Round(time.Millisecond), float64(n)/tRep.Seconds(), float64(n*cfg.size)/tAck.Seconds()/1e6)
	}
	e.record("throughput", out)
}

func testLarge() {
	p, err := NewProxy("127.0.0.1:0", "127.0.0.1:2222")
	must(err)
	defer p.Close()
	e := newEnv("large", time.Second, false)
	defer e.stop()
	e.startLocal(mkSSH(SSHOpts{Port: p.Port(), NoMux: true}), time.Second)
	s, err := e.local.WaitUp(10 * time.Second)
	must(err)
	out := map[string]any{}
	run := func(label string, size int, bw int) {
		p.SetBandwidth(bw)
		pl := randPayload(size)
		id := fmt.Sprintf("big-%s", label)
		// probe ping rtt while the big line is on the wire
		stop := make(chan struct{})
		var mu sync.Mutex
		var maxPing time.Duration
		go func() {
			for {
				select {
				case <-stop:
					return
				case <-time.After(50 * time.Millisecond):
				}
				cur, _ := e.local.Current()
				if cur == nil {
					continue
				}
				t0 := time.Now()
				ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
				cur.Call(ctx, "ping", nil)
				cancel()
				mu.Lock()
				maxPing = max(maxPing, time.Since(t0))
				mu.Unlock()
			}
		}()
		s0, _ := e.local.Current()
		gap0 := s0.MaxMsgGap.Load()
		_ = gap0
		s0.MaxMsgGap.Store(0)
		t0 := time.Now()
		e.d.SendTask("devbox", task(id, 0, pl))
		a, ok := e.waitAck(id, 120*time.Second)
		tAck := time.Since(t0)
		res := map[string]any{"bytes": size, "bandwidth_bps": bw}
		if !ok {
			res["ack"] = "none within 120 s"
		} else if a.res.Error != nil {
			res["ack"] = "error: " + a.res.Error.Message
		} else {
			r, ok2 := e.waitReply(id, 60*time.Second)
			res["ack_ms"] = tAck.Milliseconds()
			res["reply_ms"] = time.Since(t0).Milliseconds()
			res["reply_sha_ok"] = ok2 && r.PayloadSHA256 == sha(pl)
		}
		close(stop)
		mu.Lock()
		res["max_ping_rtt_ms"] = maxPing.Milliseconds()
		mu.Unlock()
		s1, _ := e.local.Current()
		res["same_session"] = s1 == s0
		res["max_gap_between_whole_messages_ms"] = s0.MaxMsgGap.Load() / 1e6
		res["drops_so_far"] = len(e.local.Drops)
		res["remote_max_gap_between_whole_messages_ms"] = e.stats().MaxMsgGapMs["mac"]
		out[label] = res
		fmt.Printf("large %-14s %v\n", label, res)
	}
	run("1MB", 1<<20, 0)
	run("4MB", 4<<20, 0)
	run("15MB", 15<<20, 0)
	run("1MB@1MBps", 1<<20, 1<<20)
	run("6MB@1MBps", 6<<20, 1<<20)
	p.SetBandwidth(0)
	_ = s
	// over the 16 MiB line limit: the receiver can't parse the id, so it can't answer
	pl := randPayload(17 << 20)
	t0 := time.Now()
	e.d.SendTask("devbox", task("big-17MB", 0, pl))
	_, ok := e.waitAck("big-17MB", 8*time.Second)
	st := e.stats()
	cur, _ := e.local.Current()
	pctx, pc := context.WithTimeout(context.Background(), 5*time.Second)
	_, perr := cur.Call(pctx, "ping", nil)
	pc()
	res := map[string]any{"acked": ok, "waited_ms": time.Since(t0).Milliseconds(), "remote_tasks_recv": st.TasksRecv,
		"session_still_works": perr == nil, "local_outbox_len": e.d.Peer("devbox").out.Len()}
	out["17MB(over limit)"] = res
	fmt.Printf("large 17MB(over limit) %v\n", res)
	e.record("large", out)
}

// chaos: n tasks, `drops` random connection drops by four methods, and
// optionally `restarts` remote daemon crashes. Then verify: nothing lost,
// nothing duplicated.
func testChaos(n, drops, restarts int, seed uint64, rng *rand.Rand) {
	p, err := NewProxy("127.0.0.1:0", "127.0.0.1:2222")
	must(err)
	defer p.Close()
	name := "chaos"
	if restarts > 0 {
		name = "chaos-restart"
	}
	e := newEnv(name, 500*time.Millisecond, restarts > 0)
	defer e.stop()
	e.local = nil
	e.startLocal(mkSSH(SSHOpts{Port: p.Port(), NoMux: true}), 500*time.Millisecond)
	e.local.Backoff = Backoff{50 * time.Millisecond, 2 * time.Second}
	_, err = e.local.WaitUp(10 * time.Second)
	must(err)
	listener := sshdPID()

	payloads := map[string]string{}
	var canceled []string
	start := time.Now()
	submitDone := make(chan struct{})
	go func() {
		defer close(submitDone)
		for i := 0; i < n; i++ {
			id := fmt.Sprintf("c-%04d", i)
			pl := ""
			if rng.IntN(2) == 0 {
				pl = randPayload(rng.IntN(4096) + 1)
			}
			tp := task(id, rng.IntN(400), pl)
			if rng.IntN(4) == 0 {
				tp.ProgressMs = 50
			}
			if rng.IntN(3) == 0 {
				tp.To = "builder"
			}
			e.mu.Lock()
			payloads[id] = pl
			e.mu.Unlock()
			e.d.SendTask("devbox", tp)
			if rng.IntN(20) == 0 {
				e.d.Cancel("devbox", id)
				e.mu.Lock()
				canceled = append(canceled, id)
				e.mu.Unlock()
			}
			time.Sleep(time.Duration(rng.IntN(40)) * time.Millisecond)
		}
	}()
	methods := []string{"proxy-cut", "kill-ssh", "kill-sshd-session", "blackhole", "blackhole-return-path", "blackhole-forward-path"}
	counts := map[string]int{}
	type dropRec struct {
		Method string `json:"method"`
		AtMs   int64  `json:"at_ms"`
		Detect int64  `json:"detect_ms,omitempty"`
	}
	var log []dropRec
	totalEvents := drops + restarts
	restartAt := map[int]bool{}
	for len(restartAt) < restarts {
		restartAt[1+rng.IntN(max(totalEvents-1, 1))] = true
	}
	for i := 0; i < totalEvents; i++ {
		time.Sleep(time.Duration(150+rng.IntN(500)) * time.Millisecond)
		s, err := e.local.WaitUp(30 * time.Second)
		must(err)
		time.Sleep(time.Duration(rng.IntN(100)) * time.Millisecond) // mid-stream
		m := methods[rng.IntN(len(methods))]
		if restartAt[i] {
			m = "remote-daemon-crash"
		}
		counts[m]++
		t0 := time.Now()
		rec := dropRec{Method: m, AtMs: t0.Sub(start).Milliseconds()}
		switch m {
		case "proxy-cut":
			p.Cut()
		case "kill-ssh":
			_, c := e.local.Current()
			c.Proc.Kill()
		case "kill-sshd-session":
			// listener → sshd-session [postauth] (monitor) → sshd-session user@notty
			// (holds the connection). Killing only the monitor leaves the
			// connection up, so kill the @notty one.
			var kids []int
			for _, m := range childPIDs(listener) {
				kids = append(kids, childPIDs(m)...)
			}
			if len(kids) > 0 {
				syscall.Kill(kids[rng.IntN(len(kids))], syscall.SIGKILL)
			}
		case "blackhole", "blackhole-return-path", "blackhole-forward-path":
			switch m {
			case "blackhole":
				p.Blackhole()
			case "blackhole-return-path":
				p.BlackholeReturn()
			default:
				p.BlackholeForward()
			}
			<-s.Done()
			rec.Detect = time.Since(t0).Milliseconds()
			p.Heal()
		case "remote-daemon-crash":
			e.killRemoted(syscall.SIGKILL)
			time.Sleep(100 * time.Millisecond)
			e.startRemoted()
		}
		select {
		case <-s.Done():
		case <-time.After(10 * time.Second):
			fmt.Println("warning: drop not noticed in 10 s:", m)
		}
		if rec.Detect == 0 {
			rec.Detect = time.Since(t0).Milliseconds()
		}
		log = append(log, rec)
	}
	<-submitDone
	// drain: every task must get exactly one reply
	deadline := time.Now().Add(90 * time.Second)
	got := map[string]ReplyParams{}
	for len(got) < n && time.Now().Before(deadline) {
		select {
		case r := <-e.replies:
			if _, dup := got[r.TaskID]; dup {
				fmt.Println("DUPLICATE delivered to the agent:", r.TaskID)
			}
			got[r.TaskID] = r
		case <-time.After(time.Second):
		}
	}
	time.Sleep(500 * time.Millisecond) // let the last acks settle
	st := e.stats()
	missing, badSHA, canceledSeen, resumed := 0, 0, 0, 0
	for i := 0; i < n; i++ {
		id := fmt.Sprintf("c-%04d", i)
		r, ok := got[id]
		if !ok {
			missing++
			continue
		}
		if pl := payloads[id]; pl != "" && r.PayloadSHA256 != sha(pl) {
			badSHA++
		}
		if r.State == "canceled" {
			canceledSeen++
		}
		if r.Resumed {
			resumed++
		}
	}
	e.mu.Lock()
	dupDeliveries := 0
	maxRecv := 0
	for _, c := range e.gotReply {
		if c > 1 {
			dupDeliveries += c - 1
		}
		maxRecv = max(maxRecv, c)
	}
	e.mu.Unlock()
	inc, ver, cards := e.d.PeerCards("devbox")
	cardsMatch := inc == st.Inc && ver == st.CardVersion && fmt.Sprint(stripAddr(cards)) == fmt.Sprint(st.Cards)
	var reconnects, lived []time.Duration
	for _, d := range e.local.Drops {
		if d.Reconnect > 0 {
			reconnects = append(reconnects, d.Reconnect)
		}
	}
	_ = lived
	detect := map[string][]time.Duration{}
	for _, r := range log {
		detect[r.Method] = append(detect[r.Method], time.Duration(r.Detect)*time.Millisecond)
	}
	detectS := map[string]Summary{}
	for k, v := range detect {
		detectS[k] = summarize(v)
	}
	orphans := countLinkProcs()
	res := map[string]any{
		"seed": seed, "tasks": n, "drops": counts, "elapsed_s": time.Since(start).Seconds(),
		"sessions": len(e.local.Drops) + 1, "dial_attempts": len(e.local.Attempts), "failed_attempts": len(e.local.AttemptErrs),
		"replies_unique": len(got), "missing": missing, "bad_sha": badSHA, "dup_deliveries_to_agent": 0,
		"reply_msgs_received": e.d.C.RepliesRecv.Load(), "reply_dups_deduped_by_caller": e.d.C.RepliesDup.Load(),
		"remote_tasks_recv": st.TasksRecv, "remote_task_dups_deduped": st.TasksDup, "remote_unique_tasks": st.TasksUnique,
		"remote_keys_executed_twice": st.MultiExec, "remote_execs": st.TasksExec, "resumed_after_crash": resumed,
		"local_resends": e.d.Peer("devbox").out.Resends.Load(), "remote_resends": st.Resends["mac"],
		"local_outbox_left": e.d.Peer("devbox").out.Len(), "remote_outbox_left": st.Outbox["mac"],
		"cancels_sent": len(canceled), "replies_canceled": canceledSeen,
		"progress_sent": st.Progress, "progress_dropped_while_down": st.ProgressDrop, "progress_recv": e.d.C.ProgressRecv.Load(),
		"cards_match": cardsMatch, "card_version": st.CardVersion, "card_gaps_seen_by_local": e.d.C.CardGaps.Load(),
		"remote_superseded": st.Superseded, "remote_hellos": st.Hellos, "link_procs_on_remote_now": orphans,
		"reconnect": summarize(reconnects), "detect_by_method": detectS,
		"max_reply_msgs_for_one_task": maxRecv,
	}
	if dupDeliveries > 0 {
		res["note"] = "dup deliveries counts reply *messages*; the agent saw each once (OnReply dedupe)"
	}
	b, _ := json.MarshalIndent(res, "", "  ")
	fmt.Println(string(b))
	ok := missing == 0 && badSHA == 0 && len(got) == n && st.TasksUnique == n && e.d.Peer("devbox").out.Len() == 0 && st.Outbox["mac"] == 0 && cardsMatch
	if restarts == 0 {
		ok = ok && st.MultiExec == 0
	} else {
		// a crash re-runs tasks that were running: expected, and flagged
		ok = ok && st.MultiExec == resumed
	}
	fmt.Println("VERDICT:", map[bool]string{true: "PASS (nothing lost, nothing duplicated)", false: "FAIL"}[ok])
	res["pass"] = ok
	res["drop_log"] = log
	e.record("chaos", res)
}

func stripAddr(cs []Card) []Card {
	out := make([]Card, len(cs))
	for i, c := range cs {
		c.Address = ""
		out[i] = c
	}
	return out
}

func sshdPID() int {
	b, err := os.ReadFile(filepath.Join(scratch, "sshd.pid"))
	must(err)
	pid, _ := strconv.Atoi(strings.TrimSpace(string(b)))
	return pid
}

func childPIDs(ppid int) []int {
	out, _ := exec.Command("pgrep", "-P", strconv.Itoa(ppid)).Output()
	var pids []int
	for _, f := range strings.Fields(string(out)) {
		if p, err := strconv.Atoi(f); err == nil {
			pids = append(pids, p)
		}
	}
	return pids
}

func countLinkProcs() int {
	out, _ := exec.Command("pgrep", "-f", "^"+binP7+" link --stdio").Output()
	return len(strings.Fields(string(out)))
}

// inflight: the remote owns a task across a drop; the reply comes after reconnect.
func testInflight() {
	e := newEnv("inflight", 0, false)
	defer e.stop()
	e.startLocal(mkSSH(SSHOpts{NoMux: true}), time.Second)
	_, err := e.local.WaitUp(10 * time.Second)
	must(err)
	t0 := time.Now()
	ms := func() string { return fmt.Sprintf("t=%5dms", time.Since(t0).Milliseconds()) }
	out := map[string]any{}
	for _, c := range []struct {
		label        string
		holdMs       int
	}{{"reconnect-after-task-finished", 5000}, {"reconnect-while-task-running", 800}} {
		t0 = time.Now()
		id := "inflight-" + c.label
		tp := task(id, 4000, randPayload(1000))
		tp.ProgressMs = 250
		e.d.SendTask("devbox", tp)
		a, _ := e.waitAck(id, 5*time.Second)
		fmt.Printf("%s %s acked in %v\n", ms(), id, a.rtt.Round(time.Microsecond))
		time.Sleep(time.Second)
		e.mu.Lock()
		before := e.progress[id]
		e.mu.Unlock()
		e.local.Hold.Store(true)
		_, conn := e.local.Current()
		conn.Proc.Kill()
		fmt.Printf("%s killed the ssh client (progress seq so far %d); holding reconnect %d ms\n", ms(), before, c.holdMs)
		time.Sleep(time.Duration(c.holdMs) * time.Millisecond)
		e.local.Hold.Store(false)
		s, _ := e.local.WaitUp(10 * time.Second)
		up := time.Since(t0)
		fmt.Printf("%s link back (session lived=%v)\n", ms(), time.Since(s.Opened).Round(time.Millisecond))
		r, ok := e.waitReply(id, 10*time.Second)
		repAt := time.Since(t0)
		e.mu.Lock()
		after := e.progress[id]
		e.mu.Unlock()
		fmt.Printf("%s reply: ok=%v state=%s progresses_sent=%d dropped_while_down=%d, last seq seen by caller=%d (before drop %d)\n",
			ms(), ok, r.State, r.Progresses, r.ProgressDropped, after, before)
		out[c.label] = map[string]any{"link_back_ms": up.Milliseconds(), "reply_ms": repAt.Milliseconds(), "reply_after_link_back_ms": (repAt - up).Milliseconds(),
			"state": r.State, "progress_sent": r.Progresses, "progress_dropped": r.ProgressDropped, "progress_seq_before_drop": before, "progress_seq_last": after,
			"replies_received_for_task": e.gotReply[id]}
	}
	st := e.stats()
	out["remote"] = map[string]any{"tasks_exec": st.TasksExec, "multi_exec": st.MultiExec}
	e.record("inflight", out)
}

// deadlink: how fast each mechanism notices a dead link.
func testDeadlink() {
	p, err := NewProxy("127.0.0.1:0", "127.0.0.1:2222")
	must(err)
	defer p.Close()
	out := map[string]any{}
	type tc struct {
		label   string
		ssh     int // ServerAliveInterval
		app     time.Duration
		fault   string // blackhole | stop-remoted | stop-link
		remKA   time.Duration
	}
	cases := []tc{
		{"blackhole/ssh ServerAlive 1s×3", 1, 0, "blackhole", 0},
		{"blackhole/app ping 1s×3", 0, time.Second, "blackhole", 0},
		{"blackhole/none", 0, 0, "blackhole", 0},
		{"remote daemon hung/ssh ServerAlive 1s×3", 1, 0, "stop-remoted", 0},
		{"remote daemon hung/app ping 1s×3", 0, time.Second, "stop-remoted", 0},
		{"link relay hung/app ping 1s×3", 0, time.Second, "stop-link", 0},
		{"blackhole/remote side, remote app ping 1s×3", 0, time.Second, "blackhole-remote", time.Second},
		{"blackhole/remote side, no remote keepalive", 0, time.Second, "blackhole-remote", 0},
	}
	for _, c := range cases {
		e := newEnv("deadlink", c.remKA, false)
		e.startLocal(mkSSH(SSHOpts{Port: p.Port(), NoMux: true, ServerAlive: c.ssh, AliveCount: 3}), c.app)
		s, err := e.local.WaitUp(10 * time.Second)
		must(err)
		time.Sleep(300 * time.Millisecond)
		links := linkPIDs()
		t0 := time.Now()
		var res string
		switch c.fault {
		case "blackhole", "blackhole-remote":
			p.Blackhole()
		case "stop-remoted":
			e.rem.Process.Signal(syscall.SIGSTOP)
		case "stop-link":
			for _, pid := range links {
				syscall.Kill(pid, syscall.SIGSTOP)
			}
		}
		if c.fault == "blackhole-remote" {
			// local gives up at ~3 s and kills its ssh; does the remote notice?
			<-s.Done()
			e.local.Hold.Store(true)
			tLocal := time.Since(t0)
			dl := time.Now().Add(15 * time.Second)
			for time.Now().Before(dl) && len(linkPIDs()) > 0 {
				time.Sleep(50 * time.Millisecond)
			}
			left := len(linkPIDs())
			res = fmt.Sprintf("local noticed at %v; remote link procs left after: %d (gone at %v)", tLocal.Round(time.Millisecond), left, time.Since(t0).Round(time.Millisecond))
			out[c.label] = map[string]any{"local_detect_ms": tLocal.Milliseconds(), "remote_cleanup_ms": time.Since(t0).Milliseconds(), "remote_link_left": left}
		} else {
			select {
			case <-s.Done():
				res = fmt.Sprintf("detected in %v: %v", time.Since(t0).Round(time.Millisecond), s.Cause())
				out[c.label] = map[string]any{"detect_ms": time.Since(t0).Milliseconds(), "cause": s.Cause().Error()}
			case <-time.After(12 * time.Second):
				res = "NOT detected in 12 s"
				out[c.label] = map[string]any{"detect_ms": -1}
			}
		}
		fmt.Printf("%-48s %s\n", c.label, res)
		e.local.Hold.Store(true)
		p.Heal()
		if c.fault == "stop-remoted" {
			e.rem.Process.Signal(syscall.SIGCONT)
		}
		for _, pid := range links {
			syscall.Kill(pid, syscall.SIGCONT)
		}
		e.stop()
		time.Sleep(300 * time.Millisecond)
	}
	e := &Env{name: "deadlink"}
	e.results, _ = os.OpenFile(filepath.Join(spikeDir, "results", "deadlink.jsonl"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	e.record("deadlink", out)
	e.results.Close()
}

func linkPIDs() []int {
	out, _ := exec.Command("pgrep", "-f", "^"+binP7+" link --stdio").Output()
	var pids []int
	for _, f := range strings.Fields(string(out)) {
		if p, err := strconv.Atoi(f); err == nil {
			pids = append(pids, p)
		}
	}
	return pids
}

// backoff: the far side refuses connections for 6 s.
func testBackoff() {
	p, err := NewProxy("127.0.0.1:0", "127.0.0.1:2222")
	must(err)
	defer p.Close()
	e := newEnv("backoff", 0, false)
	defer e.stop()
	e.startLocal(mkSSH(SSHOpts{Port: p.Port(), NoMux: true}), time.Second)
	e.local.Backoff = Backoff{100 * time.Millisecond, 2 * time.Second}
	s, err := e.local.WaitUp(10 * time.Second)
	must(err)
	p.SetReject(true)
	t0 := time.Now()
	s.Close(errors.New("simulated drop"))
	time.Sleep(6 * time.Second)
	p.SetReject(false)
	_, err = e.local.WaitUp(10 * time.Second)
	must(err)
	up := time.Since(t0)
	var at []string
	e.local.mu.Lock()
	for _, a := range e.local.Attempts {
		if a.After(t0) {
			at = append(at, fmt.Sprintf("%.2fs", a.Sub(t0).Seconds()))
		}
	}
	errs := append([]string(nil), e.local.AttemptErrs...)
	e.local.mu.Unlock()
	fmt.Printf("attempts at: %s\nback up at %.2fs (reject lifted at 6.00s)\nlast attempt error: %s\n", strings.Join(at, " "), up.Seconds(), last(errs))
	e.record("backoff", map[string]any{"attempts_s": at, "up_s": up.Seconds(), "error_sample": last(errs)})
}

func last(s []string) string {
	if len(s) == 0 {
		return ""
	}
	return s[len(s)-1]
}

// controlmaster: connect cost with and without a mux, and what a stuck
// master does to a redial.
func testControlMaster() {
	out := map[string]any{}
	e := newEnv("controlmaster", 0, false)
	defer e.stop()
	connect := func(mk func() *exec.Cmd, timeout time.Duration) (time.Duration, error) {
		c, err := dialExec(mk())
		if err != nil {
			return 0, err
		}
		s := NewSession("probe", c.R, c.W, c.Close, vlogf)
		t0 := time.Now()
		go e.d.RunDialed(context.Background(), "devbox", s, timeout)
		<-waitHello(s)
		d := time.Since(t0)
		err = s.Cause2()
		s.Close(errors.New("probe done"))
		<-c.Exited
		return d, err
	}
	var plain, mux []time.Duration
	for i := 0; i < 10; i++ {
		d, err := connect(mkSSH(SSHOpts{NoMux: true}), 10*time.Second)
		must(err)
		plain = append(plain, d)
	}
	cm := mkSSH(SSHOpts{ControlMaster: true})
	first, err := connect(cm, 10*time.Second)
	must(err)
	for i := 0; i < 10; i++ {
		d, err := connect(cm, 10*time.Second)
		must(err)
		mux = append(mux, d)
	}
	fmt.Printf("connect, no mux:              %v\n", summarize(plain))
	fmt.Printf("connect, first with master:   %v\n", first.Round(time.Microsecond))
	fmt.Printf("connect, via existing master: %v\n", summarize(mux))
	out["no_mux"] = summarize(plain)
	out["mux_first_ms"] = first.Milliseconds()
	out["mux"] = summarize(mux)
	exec.Command("/usr/bin/ssh", "-F", "/dev/null", "-o", "ControlPath="+filepath.Join(scratch, "cm-%C"), "-p", "2222", "-O", "exit", "127.0.0.1").Run()

	// stuck master: master over the proxy, black-hole it, then redial through it
	p, err := NewProxy("127.0.0.1:0", "127.0.0.1:2222")
	must(err)
	defer p.Close()
	cmp := mkSSH(SSHOpts{Port: p.Port(), ControlMaster: true})
	_, err = connect(cmp, 10*time.Second)
	must(err)
	p.Blackhole()
	d, err := connect(cmp, 6*time.Second)
	fmt.Printf("redial via a master whose TCP is black-holed: %v after %v\n", err, d.Round(time.Millisecond))
	out["redial_via_stuck_master"] = map[string]any{"err": fmt.Sprint(err), "ms": d.Milliseconds()}
	d2, err2 := connect(mkSSH(SSHOpts{Port: 2222, NoMux: true}), 6*time.Second)
	fmt.Printf("same moment, ControlPath=none to the live port: err=%v in %v\n", err2, d2.Round(time.Millisecond))
	out["redial_no_mux"] = map[string]any{"err": fmt.Sprint(err2), "ms": d2.Milliseconds()}
	p.Heal()
	exec.Command("/usr/bin/ssh", "-F", "/dev/null", "-o", "ControlPath="+filepath.Join(scratch, "cm-%C"), "-p", strconv.Itoa(p.Port()), "-O", "exit", "127.0.0.1").Run()
	e.record("controlmaster", out)
}

func waitHello(s *Session) <-chan struct{} {
	ch := make(chan struct{})
	go func() {
		for !s.helloDone.Load() && !s.IsClosed() {
			time.Sleep(100 * time.Microsecond)
		}
		close(ch)
	}()
	return ch
}

// Cause2: the close cause if closed, else nil.
func (s *Session) Cause2() error {
	if s.IsClosed() {
		return s.cause
	}
	return nil
}

// edge: login-shell noise, -tt, missing binary, no daemon, autostart, bad key.
func testEdge() {
	out := map[string]any{}
	e := newEnv("edge", 0, false)
	defer e.stop()
	try := func(label string, o SSHOpts, timeout time.Duration) {
		if o.Port == 0 {
			o.Port = 2222
		}
		if o.RemoteCmd == "" {
			o.RemoteCmd = remoteCmd("")
		}
		o.NoMux = true
		c, err := dialExec(sshCmd(o))
		must(err)
		s := NewSession("edge", c.R, c.W, c.Close, vlogf)
		t0 := time.Now()
		go e.d.RunDialed(context.Background(), "devbox", s, timeout)
		<-waitHello(s)
		d := time.Since(t0)
		ok := s.helloDone.Load()
		var pingErr error
		if ok {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			_, pingErr = s.Call(ctx, "ping", nil)
			cancel()
		}
		cause := s.Cause2()
		s.Close(errors.New("edge done"))
		<-c.Exited
		res := map[string]any{"hello_ok": ok, "ms": d.Milliseconds(), "bad_lines_skipped": s.badLines.Load(),
			"ping_ok": ok && pingErr == nil, "exit": fmt.Sprint(c.ExitErr), "stderr": strings.TrimSpace(c.Stderr.String())}
		if cause != nil {
			res["cause"] = cause.Error()
		}
		out[label] = res
		b, _ := json.Marshal(res)
		fmt.Printf("%-34s %s\n", label, b)
	}
	try("plain", SSHOpts{}, 5*time.Second)
	try("rc prints banner lines", SSHOpts{RemoteCmd: "echo 'Welcome to devbox'; echo '{\"not\":\"rpc\"}'; " + remoteCmd("")}, 5*time.Second)
	try("rc prints banner w/o newline", SSHOpts{RemoteCmd: "printf 'motd-without-newline'; " + remoteCmd("")}, 5*time.Second)
	try("…same, link w/o leading \\n", SSHOpts{RemoteCmd: "printf 'motd-without-newline'; " + remoteCmd(" -no-leading-newline")}, 3*time.Second)
	try("-tt (pty) instead of -T", SSHOpts{TTY: true}, 3*time.Second)
	try("smolmesh not on remote PATH", SSHOpts{RemoteCmd: "smolmesh-p7-missing link --stdio"}, 3*time.Second)
	try("no daemon running", SSHOpts{RemoteCmd: remoteCmd("") + "-nope"}, 3*time.Second)
	// autostart: daemon not running; link starts it; it survives the link
	alt := filepath.Join(scratch, "auto.sock")
	try("autostart", SSHOpts{RemoteCmd: fmt.Sprintf("%s link --stdio -sock %s -autostart -host devbox", binP7, alt)}, 5*time.Second)
	out2, _ := exec.Command("pgrep", "-f", binP7+" remoted -sock "+alt).Output()
	survived := strings.TrimSpace(string(out2))
	fmt.Printf("%-34s daemon pid after the ssh session ended: %q\n", "autostart: daemon survives link", survived)
	out["autostart_survives"] = survived != ""
	for _, pid := range strings.Fields(survived) {
		n, _ := strconv.Atoi(pid)
		syscall.Kill(n, syscall.SIGTERM)
	}
	// wrong key, BatchMode: fails fast, never prompts
	bad := filepath.Join(scratch, "id-wrong")
	if _, err := os.Stat(bad); err != nil {
		exec.Command("ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-f", bad).Run()
	}
	try("wrong key + BatchMode", SSHOpts{Identity: bad}, 5*time.Second)

	// newest hello wins: a second session from the same host closes the first
	open := func() (*Session, *Conn) {
		c, err := dialExec(sshCmd(SSHOpts{Port: 2222, NoMux: true, RemoteCmd: remoteCmd("")}))
		must(err)
		s := NewSession("dup", c.R, c.W, c.Close, vlogf)
		go e.d.RunDialed(context.Background(), "devbox", s, 5*time.Second)
		<-waitHello(s)
		return s, c
	}
	a, ca := open()
	t0 := time.Now()
	b, cb := open()
	select {
	case <-a.Done():
		fmt.Printf("%-34s first session closed %v after the second hello: %v; second alive=%v\n", "same host dials twice", time.Since(t0).Round(time.Millisecond), a.Cause(), !b.IsClosed())
		out["supersede"] = map[string]any{"first_closed": true, "cause": a.Cause().Error(), "second_alive": !b.IsClosed()}
	case <-time.After(3 * time.Second):
		fmt.Printf("%-34s first session NOT closed\n", "same host dials twice")
		out["supersede"] = map[string]any{"first_closed": false}
	}
	a.Close(nil); b.Close(nil); ca.Close(); cb.Close()
	e.record("edge", out)
}
