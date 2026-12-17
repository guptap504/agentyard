package a2a

import (
	"math"
	"time"
)

// bucket is a token bucket: rate tokens a minute, up to burst at once.
// Callers hold the server's lock.
type bucket struct {
	rate   float64 // per second
	burst  float64
	tokens float64
	last   time.Time
}

func newBucket(perMinute, burst int, now time.Time) *bucket {
	return &bucket{rate: float64(perMinute) / 60, burst: float64(burst), tokens: float64(burst), last: now}
}

// take spends a token if there is one; otherwise it says how long until
// the next.
func (b *bucket) take(now time.Time) (ok bool, retry time.Duration) {
	if d := now.Sub(b.last).Seconds(); d > 0 {
		b.tokens = math.Min(b.burst, b.tokens+d*b.rate)
	}
	b.last = now
	if b.tokens >= 1 {
		b.tokens--
		return true, 0
	}
	wait := (1 - b.tokens) / b.rate
	return false, time.Duration(math.Ceil(wait)) * time.Second
}

// set changes the rate and burst (the config changed), keeping what's
// been spent.
func (b *bucket) set(perMinute, burst int) {
	b.rate, b.burst = float64(perMinute)/60, float64(burst)
	b.tokens = math.Min(b.tokens, b.burst)
}
