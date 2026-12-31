package connectors

import (
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"strings"
	"testing"
	"time"

	"golang.org/x/oauth2"
)

// asked is a request to the stand-in for Google.
type asked struct {
	*http.Request
	at   string // METHOD path
	body string
}

// signedIn is a set with a connector of Google's that's signed in, and what it
// asked for. answer gives a status and a body.
func signedIn(t *testing.T, name, host string, answer func(asked) (int, string)) (try func(tool, input string) (string, error), all *[]asked) {
	t.Helper()
	all = new([]asked)
	at := service(t, func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		a := asked{r, r.Method + " " + r.URL.EscapedPath(), string(b)}
		*all = append(*all, a)
		if r.Header.Get("Authorization") != "Bearer access-1" || r.Header.Get("X-Host") != host {
			w.WriteHeader(401)
			return
		}
		status, body := answer(a)
		if status == 0 {
			status, body = 404, `{"error":{"code":404,"message":"Not found."}}`
		}
		if strings.HasPrefix(strings.TrimSpace(body), "{") || strings.HasPrefix(body, "[") {
			w.Header().Set("Content-Type", "application/json; charset=UTF-8")
		} else {
			w.Header().Set("Content-Type", "text/plain")
		}
		w.WriteHeader(status)
		fmt.Fprint(w, body)
	})
	s := shared(t, name)
	s.client = to(at)
	c, err := s.get(name)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.hold(idOf(s, name), c, held{ClientID: "id-1", Tok: &oauth2.Token{AccessToken: "access-1", RefreshToken: "refresh-1", Expiry: time.Now().Add(time.Hour)}}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetAccess(idOf(s, name), "web", Write); err != nil {
		t.Fatal(err)
	}
	return func(tool, input string) (string, error) { return use(s, name, tool, input) }, all
}

// fails checks that a call isn't made, for the reason it says.
func fails(t *testing.T, try func(tool, input string) (string, error), tool, input, why string) {
	t.Helper()
	if got, err := try(tool, input); err == nil || !strings.Contains(err.Error(), why) {
		t.Errorf("%s %s: %s, %v; not %q", tool, input, got, err, why)
	}
}

func same(t *testing.T, got, want string) {
	t.Helper()
	var a, b any
	if json.Unmarshal([]byte(got), &a) != nil || json.Unmarshal([]byte(want), &b) != nil {
		t.Errorf("%q isn't JSON", got)
		return
	}
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	if string(x) != string(y) {
		t.Errorf("\n%s, not\n%s", x, y)
	}
}

