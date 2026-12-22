package a2a

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"iter"
	"strconv"
	"strings"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2asrv"

	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/wire"
)

// rpc serves one JSON-RPC call for one client (a2asrv.RequestHandler).
// agent is set for /agents/<name>: the call is that agent's.
type rpc struct {
	s       *Server
	client  *config.A2AClient
	agent   string
	limits  config.A2ALimits
	baseURL string
}

var _ a2asrv.RequestHandler = (*rpc)(nil)

func (h *rpc) principal() string { return h.client.Principal() }

// --- SendMessage, SendStreamingMessage ---

// metaAgent is metadata.agent, on the request or its message.
func metaAgent(req *a2a.SendMessageRequest) string {
	for _, m := range []map[string]any{req.Metadata, req.Message.Metadata} {
		if s, ok := m["agent"].(string); ok && s != "" {
			return s
		}
	}
	return ""
}

// create checks a SendMessage request and makes its task.
func (h *rpc) create(req *a2a.SendMessageRequest) (wire.Task, error) {
	if req.Message == nil {
		return wire.Task{}, a2a.NewError(a2a.ErrInvalidParams, "params.message is required")
	}
	m := req.Message
	target := h.agent
	if named := metaAgent(req); named != "" {
		if target != "" && named != target {
			return wire.Task{}, a2a.NewError(a2a.ErrInvalidParams, fmt.Sprintf("this is %s's endpoint, but metadata.agent says %s", target, named))
		}
		target = named
	}
	if target == "" {
		var names []string
		for _, c := range h.s.localCards(h.client) {
			names = append(names, c.Address)
		}
		return wire.Task{}, a2a.NewError(a2a.ErrInvalidParams, fmt.Sprintf("say which agent: set metadata.agent (one of %s), or POST to /agents/<name>", orNone(names)))
	}
	if m.TaskID != "" {
		return wire.Task{}, a2a.NewError(a2a.ErrUnsupportedOperation, fmt.Sprintf("an agentyard task takes one message, so %s can't be continued: send a new message (referenceTaskIds and the same contextId are fine)", m.TaskID))
	}
	text, err := messageText(m)
	if err != nil {
		return wire.Task{}, err
	}
	open := 0
	for _, t := range h.s.o.Backend.ExternalTasks(h.principal()) {
		if !closed(t.Status) {
			open++
		}
	}
	if open >= h.limits.MaxOpenTasks {
		return wire.Task{}, a2a.NewError(a2a.ErrUnauthorized, fmt.Sprintf("%s already has %d tasks open (a2a.limits.max_open_tasks): wait for one to finish, or cancel one", h.principal(), open))
	}
	t, err := h.s.o.Backend.SendExternal(h.principal(), target, text, m.ContextID)
	if err != nil {
		h.s.log.Warn("a2a: refused a task", "client", h.principal(), "agent", target, "why", err.Error())
		return wire.Task{}, mapErr(err)
	}
	h.s.log.Info(fmt.Sprintf("a2a: %s sent %s to %s", h.principal(), t.TaskID, target), "client", h.principal(), "task", t.TaskID, "agent", target, "trace", t.Trace, "bytes", len(text))
	return t, nil
}

// messageText is a message's text parts, and its data parts as JSON.
// Files aren't taken: the agent works in its own project folder.
func messageText(m *a2a.Message) (string, error) {
	var out []string
	for _, p := range m.Parts {
		switch c := p.Content.(type) {
		case a2a.Text:
			out = append(out, string(c))
		case a2a.Data:
			b, err := json.MarshalIndent(c.Value, "", "  ")
			if err != nil {
				return "", a2a.NewError(a2a.ErrInvalidParams, "a data part isn't JSON: "+err.Error())
			}
			out = append(out, "```json\n"+string(b)+"\n```")
		default:
			return "", a2a.NewError(a2a.ErrUnsupportedContentType, "agentyard agents take text and data parts, not files: put the file's path or contents in the text")
		}
	}
	text := strings.TrimSpace(strings.Join(out, "\n\n"))
	if text == "" {
		return "", a2a.NewError(a2a.ErrInvalidParams, "the message has no text: say what the agent should do")
	}
	return text, nil
}

