package connectors

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"unicode/utf16"
)

type (
	span struct {
		StartIndex, EndIndex int
		TabID                string
	}
	docsRequest struct {
		InsertText *struct {
			Location struct {
				Index int
				TabID string
			}
			Text string
		}
		DeleteParagraphBullets *struct{ Range span }
		CreateParagraphBullets *struct {
			Range        span
			BulletPreset string
		}
		UpdateTextStyle *struct {
			Range     span
			TextStyle json.RawMessage
			Fields    string
		}
		UpdateParagraphStyle *struct {
			Range          span
			ParagraphStyle struct{ NamedStyleType string }
			Fields         string
		}
	}
)

// typed does to a document's text what the requests would, and says what
// each style was put on: a wrong index shows as the wrong words.
func typed(t *testing.T, doc, body string) (text string, did []string) {
	t.Helper()
	var b struct {
		Requests     []docsRequest
		WriteControl struct{ RequiredRevisionID string }
	}
	if err := json.Unmarshal([]byte(body), &b); err != nil {
		t.Fatal(err)
	}
	if b.WriteControl.RequiredRevisionID != "" {
		did = append(did, "at "+b.WriteControl.RequiredRevisionID)
	}
	now := utf16.Encode([]rune("\x00" + doc)) // the first index is 1
	at := func(r span) string {
		if r.StartIndex < 1 || r.EndIndex <= r.StartIndex || r.EndIndex > len(now) {
			t.Fatalf("%+v of %d, in %s", r, len(now), body)
		}
		return fmt.Sprintf("%q", string(utf16.Decode(now[r.StartIndex:r.EndIndex])))
	}
	for _, r := range b.Requests {
		switch {
		case r.InsertText != nil:
			i := r.InsertText.Location.Index
			if i < 1 || i >= len(now) {
				t.Fatalf("it writes at %d of %d", i, len(now))
			}
			now = slices.Insert(now, i, utf16.Encode([]rune(r.InsertText.Text))...)
		case r.UpdateTextStyle != nil && r.UpdateTextStyle.Fields != "*":
			did = append(did, string(r.UpdateTextStyle.TextStyle)+" "+at(r.UpdateTextStyle.Range))
		case r.UpdateTextStyle != nil:
			did = append(did, "plain "+at(r.UpdateTextStyle.Range))
		case r.UpdateParagraphStyle != nil:
			if s := r.UpdateParagraphStyle.ParagraphStyle.NamedStyleType; s != "NORMAL_TEXT" {
				did = append(did, s+" "+at(r.UpdateParagraphStyle.Range))
			}
		case r.CreateParagraphBullets != nil:
			x := r.CreateParagraphBullets.Range
			did = append(did, r.CreateParagraphBullets.BulletPreset[:6]+" "+at(x))
			// It takes the tabs that begin each line.
			var out []uint16
			start := true
			for _, c := range now[x.StartIndex:x.EndIndex] {
				if start && c == '\t' {
					continue
				}
				start = c == '\n'
				out = append(out, c)
			}
			now = slices.Concat(now[:x.StartIndex], out, now[x.EndIndex:])
		}
	}
	return string(utf16.Decode(now[1:])), did
}

