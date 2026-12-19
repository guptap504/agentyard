package progress

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

var update = flag.Bool("update", false, "rewrite the golden files")

var t0 = time.Date(2026, 12, 17, 18, 35, 0, 0, time.UTC)

// sample is a cold start of tessera with a failed second agent: every
// marker, a sub-step with output, durations, a hint.
func sample() []Event {
	at := func(s float64) time.Time { return t0.Add(time.Duration(s * float64(time.Second))) }
	return []Event{
		{Time: at(0), Agent: "tessera", Op: OpUp, Step: StepSpec, Status: OK, Msg: "claude, model haiku, permissions skip, template 3f2a9c1b04de", Detail: map[string]any{"harness": "claude", "model": "haiku"}},
		{Time: at(0), Agent: "tessera", Op: OpUp, Step: StepTemplate, Status: Start, Msg: "building template 3f2a9c1b04de: it isn't cached (about a minute, once per toolchain)"},
		{Time: at(0.1), Agent: "tessera", Op: OpUp, Step: StepTemplateStep, Status: Start, Msg: "1/2 machine start (runs init)", Detail: map[string]any{"i": 1, "of": 2}},
		{Time: at(3), Agent: "tessera", Op: OpUp, Step: StepTemplateOutput, Status: Info, Msg: "+ apt-get install -y git"},
		{Time: at(48.2), Agent: "tessera", Op: OpUp, Step: StepTemplateStep, Status: OK, Msg: "1/2 machine start (runs init)", Elapsed: 48100 * time.Millisecond},
		{Time: at(51.3), Agent: "tessera", Op: OpUp, Step: StepTemplate, Status: OK, Msg: "built template 3f2a9c1b04de", Elapsed: 51300 * time.Millisecond},
		{Time: at(51.9), Agent: "tessera", Op: OpUp, Step: StepVM, Status: OK, Msg: "created tessera-agent (new) from template 3f2a9c1b04de", Elapsed: 600 * time.Millisecond},
		{Time: at(51.9), Agent: "tessera", Op: OpUp, Step: StepVM, Status: Info, Msg: "egress: api.anthropic.com, github.com"},
		{Time: at(52), Agent: "cache", Op: OpUp, Step: StepCreds, Status: Skip, Msg: "no credentials to project"},
		{Time: at(52), Agent: "cache", Op: OpUp, Step: StepVM, Status: Fail, Msg: "start failed at vm (retrying in 30s): smolvm machine create: no space left",
			Detail: map[string]any{DetailError: "smolvm machine create: no space left", DetailHint: "agentyard log --agent cache"}, Elapsed: 200 * time.Millisecond},
		{Time: at(54.4), Agent: "tessera", Op: OpUp, Step: StepReady, Status: OK, Msg: "idle and ready", Detail: map[string]any{DetailState: "idle"}, Elapsed: 54400 * time.Millisecond},
	}
}

func golden(t *testing.T, name, got string) {
	t.Helper()
	path := filepath.Join("testdata", name+".golden")
	if *update {
		os.MkdirAll("testdata", 0o755)
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v (go test -update)", err)
	}
	if got != string(want) {
		t.Errorf("%s:\n--- got\n%s\n--- want\n%s", name, got, want)
	}
}

func TestRenderGolden(t *testing.T) {
	for _, tc := range []struct {
		name string
		o    RenderOptions
	}{
		{"render.color", RenderOptions{Color: true, Agents: []string{"tessera", "cache"}}},
		{"render.color-verbose", RenderOptions{Color: true, Verbose: true}},
		{"render.plain", RenderOptions{}},
		{"render.quiet", RenderOptions{Quiet: true}},
		{"render.time", RenderOptions{Time: true, Loc: time.FixedZone("IST", 5*3600+1800)}},
		{"render.json", RenderOptions{JSON: true}},
		{"render.json-verbose", RenderOptions{JSON: true, Verbose: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			r := NewRenderer(&buf, tc.o)
			for _, e := range sample() {
				r.Event(e)
			}
			got := buf.String()
			if !tc.o.Color && strings.Contains(got, "\x1b[") {
				t.Errorf("colour without Color:\n%q", got)
			}
			golden(t, tc.name, got)
		})
	}
}