func (h *rpc) SendMessage(ctx context.Context, req *a2a.SendMessageRequest) (a2a.SendMessageResult, error) {
	t, err := h.create(req)
	if err != nil {
		return nil, err
	}
	hist := historyLength(req.Config)
	if req.Config != nil && req.Config.ReturnImmediately {
		return toTask(t, hist), nil
	}
	// Blocking (A2A's default): until it's finished, the cap, or the
	// caller leaving. The task goes on either way.
	_, done, err := h.s.o.Backend.ExternalTask(h.principal(), t.TaskID)
	if err != nil {
		return nil, mapErr(err)
	}
	capT := time.NewTimer(h.s.o.MaxBlock)
	defer capT.Stop()
	select {
	case <-done:
	case <-capT.C:
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-h.s.ctx.Done():
	}
	v, _, err := h.s.o.Backend.ExternalTask(h.principal(), t.TaskID)
	if err != nil {
		return nil, mapErr(err)
	}
	h.logEnd(v)
	return toTask(v, hist), nil
}

func (h *rpc) SendStreamingMessage(ctx context.Context, req *a2a.SendMessageRequest) iter.Seq2[a2a.Event, error] {
	return func(yield func(a2a.Event, error) bool) {
		// Subscribe first, so no step is missed between the create and
		// the stream.
		var events <-chan progress.Event
		if h.s.o.Events != nil && req.Message != nil {
			target := h.agent
			if target == "" {
				target = metaAgent(req)
			}
			var stop func()
			events, stop = h.s.o.Events([]string{target})
			defer stop()
		}
		t, err := h.create(req)
		if err != nil {
			yield(nil, err)
			return
		}
		h.stream(ctx, t, historyLength(req.Config), events, yield)
	}
}

func (h *rpc) SubscribeToTask(ctx context.Context, req *a2a.SubscribeToTaskRequest) iter.Seq2[a2a.Event, error] {
	return func(yield func(a2a.Event, error) bool) {
		t, err := h.task(string(req.ID))
		if err != nil {
			yield(nil, err)
			return
		}
		if closed(t.Status) {
			yield(nil, a2a.NewError(a2a.ErrUnsupportedOperation, fmt.Sprintf("task %s is already %s: GetTask has its result", t.TaskID, t.Status)))
			return
		}
		var events <-chan progress.Event
		if h.s.o.Events != nil {
			var stop func()
			events, stop = h.s.o.Events([]string{t.To})
			defer stop()
		}
		h.stream(ctx, t, nil, events, yield)
	}
}