func TestGoogleDrive(t *testing.T) {
	long := strings.Repeat("é", 30_000)
	kinds := map[string]string{"doc1": "application/vnd.google-apps.document", "sheet1": "application/vnd.google-apps.spreadsheet", "txt1": "text/plain", "json1": "application/json", "pdf1": "application/pdf", "dir1": "application/vnd.google-apps.folder", "long1": "text/markdown"}
	try, all := signedIn(t, "google_drive", "www.googleapis.com", func(a asked) (int, string) {
		q := a.URL.Query()
		id := strings.TrimPrefix(a.URL.Path, "/drive/v3/files/")
		switch {
		case a.at == "GET /drive/v3/files":
			return 200, `{"nextPageToken":"n","files":[{"id":"doc1","name":"Plan","mimeType":"application/vnd.google-apps.document","size":"12","owners":[{"displayName":"Ann"}]}]}`
		case a.at == "GET /drive/v3/files/doc1/export" && q.Get("mimeType") == "text/markdown":
			return 200, "\ufeff# Plan"
		case a.at == "GET /drive/v3/files/link1":
			return 200, `{"id":"link1","name":"L","mimeType":"application/vnd.google-apps.shortcut","shortcutDetails":{"targetId":"doc1"}}`
		case q.Get("alt") == "media":
			return 200, map[string]string{"txt1": "plain", "json1": `{"b":1,"a":null}`, "long1": long}[id]
		case a.Method == "GET" && kinds[id] != "":
			return 200, fmt.Sprintf(`{"id":%q,"name":"Plan","mimeType":%q,"webViewLink":"https://x/%s","parents":["old"]}`, id, kinds[id], id)
		case a.Method == "POST" || a.Method == "PATCH":
			return 200, `{"id":"new","name":"Plan","webViewLink":"https://x/new"}`
		}
		return 0, ""
	})
	last := func() asked { return (*all)[len(*all)-1] }

	got, err := try("search", `{"query":"name contains 'a' or name contains 'b'"}`)
	if err != nil {
		t.Fatal(err)
	}
	same(t, got, `{"files":[{"id":"doc1","name":"Plan","type":"application/vnd.google-apps.document","bytes":12,"owner":"Ann"}],"more":true}`)
	if q := last().URL.Query(); q.Get("q") != "(name contains 'a' or name contains 'b') and trashed = false" || q.Get("orderBy") == "" || q.Get("supportsAllDrives") != "true" {
		t.Errorf("%v", q)
	}
	if _, err := try("search", `{"query":"fullText contains 'x'","limit":5000}`); err != nil || last().URL.Query().Has("orderBy") || last().URL.Query().Get("pageSize") != "100" {
		t.Errorf("%v %v", last().URL, err)
	}

	for id, want := range map[string]string{"doc1": "# Plan", "link1": "# Plan", "https://docs.google.com/document/d/doc1/edit#x": "# Plan", "txt1": "plain", "json1": `{\"b\":1}`} {
		if got, err := try("read", fmt.Sprintf(`{"file":%q}`, id)); err != nil || !strings.Contains(got, `"text":"`+want+`"`) {
			t.Errorf("%s: %s, %v", id, got, err)
		}
	}
	fails(t, try, "read", `{"file":"pdf1"}`, "https://x/pdf1")
	fails(t, try, "read", `{"file":"dir1"}`, "'dir1' in parents")
	fails(t, try, "read", `{"file":"../about"}`, "no id or link")
	// All of a long one, in parts that don't end inside a character.
	whole, from := "", 1
	for range 5 {
		var part struct {
			Text string
			Next int
		}
		got, err := try("read", fmt.Sprintf(`{"file":"long1","from":%d}`, from))
		if err != nil || json.Unmarshal([]byte(got), &part) != nil {
			t.Fatalf("%.200s %v", got, err)
		}
		whole += part.Text
		if from = part.Next; from == 0 {
			break
		}
	}
	if whole != long {
		t.Errorf("%d bytes of %d", len(whole), len(long))
	}

	for kind, want := range map[string][2]string{"doc": {"application/vnd.google-apps.document", "text/markdown"}, "sheet": {"application/vnd.google-apps.spreadsheet", "text/csv"}, "file": {"", "application/json"}} {
		text := "--agentyard\r\n\r\n√ --agentyard--"
		in, _ := json.Marshal(map[string]string{"name": "a.json", "kind": kind, "text": text, "folder": "https://drive.google.com/drive/folders/dir1?usp=x"})
		if _, err := try("create", string(in)); err != nil {
			t.Fatal(err)
		}
		r := last()
		_, p, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
		m := multipart.NewReader(strings.NewReader(r.body), p["boundary"])
		one, err := m.NextPart()
		if err != nil {
			t.Fatal(err)
		}
		var info struct {
			Name, MimeType string
			Parents        []string
		}
		_ = json.NewDecoder(one).Decode(&info)
		two, err := m.NextPart()
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(two)
		_, end := m.NextPart()
		if r.at != "POST /upload/drive/v3/files" || r.URL.Query().Get("uploadType") != "multipart" || info.Name != "a.json" || info.MimeType != want[0] || len(info.Parents) != 1 || info.Parents[0] != "dir1" ||
			!strings.HasPrefix(two.Header.Get("Content-Type"), want[1]) || string(b) != text || end != io.EOF {
			t.Errorf("%s: %s %+v %v %q %v", kind, r.at, info, two.Header, b, end)
		}
	}
	fails(t, try, "create", `{"name":"x","text":"x","kind":"slides"}`, "kind is")

	n := len(*all)
	for tool, more := range map[string]string{"replace": `,"text":"x"`, "move": `,"new_name":"x"`, "trash": "", "share": `,"email":"a@example.com","role":"reader"`} {
		fails(t, try, tool, `{"file":"doc1","name":"plan"`+more+`}`, `is named "Plan"`)
	}
	for _, a := range (*all)[n:] {
		if a.Method != "GET" {
			t.Errorf("it changed one with another name: %s", a.at)
		}
	}
	if _, err := try("replace", `{"file":"doc1","name":"Plan","text":"# New"}`); err != nil || last().at != "PATCH /upload/drive/v3/files/doc1" || last().body != "# New" || last().Header.Get("Content-Type") != "text/markdown" {
		t.Errorf("%+v %v", last(), err)
	}
	fails(t, try, "replace", `{"file":"sheet1","name":"Plan","text":"x"}`, "Google Sheets connector")
	fails(t, try, "replace", `{"file":"pdf1","name":"Plan","text":"x"}`, "application/pdf")
	if _, err := try("move", `{"file":"doc1","name":"Plan","folder":"root"}`); err != nil || last().URL.Query().Get("addParents") != "root" || last().URL.Query().Get("removeParents") != "old" || last().body != `{"name":"Plan"}` {
		t.Errorf("%v %s %v", last().URL, last().body, err)
	}
	if _, err := try("trash", `{"file":"doc1","name":"Plan"}`); err != nil || last().at != "PATCH /drive/v3/files/doc1" || last().body != `{"trashed":true}` {
		t.Errorf("%+v %v", last(), err)
	}
	if _, err := try("share", `{"file":"doc1","name":"Plan","email":"a@example.com","role":"reader"}`); err != nil || last().body != `{"emailAddress":"a@example.com","role":"reader","type":"user"}` {
		t.Errorf("%+v %v", last(), err)
	}
	fails(t, try, "share", `{"file":"doc1","name":"Plan","email":"a@example.com","role":"owner"}`, "role is")
	if _, err := try("create_folder", `{"name":"F"}`); err != nil || last().body != `{"mimeType":"application/vnd.google-apps.folder","name":"F"}` {
		t.Errorf("%+v %v", last(), err)
	}
}