func TestGoogleDocs(t *testing.T) {
	run := func(text, style string) string {
		return fmt.Sprintf(`{"textRun":{"content":%q,"textStyle":{%s}}}`, text, style)
	}
	para := func(start, end int, more string, elements ...string) string {
		return fmt.Sprintf(`{"startIndex":%d,"endIndex":%d,"paragraph":{"elements":[%s]%s}}`, start, end, strings.Join(elements, ","), more)
	}
	heading := `,"paragraphStyle":{"namedStyleType":"HEADING_2"}`
	bullet := func(list string, level int) string {
		return fmt.Sprintf(`,"bullet":{"listId":%q,"nestingLevel":%d}`, list, level)
	}
	doc := "🎉 Plan\nBuy milk\n\n"
	tab := `{"tabProperties":{"tabId":"t1","title":"Main"},"documentTab":{"lists":{"l1":{"listProperties":{"nestingLevels":[{"glyphSymbol":"●"},{"glyphType":"DECIMAL"}]}}},"body":{"content":[{"endIndex":1,"sectionBreak":{}},` +
		strings.Join([]string{
			para(1, 9, heading, run("🎉 Plan\n", "")),
			para(9, 18, "", run("Buy ", ""), run("milk ", `"bold":true,"link":{"url":"https://m.example"}`), `{"person":{"personProperties":{"name":"Ann","email":"a@example.com"}}}`, run("\n", "")),
			para(18, 19, "", run("\n", "")),
		}, ",") + `]}},"childTabs":[{"tabProperties":{"tabId":"t2","title":"More"},"documentTab":{"lists":{"l1":{"listProperties":{"nestingLevels":[{"glyphSymbol":"●"},{"glyphType":"DECIMAL"}]}}},"body":{"content":[` +
		strings.Join([]string{
			para(1, 5, bullet("l1", 0), run("one\n", "")), para(5, 9, bullet("l1", 1), run("two\n", "")),
			`{"startIndex":9,"endIndex":30,"table":{"tableRows":[{"tableCells":[{"content":[` + para(11, 13, "", run("a|b\n", "")) + `]},{"content":[` + para(14, 16, "", run("c\n", "")) + "," + para(16, 18, "", run("d\n", "")) + `]}]}]}}`,
			para(30, 34, "", run("end\n", "")),
		}, ",") + `]}}}]}`
	replaced := 2
	big := false
	try, all := signedIn(t, "google_docs", "docs.googleapis.com", func(a asked) (int, string) {
		switch {
		case a.at == "GET /v1/documents/d1" && big:
			var b strings.Builder
			for i := range 6000 {
				if i > 0 {
					b.WriteByte(',')
				}
				b.WriteString(para(1, 2, `,"paragraphStyle":{"namedStyleType":"NORMAL_TEXT","direction":"LEFT_TO_RIGHT"}`, run(strings.Repeat("words ", 40), `"bold":true,"fontSize":{"magnitude":11,"unit":"PT"}`), run("and more.\n", "")))
			}
			return 200, `{"documentId":"d1","title":"Plan","tabs":[{"tabProperties":{"tabId":"t1"},"documentTab":{"body":{"content":[` + b.String() + `]}}}]}`
		case a.at == "GET /v1/documents/d1":
			return 200, `{"documentId":"d1","title":"Plan","revisionId":"r1","tabs":[` + tab + `]}`
		case a.at == "POST /v1/documents":
			return 200, `{"documentId":"d2","title":"New","revisionId":"r0"}`
		case a.at == "POST /v1/documents/d1:batchUpdate" && replaced == 0:
			return 200, `{"replies":[{"replaceAllText":{}}]}`
		case strings.HasSuffix(a.at, ":batchUpdate"):
			return 200, fmt.Sprintf(`{"replies":[{"replaceAllText":{"occurrencesChanged":%d}}]}`, replaced)
		}
		return 0, ""
	})
	last := func() asked { return (*all)[len(*all)-1] }
	done := func(doc, wantText string, want ...string) {
		t.Helper()
		text, did := typed(t, doc, last().body)
		if text != wantText || !slices.Equal(did, want) {
			t.Errorf("%q\n%q", text, did)
		}
	}

	got, err := try("read", `{"document":"https://docs.google.com/document/d/d1/edit"}`)
	if err != nil {
		t.Fatal(err)
	}
	var is struct{ Text string }
	_ = json.Unmarshal([]byte(got), &is)
	if want := "[tab: Main]\n## 🎉 Plan\nBuy [**milk**](https://m.example) Ann\n\n\n[tab: More]\n- one\n  1. two\n| a\\|b | c d |\n|---|---|\nend"; is.Text != want {
		t.Errorf("%q", is.Text)
	}

	md := "# Über 🎉\r\n\r\nSee **the 🎉 [site](https://x.example/a?b=1)** now\n- one\n  - **deep**\n- two\n1. first\n2. second\n- \nlast\n"
	if _, err := try("create", fmt.Sprintf(`{"title":"New","text":%q}`, md)); err != nil {
		t.Fatal(err)
	}
	if last().at != "POST /v1/documents/d2:batchUpdate" {
		t.Error(last().at)
	}
	done("\n", "Über 🎉\nSee the 🎉 site now\none\ndeep\ntwo\nfirst\nsecond\nlast\n",
		`plain "Über 🎉\nSee the 🎉 site now\none\n\tdeep\ntwo\nfirst\nsecond\nlast"`, `HEADING_1 "Über 🎉"`, `{"link":{"url":"https://x.example/a?b=1"}} "site"`, `{"bold":true} "the 🎉 site"`, `{"bold":true} "deep"`,
		`NUMBER "first\nsecond"`, `BULLET "one\n\tdeep\ntwo"`)

	// At the end, where there's an empty line, and after a paragraph.
	if _, err := try("append", `{"document":"d1","title":"Plan","text":"- x"}`); err != nil {
		t.Fatal(err)
	}
	done(doc, "🎉 Plan\nBuy milk\nx\n", "at r1", `plain "x"`, `BULLET "x"`)
	if _, err := try("insert", `{"document":"d1","title":"Plan","after":"🎉 Pl","text":"## New\nHi"}`); err != nil {
		t.Fatal(err)
	}
	done(doc, "🎉 Plan\nNew\nHi\nBuy milk\n\n", "at r1", `plain "New\nHi"`, `HEADING_2 "New"`)
	if _, err := try("append", `{"document":"d1","title":"Plan","tab":"More","text":"Hi"}`); err != nil || strings.Count(last().body, `"tabId":"t2"`) < 4 || !strings.Contains(last().body, `"index":33`) {
		t.Errorf("%s %v", last().body, err)
	}
	fails(t, try, "insert", `{"document":"d1","title":"Plan","after":"l","text":"x"}`, "more than one paragraph")
	fails(t, try, "insert", `{"document":"d1","title":"Plan","after":"nowhere","text":"x"}`, "no paragraph has")
	fails(t, try, "insert", `{"document":"d1","title":"Plan","after":" ","text":"x"}`, "no paragraph has")
	fails(t, try, "append", `{"document":"d1","title":"Plan","tab":"x","text":"x"}`, `it has ["Main","More"]`)
	fails(t, try, "append", `{"document":"d1","title":"Plan","text":" \n- \n"}`, "text is empty")

	if got, err := try("replace_text", `{"document":"d1","title":"Plan","find":"milk","with":""}`); err != nil || !strings.Contains(got, `"replaced":2`) {
		t.Errorf("%s %v", got, err)
	}
	same(t, last().body, `{"requests":[{"replaceAllText":{"containsText":{"text":"milk","matchCase":true},"replaceText":""}}],"writeControl":{"requiredRevisionId":"r1"}}`)
	if _, err := try("replace_text", `{"document":"d1","title":"Plan","find":"milk","with":"x","tab":"More"}`); err != nil || !strings.Contains(last().body, `"tabIds":["t2"]`) {
		t.Errorf("%s %v", last().body, err)
	}
	replaced = 0
	fails(t, try, "replace_text", `{"document":"d1","title":"Plan","find":"beer","with":"x"}`, "nothing was changed")

	n := len(*all)
	for tool, more := range map[string]string{"append": `,"text":"x"`, "insert": `,"after":"Plan","text":"x"`, "replace_text": `,"find":"a","with":"b"`} {
		fails(t, try, tool, `{"document":"d1","title":"plan"`+more+`}`, `title is "Plan"`)
	}
	for _, a := range (*all)[n:] {
		if a.Method != "GET" {
			t.Errorf("it changed one with another title: %s", a.at)
		}
	}

	// A book of some 500 pages is within what a script may take.
	big = true
	if got, err := try("read", `{"document":"d1","from":1000001}`); err != nil || !strings.Contains(got, `"next":1040001`) {
		t.Errorf("%.300s %v", got, err)
	}
}