// stream sends the task, then a status update for each of its steps and
// each change of the target's state, then the reply as an artifact and
// the final status. It ends there, or when the caller leaves (the task
// goes on).
func (h *rpc) stream(ctx context.Context, t wire.Task, hist *int, events <-chan progress.Event, yield func(a2a.Event, error) bool) {
	b := h.s.o.Backend
	v, done, err := b.ExternalTask(h.principal(), t.TaskID)
	if err != nil {
		yield(nil, mapErr(err))
		return
	}
	h.s.log.Info(fmt.Sprintf("a2a: streaming %s to %s", v.TaskID, h.principal()), "client", h.principal(), "task", v.TaskID)
	if !yield(toTask(v, hist), nil) {
		return
	}
	last := progressKey(v)
	poll := time.NewTicker(h.s.o.Poll)
	defer poll.Stop()
	for !closed(v.Status) {
		var note *progress.Event
		select {
		case <-ctx.Done():
			h.s.log.Info(fmt.Sprintf("a2a: %s stopped streaming %s (the task goes on)", h.principal(), v.TaskID), "client", h.principal(), "task", v.TaskID)
			return
		case <-h.s.ctx.Done():
			return
		case <-done:
		case <-poll.C:
		case e, ok := <-events:
			if !ok {
				events = nil
				continue
			}
			if id, _ := e.Detail[progress.DetailTask].(string); id != v.TaskID || e.Step == progress.StepTaskCreated || e.Step == progress.StepTaskReturned {
				continue
			}
			note = &e
		}
		if v, _, err = b.ExternalTask(h.principal(), v.TaskID); err != nil {
			yield(nil, mapErr(err))
			return
		}
		if closed(v.Status) {
			break
		}
		key := progressKey(v)
		changed := key != last
		last = key
		// A step's own message, then the target's new state if it changed
		// too: folding the state into the step's event would lose its
		// text (the step message says nothing of it).
		if note != nil {
			meta := map[string]any{"status": v.Status, "peer_state": v.PeerState, "held": nullable(v.Held), "step": note.Step, "step_status": string(note.Status)}
			if !yield(statusEvent(v, note.Msg, meta), nil) {
				return
			}
		}
		if changed {
			meta := map[string]any{"status": v.Status, "peer_state": v.PeerState, "held": nullable(v.Held)}
			if !yield(statusEvent(v, openText(v), meta), nil) {
				return
			}
		}
	}
	if v.Status == wire.TaskCompleted {
		if !yield(&a2a.TaskArtifactUpdateEvent{TaskID: a2a.TaskID(v.TaskID), ContextID: v.Trace, Artifact: replyArtifact(v), LastChunk: true}, nil) {
			return
		}
	}
	final := a2a.NewStatusUpdateEvent(taskInfo(v), state(v), finalMessage(v))
	final.Metadata = map[string]any{"agentyard": taskMeta(v)}
	yield(final, nil)
	h.logEnd(v)
}

func statusEvent(v wire.Task, text string, meta map[string]any) *a2a.TaskStatusUpdateEvent {
	ev := a2a.NewStatusUpdateEvent(taskInfo(v), state(v), agentMessage(v, "", text))
	ev.Metadata = map[string]any{"agentyard": meta}
	return ev
}

func (h *rpc) logEnd(v wire.Task) {
	if !closed(v.Status) {
		return
	}
	h.s.log.Info(fmt.Sprintf("a2a: %s %s for %s", v.TaskID, v.Status, h.principal()), "client", h.principal(), "task", v.TaskID, "agent", v.To, "status", v.Status)
}

// progressKey changes when a stream has something new to say.
func progressKey(v wire.Task) string { return v.Status + "|" + v.Held + "|" + v.PeerState }

// --- GetTask, ListTasks, CancelTask ---

// task is a task the client sent (and, on /agents/<name>, that agent's).
func (h *rpc) task(id string) (wire.Task, error) {
	v, _, err := h.s.o.Backend.ExternalTask(h.principal(), id)
	if err == nil && h.agent != "" && v.To != h.agent {
		err = a2a.NewError(a2a.ErrTaskNotFound, fmt.Sprintf("task %s isn't %s's (it went to %s)", id, h.agent, v.To))
	}
	return v, mapErr(err)
}

func (h *rpc) GetTask(_ context.Context, req *a2a.GetTaskRequest) (*a2a.Task, error) {
	v, err := h.task(string(req.ID))
	if err != nil {
		return nil, err
	}
	return toTask(v, req.HistoryLength), nil
}

func (h *rpc) ListTasks(_ context.Context, req *a2a.ListTasksRequest) (*a2a.ListTasksResponse, error) {
	var all []*a2a.Task
	for _, v := range h.s.o.Backend.ExternalTasks(h.principal()) {
		t := toTask(v, req.HistoryLength)
		switch {
		case h.agent != "" && v.To != h.agent:
		case req.ContextID != "" && t.ContextID != req.ContextID:
		case req.Status != "" && t.Status.State != req.Status:
		default:
			if !req.IncludeArtifacts {
				t.Artifacts = nil
			}
			all = append(all, t)
		}
	}
	size := req.PageSize
	if size <= 0 || size > 100 {
		size = 50
	}
	from := 0
	if req.PageToken != "" {
		n, err := strconv.Atoi(req.PageToken)
		if err != nil || n < 0 || n > len(all) {
			return nil, a2a.NewError(a2a.ErrInvalidParams, "bad pageToken")
		}
		from = n
	}
	to := min(from+size, len(all))
	resp := &a2a.ListTasksResponse{Tasks: all[from:to], TotalSize: len(all), PageSize: size}
	if resp.Tasks == nil {
		resp.Tasks = []*a2a.Task{}
	}
	if to < len(all) {
		resp.NextPageToken = strconv.Itoa(to)
	}
	return resp, nil
}