func TestGoogleCalendar(t *testing.T) {
	const day = `{"id":"%s","summary":"%s","start":{"date":"%s"},"end":{"date":"%s"}}`
	timed := `{"id":"e1","summary":"Review","start":{"dateTime":"2027-03-01T09:00:00+01:00"},"end":{"dateTime":"2027-03-01T10:00:00+01:00"},"attendees":[{"email":"Ann@example.com","displayName":"Ann","responseStatus":"accepted"},{"email":"me@example.com","self":true,"responseStatus":"needsAction"}],"description":"<b>Bring</b> notes"}`
	list := ""
	try, all := signedIn(t, "google_calendar", "www.googleapis.com", func(a asked) (int, string) {
		switch p := strings.TrimPrefix(a.URL.EscapedPath(), "/calendar/v3"); {
		case p == "/users/me/calendarList":
			return 200, `{"items":[{"id":"me@example.com","summary":"Me","primary":true,"accessRole":"owner","timeZone":"Europe/Berlin"}]}`
		case p == "/calendars/primary":
			return 200, `{"timeZone":"Europe/Berlin"}`
		case p == "/freeBusy":
			return 200, `{"calendars":{"primary":{"busy":[]},"ann@example.com":{"busy":[{"start":"a","end":"b"}]},"x@example.com":{"errors":[{"reason":"notFound"}]}}}`
		case p == "/calendars/primary/events" && a.Method == "GET":
			return 200, `{"timeZone":"Europe/Berlin","items":[` + list + `]}`
		case p == "/calendars/primary/events/e1" && a.Method == "DELETE":
			return 204, ""
		case strings.HasSuffix(p, "/events/e1") || p == "/calendars/primary/events":
			return 200, timed
		case p == "/calendars/primary/events/d1":
			return 200, fmt.Sprintf(day, "d1", "Trip", "2027-03-01", "2027-03-03")
		case p == "/calendars/primary/events/gone":
			return 200, `{"id":"gone","status":"cancelled"}`
		}
		return 0, ""
	})
	last := func() asked { return (*all)[len(*all)-1] }
	ids := func(input string) string {
		t.Helper()
		got, err := try("events", input)
		var x struct {
			Events []struct{ ID, Start, End string }
			More   bool
			Now    string
		}
		if err != nil || json.Unmarshal([]byte(got), &x) != nil || x.Now == "" {
			t.Fatalf("%s %v", got, err)
		}
		out := []string{}
		for _, e := range x.Events {
			out = append(out, e.ID+" "+e.Start+" "+e.End)
		}
		return strings.Join(out, ", ") + map[bool]string{true: " and more"}[x.More]
	}

	// Of what Google gives for a day anywhere on Earth, only that day's.
	list = strings.Join([]string{
		fmt.Sprintf(day, "before", "x", "2027-02-27", "2027-02-28"), // on the 27th
		`{"id":"midnight","start":{"dateTime":"2027-02-27T22:00:00+01:00"},"end":{"dateTime":"2027-02-28T00:00:00+01:00"}}`,
		fmt.Sprintf(day, "month", "x", "2027-02-20", "2027-03-01"), // to the 28th
		`{"id":"night","start":{"dateTime":"2027-02-28T23:00:00+01:00"},"end":{"dateTime":"2027-03-01T01:00:00+01:00"}}`,
		`{"id":"after","start":{"dateTime":"2027-03-01T00:00:00+01:00"},"end":{"dateTime":"2027-03-01T01:00:00+01:00"}}`,
		`{"id":"cancelled","status":"cancelled"}`,
	}, ",")
	if got := ids(`{"from":"2027-02-28","to":"2027-02-28"}`); got != "month 2027-02-20 2027-02-28, night 2027-02-28T23:00:00+01:00 2027-03-01T01:00:00+01:00" {
		t.Error(got)
	}
	if q := last().URL.Query(); q.Get("timeMin") != "2027-02-28T00:00:00+14:00" || q.Get("timeMax") != "2027-02-28T23:59:59-12:00" || q.Get("singleEvents") != "true" {
		t.Errorf("%v", q)
	}
	if got := ids(`{"from":"2027-02-28","limit":1}`); got != "month 2027-02-20 2027-02-28 and more" {
		t.Error(got)
	}
	if ids(`{}`); last().URL.Query().Get("timeMin") == "" || last().URL.Query().Has("timeMax") {
		t.Errorf("%v", last().URL)
	}
	if ids(`{"from":"2027-02-28T09:00Z"}`); last().URL.Query().Get("timeMin") != "2027-02-28T09:00:00Z" {
		t.Errorf("%v", last().URL)
	}
	fails(t, try, "events", `{"from":"2027-02-28T09:00"}`, "needs its offset")
	fails(t, try, "events", `{"from":"tomorrow"}`, "no day or time")

	got, err := try("busy", `{"people":["ann@example.com","x@example.com"],"from":"2027-03-01","to":"2027-03-02"}`)
	if err != nil {
		t.Fatal(err)
	}
	same(t, got, `{"time_zone":"Europe/Berlin","busy":{"the user":[],"ann@example.com":[{"start":"a","end":"b"}],"x@example.com":"can't be seen by the user"}}`)

	create := func(input, want string) {
		t.Helper()
		if _, err := try("create", input); err != nil {
			t.Errorf("%s: %v", input, err)
			return
		}
		if last().at != "POST /calendar/v3/calendars/primary/events" || last().URL.Query().Get("sendUpdates") != "all" {
			t.Errorf("%s %v", last().at, last().URL)
		}
		same(t, last().body, want)
	}
	create(`{"title":"A","start":"2027-03-01T09:00","end":"2027-03-01T10:00:00.000","guests":["a@example.com"],"repeats":"FREQ=DAILY;COUNT=2"}`,
		`{"summary":"A","start":{"dateTime":"2027-03-01T09:00:00","timeZone":"Europe/Berlin"},"end":{"dateTime":"2027-03-01T10:00:00","timeZone":"Europe/Berlin"},"attendees":[{"email":"a@example.com"}],"recurrence":["RRULE:FREQ=DAILY;COUNT=2"]}`)
	for in, end := range map[[2]string]string{{"2028-02-28", "2028-02-28"}: "2028-02-29", {"2027-02-27", "2027-02-28"}: "2027-03-01", {"2027-12-31", "2027-12-31"}: "2028-01-01", {"2100-02-28", "2100-02-28"}: "2100-03-01"} {
		create(fmt.Sprintf(`{"title":"A","start":%q,"end":%q}`, in[0], in[1]), fmt.Sprintf(`{"summary":"A","start":{"date":%q},"end":{"date":%q}}`, in[0], end))
	}
	fails(t, try, "create", `{"title":"A","start":"2027-03-01","end":"2027-03-01T10:00"}`, "both days")
	fails(t, try, "create", `{"title":"A","start":"2027-03-02","end":"2027-03-01"}`, "before it starts")
	fails(t, try, "create", `{"title":"A","start":"2027-03-01T10:00","end":"2027-03-01T10:00"}`, "before it starts")

	n := len(*all)
	for tool, more := range map[string]string{"change": `,"where":"x"`, "answer": `,"answer":"yes"`, "delete": ""} {
		fails(t, try, tool, `{"id":"e1","title":"Other"`+more+`}`, `title is "Review"`)
		fails(t, try, tool, `{"id":"gone","title":"Other"`+more+`}`, "was deleted")
		fails(t, try, tool, `{"id":"../../primary","title":"Other"`+more+`}`, "404")
	}
	for _, a := range (*all)[n:] {
		if a.Method != "GET" {
			t.Errorf("it changed one with another title: %s", a.at)
		}
	}
	if _, err := try("change", `{"id":"e1","title":"Review","where":"","add_guests":["ann@example.com","new@example.com"]}`); err != nil {
		t.Error(err)
	}
	same(t, last().body, `{"location":"","attendees":[{"email":"Ann@example.com","displayName":"Ann","responseStatus":"accepted"},{"email":"me@example.com","self":true,"responseStatus":"needsAction"},{"email":"new@example.com"}]}`)
	if _, err := try("change", `{"id":"e1","title":"Review","remove_guests":["ann@example.com","ME@example.com"]}`); err != nil {
		t.Error(err)
	}
	same(t, last().body, `{"attendees":[]}`)
	fails(t, try, "change", `{"id":"e1","title":"Review","remove_guests":["zoe@example.com"]}`, "isn't a guest")
	fails(t, try, "change", `{"id":"e1","title":"Review"}`, "nothing to change")
	fails(t, try, "change", `{"id":"e1","title":"Review","start":"2027-03-01T09:00"}`, "both start and end")
	fails(t, try, "change", `{"id":"e1","title":"Review","start":"2027-03-01","end":"2027-03-01"}`, "whole days")
	if _, err := try("change", `{"id":"d1","title":"Trip","start":"2027-03-04","end":"2027-03-05"}`); err != nil {
		t.Error(err)
	}
	same(t, last().body, `{"start":{"date":"2027-03-04"},"end":{"date":"2027-03-06"}}`)
	if _, err := try("answer", `{"id":"e1","title":"Review","answer":"no"}`); err != nil {
		t.Error(err)
	}
	same(t, last().body, `{"attendees":[{"email":"Ann@example.com","displayName":"Ann","responseStatus":"accepted"},{"email":"me@example.com","self":true,"responseStatus":"declined"}]}`)
	fails(t, try, "answer", `{"id":"d1","title":"Trip","answer":"no"}`, "isn't among its guests")
	if _, err := try("delete", `{"id":"e1","title":"Review"}`); err != nil || last().at != "DELETE /calendar/v3/calendars/primary/events/e1" || last().URL.Query().Get("sendUpdates") != "all" {
		t.Errorf("%s %v", last().at, err)
	}
	if got, err := try("event", `{"id":"e1"}`); err != nil || !strings.Contains(got, "Bring notes") || !strings.Contains(got, `"my_answer":"not answered"`) || !strings.Contains(got, "Ann <Ann@example.com>: yes") {
		t.Errorf("%s %v", got, err)
	}
	if _, err := try("events", `{"calendar":"a/b#c@group.calendar.google.com"}`); err == nil || last().at != "GET /calendar/v3/calendars/a%2Fb%23c@group.calendar.google.com/events" {
		t.Errorf("%s %v", last().at, err)
	}
	if got, err := try("calendars", `{}`); err != nil || !strings.Contains(got, "Europe/Berlin") {
		t.Errorf("%s %v", got, err)
	}
}

