package main

import (
	"bytes"
	"context"
	"fmt"
	"sort"
	"time"
)

// bench writes one character at a time and times until its echo arrives on
// the stream: the keystroke round trip an attached user feels.
func bench(ctx context.Context, sock string, ct *Control, sid, bid string, n int) error {
	s, err := OpenStream(ctx, sock, ct, sid, bid)
	if err != nil {
		return err
	}
	defer s.Close()
	f := newAPCFilter(s.Nonce)
	got := make(chan []byte, 64)
	go func() {
		for {
			b, err := s.Read(ctx)
			if err != nil {
				close(got)
				return
			}
			o, _ := f.feed(b)
			got <- o
		}
	}()
	time.Sleep(300 * time.Millisecond)
	for len(got) > 0 {
		<-got
	}
	var ds []time.Duration
	for i := 0; i < n; i++ {
		c := []byte{byte('a' + i%26)}
		t := time.Now()
		sendInput(ctx, ct, sid, bid, c)
		for b := range got {
			if bytes.Contains(b, c) {
				break
			}
		}
		ds = append(ds, time.Since(t))
	}
	sort.Slice(ds, func(i, j int) bool { return ds[i] < ds[j] })
	fmt.Printf("n=%d p50=%v p90=%v p99=%v max=%v\n", n, ds[n/2], ds[n*9/10], ds[n*99/100], ds[n-1])
	return nil
}