func (h *rpc) CancelTask(_ context.Context, req *a2a.CancelTaskRequest) (*a2a.Task, error) {
	if _, err := h.task(string(req.ID)); err != nil {
		return nil, err
	}
	v, err := h.s.o.Backend.CancelExternal(h.principal(), string(req.ID))
	if err != nil {
		return nil, mapErr(err)
	}
	h.s.log.Info(fmt.Sprintf("a2a: %s cancelled %s", h.principal(), v.TaskID), "client", h.principal(), "task", v.TaskID, "agent", v.To)
	return toTask(v, nil), nil
}

// --- what isn't served ---

func (h *rpc) GetTaskPushConfig(context.Context, *a2a.GetTaskPushConfigRequest) (*a2a.PushConfig, error) {
	return nil, a2a.ErrPushNotificationNotSupported
}

func (h *rpc) ListTaskPushConfigs(context.Context, *a2a.ListTaskPushConfigRequest) (*a2a.ListTaskPushConfigResponse, error) {
	return nil, a2a.ErrPushNotificationNotSupported
}

func (h *rpc) CreateTaskPushConfig(context.Context, *a2a.PushConfig) (*a2a.PushConfig, error) {
	return nil, a2a.ErrPushNotificationNotSupported
}

func (h *rpc) DeleteTaskPushConfig(context.Context, *a2a.DeleteTaskPushConfigRequest) error {
	return a2a.ErrPushNotificationNotSupported
}

// GetExtendedAgentCard is the full card for this client: the mesh's, or
// the agent's on /agents/<name>.
func (h *rpc) GetExtendedAgentCard(context.Context, *a2a.GetExtendedAgentCardRequest) (*a2a.AgentCard, error) {
	if h.agent == "" {
		return h.s.meshCard(h.baseURL, h.client), nil
	}
	for _, c := range h.s.localCards(h.client) {
		if c.Address == h.agent {
			return h.s.agentCard(h.baseURL, c), nil
		}
	}
	return nil, a2a.NewError(a2a.ErrUnauthorized, fmt.Sprintf("%s has no peer %q", h.principal(), h.agent))
}

// --- agentyard tasks as A2A tasks ---

func closed(status string) bool {
	return status == wire.TaskCompleted || status == wire.TaskCanceled || status == wire.TaskFailed
}

// deniedWhy is the broker's error for a task the host user denied.
const deniedWhy = "denied by the host user"

// state maps a task's status to A2A's: held tasks (approval, inbound
// policy, pause) are still submitted; a denial is rejected.
func state(v wire.Task) a2a.TaskState {
	switch v.Status {
	case wire.TaskSubmitted, wire.TaskAwaitingApproval:
		return a2a.TaskStateSubmitted
	case wire.TaskWorking:
		return a2a.TaskStateWorking
	case wire.TaskCompleted:
		return a2a.TaskStateCompleted
	case wire.TaskCanceled:
		return a2a.TaskStateCanceled
	case wire.TaskFailed:
		if v.Error == deniedWhy {
			return a2a.TaskStateRejected
		}
		return a2a.TaskStateFailed
	}
	return a2a.TaskStateUnspecified
}

func taskInfo(v wire.Task) a2a.TaskInfo {
	return a2a.TaskInfo{TaskID: a2a.TaskID(v.TaskID), ContextID: v.Trace}
}

func agentMessage(v wire.Task, id, text string) *a2a.Message {
	m := a2a.NewMessage(a2a.MessageRoleAgent, a2a.NewTextPart(text))
	if id != "" {
		m.ID = id
	}
	m.TaskID, m.ContextID = a2a.TaskID(v.TaskID), v.Trace
	return m
}

