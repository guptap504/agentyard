// fakegemini: a scripted stand-in for the Gemini API (generativelanguage v1beta) so agy can be driven
// through tool calls, MCP calls, hooks and permission prompts with no model and no credential.
// agy points at it via GOOGLE_GEMINI_BASE_URL (modelProvider "gemini", any GEMINI_API_KEY).
//
// Script, read from the last user text of each request:
//
//	CALL:<suffix>:<json-args>   reply with a functionCall to the first declared tool whose name ends in <suffix>
//	SAY:<text>                  reply with that text
//	anything else               reply "PONG"
//
// After a functionResponse, reply "DONE <tool>: <first 200 chars of the response>".
// Every request is logged as one JSON line (path, header names, api-key header present, tool names, last part).
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"sort"
	"strings"
	"sync"
	"time"
)

var (
	mu   sync.Mutex
	logf *os.File
)

func record(v map[string]any) {
	v["t"] = time.Now().Format(time.RFC3339Nano)
	b, _ := json.Marshal(v)
	mu.Lock()
	defer mu.Unlock()
	logf.Write(append(b, '\n'))
}

type part = map[string]any

func lastPart(req map[string]any) (role string, p part) {
	cs, _ := req["contents"].([]any)
	for i := len(cs) - 1; i >= 0; i-- {
		c, _ := cs[i].(map[string]any)
		ps, _ := c["parts"].([]any)
		for j := len(ps) - 1; j >= 0; j-- {
			pp, _ := ps[j].(map[string]any)
			if pp == nil {
				continue
			}
			if _, ok := pp["thought"]; ok {
				continue
			}
			r, _ := c["role"].(string)
			return r, pp
		}
	}
	return "", nil
}

var dumped = map[string]bool{}

// dumpDecls records the full declaration of selected tools, once each.
func dumpDecls(req map[string]any) {
	ts, _ := req["tools"].([]any)
	for _, t := range ts {
		tm, _ := t.(map[string]any)
		fds, _ := tm["functionDeclarations"].([]any)
		for _, fd := range fds {
			f, _ := fd.(map[string]any)
			n, _ := f["name"].(string)
			if (n == "call_mcp_tool" || n == "ask_question" || n == "run_command") && !dumped[n] {
				dumped[n] = true
				record(map[string]any{"decl": f})
			}
		}
	}
}

func toolNames(req map[string]any) []string {
	var out []string
	ts, _ := req["tools"].([]any)
	for _, t := range ts {
		tm, _ := t.(map[string]any)
		fds, _ := tm["functionDeclarations"].([]any)
		for _, fd := range fds {
			f, _ := fd.(map[string]any)
			if n, ok := f["name"].(string); ok {
				out = append(out, n)
			}
		}
	}
	sort.Strings(out)
	return out
}

// lastUserText joins every text part of the last user content (agy appends system messages after the user's text).
func lastUserText(req map[string]any) string {
	// every user content after the last model content (agy may inject system messages as extra user contents)
	cs, _ := req["contents"].([]any)
	var texts []string
	for i := len(cs) - 1; i >= 0; i-- {
		c, _ := cs[i].(map[string]any)
		if r, _ := c["role"].(string); r == "model" {
			break
		}
		ps, _ := c["parts"].([]any)
		for _, pp := range ps {
			if m, ok := pp.(map[string]any); ok {
				if t, ok := m["text"].(string); ok {
					texts = append([]string{t}, texts...)
				}
			}
		}
	}
	return strings.Join(texts, "\n")
}