// The JSON field names are a contract: every field, always (null when
// absent), and a round trip keeps the event.
func TestEventJSON(t *testing.T) {
	e := sample()[9]
	b, err := json.Marshal(e)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	json.Unmarshal(b, &m)
	var keys []string
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	if want := []string{"agent", "detail", "elapsed_ms", "msg", "op", "status", "step", "time"}; !slices.Equal(keys, want) {
		t.Errorf("keys = %v, want %v", keys, want)
	}
	if m["elapsed_ms"] != 200.0 || m["status"] != "fail" || m["step"] != "vm" || m["op"] != "up" {
		t.Errorf("event JSON = %s", b)
	}
	var back Event
	if err := json.Unmarshal(b, &back); err != nil {
		t.Fatal(err)
	}
	if back.Elapsed != e.Elapsed || back.Str(DetailHint) != e.Str(DetailHint) || !back.Time.Equal(e.Time) || !back.Final() {
		t.Errorf("round trip: %+v", back)
	}
	b, _ = json.Marshal(Event{Agent: "a", Step: StepSpec, Status: OK})
	if !strings.Contains(string(b), `"detail":null`) || !strings.Contains(string(b), `"elapsed_ms":null`) {
		t.Errorf("absent values: %s", b)
	}
}

func TestReporter(t *testing.T) {
	var got []Event
	now := t0
	r := NewReporter(SinkFunc(func(e Event) { got = append(got, e) }), "a", OpRestart, func() time.Time { return now })
	r.Start(StepTemplate, "building", nil)
	now = now.Add(2 * time.Second)
	r.OK(StepTemplate, "built", nil)
	r.Begin(StepVM)
	now = now.Add(time.Second)
	r.Fail(StepVM, "", errors.New("boom"), "do this", map[string]any{"x": 1})
	if len(got) != 3 || got[1].Elapsed != 2*time.Second || got[2].Elapsed != time.Second || got[2].Msg != "boom" ||
		got[2].Str(DetailError) != "boom" || got[2].Str(DetailHint) != "do this" || got[2].Op != OpRestart || !r.Failed() || r.Current() != StepVM {
		t.Errorf("events = %+v", got)
	}
	if r.Total() != 3*time.Second {
		t.Errorf("total = %v", r.Total())
	}
	var nilRep *Reporter // drivers report through From(ctx), which may be nil
	nilRep.Start(StepVM, "x", nil)
	nilRep.Fail(StepVM, "x", nil, "", nil)
	if From(t.Context()) != nil || From(With(t.Context(), r)) != r {
		t.Error("From/With")
	}
}

func TestHub(t *testing.T) {
	var logBuf bytes.Buffer
	h := &Hub{Log: slog.New(slog.NewJSONHandler(&logBuf, nil))}
	all, cancelAll := h.Subscribe(nil)
	one, cancelOne := h.Subscribe([]string{"b"})
	for _, e := range sample()[:2] {
		h.Emit(e)
	}
	h.Emit(Event{Time: t0, Agent: "b", Step: StepVM, Status: Fail, Msg: "no"})
	h.Emit(Event{Time: t0, Agent: "b", Step: StepTemplateOutput, Status: Info, Msg: "verbose"})
	if n := len(all); n != 4 {
		t.Errorf("all got %d", n)
	}
	if e := <-one; e.Agent != "b" || len(one) != 1 {
		t.Errorf("one got %+v and %d more", e, len(one))
	}
	cancelOne()
	cancelOne() // twice is fine
	<-one       // the verbose event, still buffered
	if _, ok := <-one; ok {
		t.Error("cancel didn't close")
	}
	if h.Subscribers() != 1 {
		t.Errorf("subscribers = %d", h.Subscribers())
	}
	// A full subscriber never blocks the emitter.
	for range SubscriberBuffer + 10 {
		h.Emit(Event{Agent: "c"})
	}
	cancelAll()
	lines := strings.Split(strings.TrimSpace(logBuf.String()), "\n")
	if len(lines) < 3 || !strings.Contains(lines[0], `"msg":"claude, model haiku`) || !strings.Contains(lines[0], `"agent":"tessera"`) ||
		!strings.Contains(lines[0], `"step":"spec"`) || !strings.Contains(lines[2], `"level":"WARN"`) {
		t.Errorf("log:\n%s", strings.Join(lines[:min(3, len(lines))], "\n"))
	}
	if strings.Contains(logBuf.String(), "verbose") {
		t.Error("build output logged at info level")
	}
}