// finalMessage is a finished task's status message: the reply's summary,
// or why it failed.
func finalMessage(v wire.Task) *a2a.Message {
	switch v.Status {
	case wire.TaskCompleted:
		return agentMessage(v, v.TaskID+"-reply", v.Summary)
	case wire.TaskCanceled, wire.TaskFailed:
		return agentMessage(v, v.TaskID+"-status", v.Error)
	}
	return agentMessage(v, "", openText(v))
}

// openText is an open task's status message: what the target is doing
// ("backend: working · Editing main.go"), or why agentyard holds it.
func openText(v wire.Task) string {
	if strings.HasPrefix(v.PeerState, v.To+": ") || strings.HasPrefix(v.PeerState, v.To+"#") {
		return v.PeerState // it names the agent already
	}
	switch {
	case v.Held != "":
		return v.To + ": " + v.PeerState
	case v.PeerState == "":
		return v.To + ": " + v.Status
	case v.Status == wire.TaskSubmitted:
		return fmt.Sprintf("queued for %s (%s)", v.To, v.PeerState)
	}
	return v.To + ": " + v.PeerState
}

// replyArtifact is a2a_reply as an A2A artifact: the summary as text,
// and the artifacts (files, commit, branch, tests, deviations, breaking)
// as data.
func replyArtifact(v wire.Task) *a2a.Artifact {
	parts := a2a.ContentParts{a2a.NewTextPart(v.Summary)}
	if a := v.Artifacts; a != nil {
		b, _ := json.Marshal(a)
		var m map[string]any
		_ = json.Unmarshal(b, &m)
		if len(m) > 0 {
			p := a2a.NewDataPart(m)
			p.MediaType = "application/json"
			parts = append(parts, p)
		}
	}
	return &a2a.Artifact{ID: "reply", Name: "reply", Description: v.To + "'s reply (a2a_reply)", Parts: parts}
}

func taskMeta(v wire.Task) map[string]any {
	return map[string]any{
		"from": v.From, "to": v.To, "trace": v.Trace, "status": v.Status,
		"peer_state": nullable(v.PeerState), "held": nullable(v.Held), "error": nullable(v.Error),
	}
}

func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func historyLength(c *a2a.SendMessageConfig) *int {
	if c == nil {
		return nil
	}
	return c.HistoryLength
}

// toTask is an agentyard task as an A2A task: id t-N, contextId its trace,
// the request in its history, and once completed the reply as both the
// final status message and the artifact "reply".
func toTask(v wire.Task, hist *int) *a2a.Task {
	now := time.Now().UTC().Truncate(time.Millisecond)
	t := &a2a.Task{
		ID: a2a.TaskID(v.TaskID), ContextID: v.Trace,
		Status:   a2a.TaskStatus{State: state(v), Message: finalMessage(v), Timestamp: &now},
		Metadata: map[string]any{"agentyard": taskMeta(v)},
	}
	if v.Status == wire.TaskCompleted {
		t.Artifacts = []*a2a.Artifact{replyArtifact(v)}
	}
	if (hist == nil || *hist > 0) && v.Message != "" {
		req := a2a.NewMessage(a2a.MessageRoleUser, a2a.NewTextPart(v.Message))
		req.ID, req.TaskID, req.ContextID = v.TaskID+"-request", t.ID, v.Trace
		t.History = []*a2a.Message{req}
	}
	return t
}

// mapErr turns a broker refusal into its A2A error.
func mapErr(err error) error {
	if err == nil {
		return nil
	}
	var ext interface{ ExternalCode() string }
	if !errors.As(err, &ext) {
		return err
	}
	kinds := map[string]error{
		"forbidden": a2a.ErrUnauthorized, "invalid": a2a.ErrInvalidParams,
		"not_found": a2a.ErrTaskNotFound, "not_cancelable": a2a.ErrTaskNotCancelable,
	}
	if k, ok := kinds[ext.ExternalCode()]; ok {
		return a2a.NewError(k, err.Error())
	}
	return err
}