func TestGoogleSheets(t *testing.T) {
	try, all := signedIn(t, "google_sheets", "sheets.googleapis.com", func(a asked) (int, string) {
		switch p := strings.TrimPrefix(a.URL.Path, "/v4/spreadsheets"); {
		case p == "" || a.Method == "GET" && p == "/s1":
			return 200, `{"spreadsheetId":"s1","spreadsheetUrl":"https://x/s1","properties":{"title":"Budget"},"sheets":[{"properties":{"title":"Q1","gridProperties":{"rowCount":10,"columnCount":5}}},{"properties":{"title":"Ann's"}}]}`
		case a.Method == "GET" && strings.HasPrefix(p, "/s1/values/"):
			return 200, `{"range":"'Q1'!A1:B3","values":[["a","1"],[],["b"]]}`
		case strings.HasPrefix(p, "/s1"):
			return 200, `{"updatedRange":"Q1!A1","updatedCells":2,"updates":{"updatedRange":"Q1!A9"},"clearedRange":"Q1!A1"}`
		}
		return 0, ""
	})
	last := func() asked { return (*all)[len(*all)-1] }
	path := func() string { return last().Method + " " + last().URL.Path }

	got, err := try("tabs", `{"spreadsheet":"https://docs.google.com/spreadsheets/d/s1/edit?gid=0#gid=0"}`)
	if err != nil {
		t.Fatal(err)
	}
	same(t, got, `{"id":"s1","title":"Budget","url":"https://x/s1","tabs":[{"tab":"Q1","rows":10,"columns":5},{"tab":"Ann's"}]}`)
	if got, err = try("read", `{"spreadsheet":"s1"}`); err != nil {
		t.Fatal(err)
	}
	same(t, got, `{"title":"Budget","range":"'Q1'!A1:B3","rows":[["a","1"],[],["b"]]}`)
	if _, err := try("read", `{"spreadsheet":"s1","tab":"Ann's","cells":"A:C","formulas":true}`); err != nil || path() != "GET /v4/spreadsheets/s1/values/'Ann''s'!A:C" || last().URL.Query().Get("valueRenderOption") != "FORMULA" {
		t.Errorf("%s %v", path(), err)
	}
	fails(t, try, "read", `{"spreadsheet":"s1","tab":"Q9"}`, `it has ["Q1","Ann's"]`)
	fails(t, try, "read", `{"spreadsheet":"s1","cells":"Q1!A1"}`, "the tab in tab")
	fails(t, try, "read", `{"spreadsheet":"../x"}`, "no id or link")

	in := func(rows string) string {
		b, _ := json.Marshal(map[string]string{"spreadsheet": "s1", "title": "Budget", "cells": "B2", "rows": rows})
		return string(b)
	}
	if got, err := try("write", in(`[["null \" null", 3, 1.5, true, ""], [], ["=A1*2"]]`)); err != nil || path() != "PUT /v4/spreadsheets/s1/values/'Q1'!B2" || last().URL.Query().Get("valueInputOption") != "USER_ENTERED" {
		t.Errorf("%s %s %v", got, path(), err)
	}
	same(t, last().body, `{"values":[["null \" null",3,1.5,true,""],[],["=A1*2"]]}`)
	n := len(*all)
	fails(t, try, "write", in(`[["a",null,"b"]]`), "null in it")
	for _, bad := range []string{`{}`, `[]`, `["a"]`, `[{"a":1}]`, `[[["a"]]]`, `a,b`, `[["a"]`, `7`, ``} {
		fails(t, try, "write", in(bad), "a list of rows")
	}
	if len(*all) != n {
		t.Error("it asked Google with rows that aren't")
	}
	for tool, more := range map[string]string{"write": `,"cells":"A1","rows":"[[1]]"`, "append": `,"rows":"[[1]]"`, "clear": `,"cells":"A1"`, "add_tab": `,"tab":"x"`} {
		fails(t, try, tool, `{"spreadsheet":"s1","title":"Other"`+more+`}`, `title is "Budget"`)
	}
	for _, a := range (*all)[n:] {
		if a.Method != "GET" {
			t.Errorf("it changed one with another title: %s", a.at)
		}
	}
	if _, err := try("append", `{"spreadsheet":"s1","title":"Budget","rows":"[[1]]"}`); err != nil || path() != "POST /v4/spreadsheets/s1/values/'Q1':append" {
		t.Errorf("%s %v", path(), err)
	}
	if _, err := try("clear", `{"spreadsheet":"s1","title":"Budget","cells":"A1:B2"}`); err != nil || path() != "POST /v4/spreadsheets/s1/values/'Q1'!A1:B2:clear" || last().body != "{}" {
		t.Errorf("%s %s %v", path(), last().body, err)
	}
	if _, err := try("add_tab", `{"spreadsheet":"s1","title":"Budget","tab":"New"}`); err != nil || path() != "POST /v4/spreadsheets/s1:batchUpdate" || last().body != `{"requests":[{"addSheet":{"properties":{"title":"New"}}}]}` {
		t.Errorf("%s %s %v", path(), last().body, err)
	}
	if got, err := try("create", `{"title":"Budget","rows":"[[1]]"}`); err != nil || !strings.Contains(got, "https://x/s1") || path() != "PUT /v4/spreadsheets/s1/values/'Q1'!A1" {
		t.Errorf("%s %s %v", got, path(), err)
	}
}
