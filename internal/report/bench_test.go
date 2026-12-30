package report

import (
	"fmt"
	"strings"
	"testing"
)

func bigLog(n int) string {
	var b strings.Builder
	for i := range n {
		fmt.Fprintf(&b, `{"time":"2026-12-30T08:00:00Z","level":"INFO","msg":"started x%d in /Users/jane.doe/src/web/%s (block a65cf447) from api.anthropic.com","agent":"web","op":"open","step":"s","status":"ok"}`+"\n", i, strings.Repeat("dir/", 8))
	}
	return b.String()
}

func BenchmarkKey(b *testing.B) { // a key typed, with all events
	f := testFacts(bigLog(9000))
	for b.Loop() {
		f.Make(Words{Happened: "it broke when I clicked", AllEvents: true}).Issue()
	}
}

func BenchmarkURL(b *testing.B) {
	r := testFacts(bigLog(9000)).Make(Words{Happened: "it broke", AllEvents: true})
	for b.Loop() {
		r.URL("darwin")
	}
}

func BenchmarkOpen(b *testing.B) { // the dialog opens: reads and scrubs
	log := bigLog(9000)
	for b.Loop() {
		testFacts(log).Make(Words{Happened: "it broke", AllEvents: true})
	}
}

func BenchmarkLongText(b *testing.B) {
	f := testFacts("")
	t := strings.Repeat("a.b-c:", 5000)
	for b.Loop() {
		f.Scrub.Text(t)
	}
}

func BenchmarkOneRun(b *testing.B) {
	f := testFacts("")
	t := strings.Repeat("a", 60000)
	for b.Loop() {
		f.Scrub.Text(t)
	}
}