func TestHubConcurrent(t *testing.T) {
	h := &Hub{}
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Add(2)
		go func() {
			defer wg.Done()
			c, cancel := h.Subscribe(nil)
			for range 10 {
				select {
				case <-c:
				default:
				}
			}
			cancel()
		}()
		go func() {
			defer wg.Done()
			for range 100 {
				h.Emit(Event{Agent: string(rune('a' + i))})
			}
		}()
	}
	wg.Wait()
}

func TestColorEnabled(t *testing.T) {
	env := func(kv ...string) func(string) string {
		return func(k string) string {
			for i := 0; i+1 < len(kv); i += 2 {
				if kv[i] == k {
					return kv[i+1]
				}
			}
			return ""
		}
	}
	for _, tc := range []struct {
		mode string
		tty  bool
		env  func(string) string
		want bool
	}{
		{"auto", true, env(), true},
		{"auto", false, env(), false},
		{"auto", true, env("NO_COLOR", "1"), false},
		{"auto", true, env("TERM", "dumb"), false},
		{"always", false, env("NO_COLOR", "1"), true},
		{"never", true, env(), false},
	} {
		if got, err := ColorEnabled(tc.mode, tc.tty, tc.env); err != nil || got != tc.want {
			t.Errorf("%s tty=%v: %v %v", tc.mode, tc.tty, got, err)
		}
	}
	if _, err := ColorEnabled("sometimes", true, env()); err == nil {
		t.Error("bad mode accepted")
	}
}

func TestDur(t *testing.T) {
	for d, want := range map[time.Duration]string{400 * time.Millisecond: "0.4s", 12345 * time.Millisecond: "12.3s", 65 * time.Second: "1m05s"} {
		if got := Dur(d); got != want {
			t.Errorf("Dur(%v) = %s", d, got)
		}
	}
}

// taskSample is a delegation's events, as the broker emits them, with a
// state change, a held task, a failure and a stop.
func taskSample() []Event {
	at := func(s float64) time.Time { return t0.Add(time.Duration(s * float64(time.Second))) }
	td := func(extra map[string]any) map[string]any {
		d := map[string]any{DetailTask: "t-1", "from": "frontend", "to": "backend", "trace": "tr-1"}
		for k, v := range extra {
			d[k] = v
		}
		return d
	}
	return []Event{
		{Time: at(0), Agent: "backend", Op: OpTasks, Step: StepTaskCreated, Status: Start, Msg: "t-1 from frontend: “Add page and page_size to GET /users”", Detail: td(nil)},
		{Time: at(0), Agent: "backend", Op: OpTasks, Step: StepTaskHeld, Status: Info, Msg: "t-1 from frontend held: you're at the pane: auto asks first (agentyard accept)", Detail: td(nil)},
		{Time: at(4), Agent: "backend", Op: OpTasks, Step: StepTaskCheckpoint, Status: OK, Msg: "t-1 from frontend: checkpointed ~/code/backend at 5d2c1e0", Detail: td(nil)},
		{Time: at(4.3), Agent: "backend", Op: OpTasks, Step: StepTaskDelivered, Status: OK, Msg: "t-1 from frontend: delivered in 4.3s (typed into its pane)", Detail: td(nil), Elapsed: 4300 * time.Millisecond},
		{Time: at(4.3), Agent: "backend", Op: OpTasks, Step: StepTaskWorking, Status: Info, Msg: "t-1 from frontend: backend is working on it", Detail: td(nil)},
		{Time: at(30), Agent: "backend", Op: OpTasks, Step: StepTaskReplied, Status: OK, Msg: "t-1 from frontend: replied in 30s (commit a1ed283)", Detail: td(nil), Elapsed: 30 * time.Second},
		{Time: at(30), Agent: "frontend", Op: OpTasks, Step: StepTaskReturned, Status: OK, Msg: "t-1 to backend: reply returned to frontend's waiting a2a_send_task after 30s", Detail: td(nil)},
		{Time: at(30), Agent: "backend", Op: OpState, Step: StepState, Status: Info, Msg: "idle", Detail: map[string]any{DetailState: "idle"}},
		{Time: at(40), Agent: "backend", Op: OpTasks, Step: StepTaskFailed, Status: Fail, Msg: "t-2 from frontend failed: stopped by user", Detail: td(map[string]any{DetailTask: "t-2"})},
		{Time: at(40), Agent: "backend", Op: OpStop, Step: StepStopped, Status: OK, Msg: "stopped (agentyard stop): stopped its VM backend-agent", Elapsed: 900 * time.Millisecond},
	}
}

