package main

// Link protocol messages (daemon ↔ daemon). See README "Protocol".

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
)

const linkProto = 1

type HelloParams struct {
	Proto       int    `json:"proto"`
	MinProto    int    `json:"min_proto"`
	HostID      string `json:"host_id"`
	Incarnation string `json:"incarnation"` // random per daemon start: a change means the peer restarted
	Role        string `json:"role"`        // "dialer"
}

type HelloResult struct {
	Proto       int    `json:"proto"`
	HostID      string `json:"host_id"`
	Incarnation string `json:"incarnation"`
	Superseded  bool   `json:"superseded"` // an older session from the same host was closed
}

type Card struct {
	Name        string `json:"name"`
	Address     string `json:"address"`
	Description string `json:"description"`
	Harness     string `json:"harness"`
	State       string `json:"state"`
	Accepts     string `json:"accepts"`
}

// cards (request, acked): the full set this peer may see, replacing any
// earlier set. card (notification): one change. Version is per sender
// incarnation and goes up by one per change; a gap means "ask for a snapshot".
type CardsParams struct {
	Incarnation string `json:"incarnation"`
	Version     int64  `json:"version"`
	Cards       []Card `json:"cards"`
}

type CardParams struct {
	Incarnation string `json:"incarnation"`
	Version     int64  `json:"version"`
	Card        Card   `json:"card"`
}

// task (request, acked): idempotency key = task id, chosen by the sender.
type TaskParams struct {
	Key           string   `json:"key"`
	TaskID        string   `json:"task_id"`
	From          string   `json:"from"` // frontend@mac
	To            string   `json:"to"`   // trainer (local to the receiver)
	Text          string   `json:"text"`
	Payload       string   `json:"payload,omitempty"`
	PayloadSHA256 string   `json:"payload_sha256,omitempty"`
	WorkMs        int      `json:"work_ms"`
	ProgressMs    int      `json:"progress_ms,omitempty"`
	Trace         []string `json:"trace,omitempty"` // hops, for loops and audit
}

type TaskAck struct {
	TaskID   string `json:"task_id"`
	State    string `json:"state"` // working, completed, canceled
	Dup      bool   `json:"dup,omitempty"`
	Accepted int64  `json:"accepted_ns"`
}

// progress (notification, best effort): latest wins; lost ones don't matter.
type ProgressParams struct {
	TaskID string `json:"task_id"`
	Seq    int    `json:"seq"`
	Pct    int    `json:"pct"`
	Note   string `json:"note,omitempty"`
}

// cancel (request, acked): key "cancel:<task_id>".
type CancelParams struct {
	Key    string `json:"key"`
	TaskID string `json:"task_id"`
}

// reply (request, acked, from the task's owner back to the sender):
// key "reply:<task_id>". Exactly one reply reaches the caller.
type ReplyParams struct {
	Key             string `json:"key"`
	TaskID          string `json:"task_id"`
	State           string `json:"state"` // completed, canceled, failed
	Text            string `json:"text"`
	PayloadSHA256   string `json:"payload_sha256,omitempty"`
	PayloadLen      int    `json:"payload_len,omitempty"`
	Progresses      int    `json:"progresses"`
	ProgressDropped int    `json:"progress_dropped"`
	Resumed         bool   `json:"resumed_after_restart,omitempty"`
	DoneNs          int64  `json:"done_ns"`
}

func randID(n int) string {
	b := make([]byte, n)
	rand.Read(b)
	return hex.EncodeToString(b)
}

func sha(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}