func TestGoogleSlides(t *testing.T) {
	shape := func(id, kind, text string) string {
		if text != "" {
			text = fmt.Sprintf(`,"text":{"textElements":[{"paragraphMarker":{}},{"textRun":{"content":%q}}]}`, text+"\n")
		}
		return fmt.Sprintf(`{"objectId":%q,"shape":{"placeholder":{"type":%q}%s}}`, id, kind, text)
	}
	slides := []string{
		`{"objectId":"s1","pageElements":[` + shape("s1t", "CENTERED_TITLE", "Deck") + `,` + shape("s1s", "SUBTITLE", "") + `]}`,
		`{"objectId":"s2","slideProperties":{"notesPage":{"notesProperties":{"speakerNotesObjectId":"n2"},"pageElements":[` + shape("n2", "BODY", "Say hi") + `]}},"pageElements":[` + shape("s2t", "TITLE", "Why") + `,{"objectId":"s2b","shape":{"placeholder":{"type":"BODY"},"text":{"textElements":[{"paragraphMarker":{"bullet":{"listId":"l"}}},{"textRun":{"content":"a\n"}},{"paragraphMarker":{"bullet":{"nestingLevel":1}}},{"textRun":{"content":"b\n"}}]}}},` +
			`{"objectId":"g","elementGroup":{"children":[{"objectId":"i","image":{}},{"objectId":"x","shape":{"text":{"textElements":[{"textRun":{"content":"in a group"}}]}}}]}},{"objectId":"tb","table":{"tableRows":[{"tableCells":[{"text":{"textElements":[{"textRun":{"content":"1\n"}}]}},{}]}]}}]}`,
		`{"objectId":"s3"}`,
	}
	try, all := signedIn(t, "google_slides", "slides.googleapis.com", func(a asked) (int, string) {
		switch {
		case a.at == "GET /v1/presentations/p1":
			return 200, `{"presentationId":"p1","title":"Deck","revisionId":"r1","slides":[` + strings.Join(slides, ",") + `]}`
		case a.at == "POST /v1/presentations":
			return 200, `{"presentationId":"p2","slides":[` + strings.Replace(slides[0], `"text"`, `"was"`, 1) + `]}`
		case strings.HasSuffix(a.at, ":batchUpdate"):
			var b struct {
				Requests []struct{ CreateSlide struct{ ObjectID string } }
			}
			_ = json.Unmarshal([]byte(a.body), &b)
			if id := b.Requests[0].CreateSlide.ObjectID; id != "" {
				slides = append(slides, fmt.Sprintf(`{"objectId":%q,"slideProperties":{"notesPage":{"notesProperties":{"speakerNotesObjectId":"n9"}}}}`, id))
			}
			return 200, `{"replies":[{"replaceAllText":{"occurrencesChanged":3}}]}`
		}
		return 0, ""
	})
	last := func() asked { return (*all)[len(*all)-1] }
	sent := func(want string) {
		t.Helper()
		var b struct{ Requests json.RawMessage }
		_ = json.Unmarshal([]byte(last().body), &b)
		same(t, string(b.Requests), want)
	}

	got, err := try("read", `{"presentation":"https://docs.google.com/presentation/d/p1/edit#slide=id.p"}`)
	if err != nil {
		t.Fatal(err)
	}
	same(t, got, `{"id":"p1","title":"Deck","url":"https://docs.google.com/presentation/d/p1/edit","count":3,"slides":[{"slide":1,"heading":"Deck"},{"slide":2,"heading":"Why","text":["- a\n  - b","in a group","| 1 |  |"],"pictures":1,"notes":"Say hi"},{"slide":3,"heading":""}]}`)
	if got, err := try("read", `{"presentation":"p1","from":3,"to":9}`); err != nil || strings.Contains(got, "Why") {
		t.Errorf("%s %v", got, err)
	}

	if _, err := try("create", `{"title":"Deck","subtitle":"2027"}`); err != nil || last().at != "POST /v1/presentations/p2:batchUpdate" {
		t.Errorf("%s %v", last().at, err)
	}
	sent(`[{"insertText":{"objectId":"s1t","insertionIndex":0,"text":"Deck"}},{"insertText":{"objectId":"s1s","insertionIndex":0,"text":"2027"}}]`)

	if _, err := try("add_slide", `{"presentation":"p1","title":"Deck","heading":"New","text":"🎉 Intro\n- one\n  - deep\n\n- two\n","notes":"Slowly","at":2}`); err != nil {
		t.Fatal(err)
	}
	sent(`[{"insertText":{"objectId":"n9","insertionIndex":0,"text":"Slowly"}}]`)
	var b struct {
		Requests []struct {
			CreateSlide struct {
				ObjectID       string
				InsertionIndex int
			}
			CreateParagraphBullets struct {
				TextRange struct{ StartIndex, EndIndex int }
			}
			InsertText struct{ Text string }
		}
	}
	_ = json.Unmarshal([]byte((*all)[len(*all)-3].body), &b)
	if len(b.Requests) != 5 || b.Requests[0].CreateSlide.InsertionIndex != 1 || len(b.Requests[0].CreateSlide.ObjectID) > 48 {
		t.Fatalf("%+v", b)
	}
	text := utf16.Encode([]rune(b.Requests[2].InsertText.Text))
	for i, want := range []string{"two", "one\n\tdeep"} {
		if r := b.Requests[3+i].CreateParagraphBullets.TextRange; string(utf16.Decode(text[r.StartIndex:r.EndIndex])) != want {
			t.Errorf("%+v isn't %q", r, want)
		}
	}
	slides = slides[:3]

	if _, err := try("change_slide", `{"presentation":"p1","title":"Deck","slide":2,"heading":"Why","new_heading":"How","text":"","notes":"x"}`); err != nil {
		t.Fatal(err)
	}
	sent(`[{"deleteText":{"objectId":"s2t","textRange":{"type":"ALL"}}},{"insertText":{"objectId":"s2t","insertionIndex":0,"text":"How"}},{"deleteText":{"objectId":"s2b","textRange":{"type":"ALL"}}},{"deleteText":{"objectId":"n2","textRange":{"type":"ALL"}}},{"insertText":{"objectId":"n2","insertionIndex":0,"text":"x"}}]`)
	if _, err := try("change_slide", `{"presentation":"p1","title":"Deck","slide":1,"heading":"Deck","text":"Sub"}`); err != nil {
		t.Fatal(err)
	}
	sent(`[{"insertText":{"objectId":"s1s","insertionIndex":0,"text":"Sub"}}]`) // nothing to delete
	fails(t, try, "change_slide", `{"presentation":"p1","title":"Deck","slide":3,"heading":"","new_heading":"x"}`, "no place for a title")
	fails(t, try, "change_slide", `{"presentation":"p1","title":"Deck","slide":3,"heading":"","text":"x"}`, "no place for text")
	fails(t, try, "change_slide", `{"presentation":"p1","title":"Deck","slide":3,"heading":"","notes":"x"}`, "no notes")
	fails(t, try, "change_slide", `{"presentation":"p1","title":"Deck","slide":2,"heading":"Why"}`, "nothing to change")

	for to, index := range map[int]string{3: "3", 99: "3", 1: "0"} {
		if _, err := try("move_slide", fmt.Sprintf(`{"presentation":"p1","title":"Deck","slide":2,"heading":"Why","to":%d}`, to)); err != nil {
			t.Fatal(err)
		}
		sent(`[{"updateSlidesPosition":{"slideObjectIds":["s2"],"insertionIndex":` + index + `}}]`)
	}
	if _, err := try("delete_slide", `{"presentation":"p1","title":"Deck","slide":2,"heading":"Why"}`); err != nil {
		t.Fatal(err)
	}
	sent(`[{"deleteObject":{"objectId":"s2"}}]`)
	if !strings.Contains(last().body, `"requiredRevisionId":"r1"`) {
		t.Error(last().body)
	}
	if got, err := try("replace_text", `{"presentation":"p1","title":"Deck","find":"a","with":"b"}`); err != nil || !strings.Contains(got, `"replaced":3`) {
		t.Errorf("%s %v", got, err)
	}

	n := len(*all)
	for tool, more := range map[string]string{"change_slide": `,"text":"x"`, "move_slide": `,"to":1`, "delete_slide": ""} {
		fails(t, try, tool, `{"presentation":"p1","title":"Other","slide":2,"heading":"Why"`+more+`}`, `title is "Deck"`)
		fails(t, try, tool, `{"presentation":"p1","title":"Deck","slide":2,"heading":"How"`+more+`}`, `slide 2 is "Why"`)
		fails(t, try, tool, `{"presentation":"p1","title":"Deck","slide":4,"heading":""`+more+`}`, "no slide 4")
		fails(t, try, tool, `{"presentation":"p1","title":"Deck","slide":0,"heading":""`+more+`}`, "no slide 0")
	}
	for _, a := range (*all)[n:] {
		if a.Method != "GET" {
			t.Errorf("it changed the wrong one: %s", a.at)
		}
	}
}