// Task, state and stop events print as readable lines: "task" in the step
// column, their own times in the message, never final.
func TestRenderTasksGolden(t *testing.T) {
	for _, tc := range []struct {
		name string
		o    RenderOptions
	}{
		{"render.tasks.plain", RenderOptions{Agents: []string{"frontend", "backend"}}},
		{"render.tasks.time", RenderOptions{Time: true, Loc: time.UTC, Agents: []string{"frontend", "backend"}}},
		{"render.tasks.color", RenderOptions{Color: true, Agents: []string{"frontend", "backend"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			r := NewRenderer(&buf, tc.o)
			for _, e := range taskSample() {
				if e.Final() {
					t.Errorf("%s %s is final", e.Step, e.Status)
				}
				r.Event(e)
			}
			golden(t, tc.name, buf.String())
		})
	}
	var buf bytes.Buffer
	r := NewRenderer(&buf, RenderOptions{})
	r.Event(Event{Agent: "a", Step: StepVM, Status: Info, Msg: "mounts: /workspace ← ~/x, and 1 more (/state)", Detail: map[string]any{DetailFull: "mounts: /workspace ← ~/x, /state ← ~/s"}})
	NewRenderer(&buf, RenderOptions{Verbose: true}).Event(Event{Agent: "a", Step: StepVM, Status: Info, Msg: "short", Detail: map[string]any{DetailFull: "mounts: every one"}})
	if got := buf.String(); got != "a  · vm        mounts: /workspace ← ~/x, and 1 more (/state)\na  · vm        mounts: every one\n" {
		t.Errorf("full with -v:\n%s", got)
	}
}

// The hub sends a task event to subscribers of its sender and its target,
// and replays remembered events: since a time, or the last n.
func TestHubReplayAndInvolves(t *testing.T) {
	h := &Hub{}
	for _, e := range taskSample() {
		h.Emit(e)
	}
	h.Emit(Event{Time: t0, Agent: "backend", Op: OpUp, Step: StepTemplateOutput, Status: Info, Msg: "build noise"})
	got := func(c <-chan Event) []string {
		var out []string
		for {
			select {
			case e := <-c:
				out = append(out, e.Agent+" "+e.Step)
			default:
				return out
			}
		}
	}
	c, cancel := h.SubscribeReplay([]string{"frontend"}, Replay{Since: t0})
	fe := got(c)
	cancel()
	// frontend is in every t-1/t-2 event (as sender), not in backend's state or stop.
	if len(fe) != 8 || slices.Contains(fe, "backend state") || slices.Contains(fe, "backend stopped") {
		t.Errorf("frontend's replay = %q", fe)
	}
	c, cancel = h.SubscribeReplay(nil, Replay{Last: 2})
	if last := got(c); !slices.Equal(last, []string{"backend task.failed", "backend stopped"}) {
		t.Errorf("last 2 = %q", last)
	}
	cancel()
	c, cancel = h.SubscribeReplay(nil, Replay{Since: t0.Add(35 * time.Second)})
	if n := len(got(c)); n != 2 {
		t.Errorf("since +35s: %d events", n)
	}
	cancel()
	c, cancel = h.Subscribe(nil)
	if n := len(got(c)); n != 0 {
		t.Errorf("a plain subscription replayed %d", n)
	}
	h.Emit(Event{Agent: "x", Step: StepSpec, Status: OK})
	if n := len(got(c)); n != 1 {
		t.Errorf("live after replay: %d", n)
	}
	cancel()
	for range HistorySize + 10 {
		h.Emit(Event{Time: t0, Agent: "x", Step: StepSpec, Status: OK})
	}
	c, cancel = h.SubscribeReplay(nil, Replay{Since: t0.Add(-time.Hour)})
	if n := len(got(c)); n != SubscriberBuffer/2 {
		t.Errorf("a full ring replays %d", n)
	}
	cancel()
}