func reply(req map[string]any, tools []string) []part {
	_, p := lastPart(req)
	if fr, ok := p["functionResponse"].(map[string]any); ok {
		b, _ := json.Marshal(fr["response"])
		s := string(b)
		if len(s) > 200 {
			s = s[:200]
		}
		return []part{{"text": fmt.Sprintf("DONE %v: %s", fr["name"], s)}}
	}
	txt := lastUserText(req)
	// the user's text may be wrapped by agy; find our directive anywhere in it
	if i := strings.Index(txt, "CALL:"); i >= 0 {
		rest := txt[i+5:]
		if k := strings.Index(rest, ":"); k > 0 {
			suffix, js := rest[:k], strings.TrimSpace(rest[k+1:])
			if e := strings.LastIndex(js, "}"); e >= 0 {
				js = js[:e+1]
			}
			var args map[string]any
			if err := json.Unmarshal([]byte(js), &args); err != nil {
				return []part{{"text": "bad CALL args: " + err.Error()}}
			}
			for _, n := range tools {
				if strings.HasSuffix(n, suffix) {
					return []part{{"functionCall": map[string]any{"name": n, "args": args}}}
				}
			}
			return []part{{"text": "no tool ending in " + suffix + "; have " + strings.Join(tools, ",")}}
		}
	}
	if i := strings.Index(txt, "SAY:"); i >= 0 {
		say := txt[i+4:]
		if n := strings.IndexAny(say, "\n<"); n >= 0 {
			say = say[:n]
		}
		return []part{{"text": strings.TrimSpace(say)}}
	}
	return []part{{"text": "PONG"}}
}

func main() {
	addr := flag.String("addr", "127.0.0.1:8089", "listen address")
	out := flag.String("log", "/state/fakegemini.jsonl", "request log")
	flag.Parse()
	var err error
	if logf, err = os.OpenFile(*out, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); err != nil {
		log.Fatal(err)
	}
	http.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var hdrs []string
		for k := range r.Header {
			hdrs = append(hdrs, k)
		}
		sort.Strings(hdrs)
		var qk []string
		for k := range r.URL.Query() {
			qk = append(qk, k)
		}
		var req map[string]any
		_ = json.Unmarshal(body, &req)
		rec := map[string]any{"method": r.Method, "path": r.URL.Path, "query_keys": qk, "headers": hdrs,
			"api_key_header": r.Header.Get("x-goog-api-key") != "", "bytes": len(body)}
		path := r.URL.Path
		model := path
		if i := strings.LastIndex(path, "/models/"); i >= 0 {
			model = path[i+8:]
		}
		if j := strings.Index(model, ":"); j >= 0 {
			model = model[:j]
		}
		switch {
		case strings.HasSuffix(path, ":countTokens"):
			record(rec)
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"totalTokens": 42}`)
		case strings.HasSuffix(path, ":streamGenerateContent") || strings.HasSuffix(path, ":generateContent"):
			tools := toolNames(req)
			dumpDecls(req)
			role, lp := lastPart(req)
			parts := reply(req, tools)
			rec["model"], rec["tools"], rec["last_role"], rec["last_part"], rec["reply"] = model, tools, role, lp, parts
			if lp != nil {
				if t, ok := lp["text"].(string); ok && len(t) > 300 {
					rec["last_part"] = map[string]any{"text_head": t[:300], "text_len": len(t)}
				}
			}
			if si, ok := req["systemInstruction"]; ok {
				b, _ := json.Marshal(si)
				rec["system_len"] = len(b)
			}
			if ut := lastUserText(req); len(ut) > 0 {
				rec["user_text_len"] = len(ut)
				if len(ut) > 1500 {
					ut = ut[:1500]
				}
				rec["user_text"] = ut
			}
			record(rec)
			resp := map[string]any{
				"candidates":    []any{map[string]any{"content": map[string]any{"role": "model", "parts": parts}, "finishReason": "STOP", "index": 0}},
				"usageMetadata": map[string]any{"promptTokenCount": 100, "candidatesTokenCount": 5, "totalTokenCount": 105},
				"modelVersion":  model,
			}
			b, _ := json.Marshal(resp)
			if strings.HasSuffix(path, ":streamGenerateContent") {
				w.Header().Set("Content-Type", "text/event-stream")
				fmt.Fprintf(w, "data: %s\r\n\r\n", b)
			} else {
				w.Header().Set("Content-Type", "application/json")
				w.Write(b)
			}
		case strings.HasSuffix(path, "/models") && r.Method == "GET":
			record(rec)
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"models":[{"name":"models/gemini-3.1-pro","displayName":"fake","supportedGenerationMethods":["generateContent","countTokens"]}]}`)
		default:
			rec["body_head"] = string(body[:min(len(body), 300)])
			record(rec)
			http.Error(w, `{"error":{"code":404,"message":"fakegemini: not implemented","status":"NOT_FOUND"}}`, 404)
		}
	})
	log.Printf("fakegemini on %s, log %s", *addr, *out)
	log.Fatal(http.ListenAndServe(*addr, nil))
}
