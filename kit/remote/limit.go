package remote

import (
	"context"
	"sync"
	"time"
)

// limiter is a set of token buckets, one per key: each refills at rate a
// second up to burst. Keys are grant and user IDs, so the map stays as
// small as the number of grants.
type limiter struct {
	mu      sync.Mutex
	rate    float64 // tokens a second
	burst   float64
	now     func() time.Time
	buckets map[string]*bucket
}

type bucket struct {
	tokens float64
	last   time.Time
}

func newLimiter(n int, per time.Duration, now func() time.Time) *limiter {
	return &limiter{rate: float64(n) / per.Seconds(), burst: float64(n), now: now, buckets: map[string]*bucket{}}
}

// allow takes a token from key's bucket, or says how long until one is
// there.
func (l *limiter) allow(key string) (bool, time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	b, ok := l.buckets[key]
	if !ok {
		b = &bucket{tokens: l.burst, last: now}
		l.buckets[key] = b
	}
	if d := now.Sub(b.last).Seconds(); d > 0 { //nomutant:conditionals-boundary refilling for 0 seconds adds nothing
		b.tokens = min(l.burst, b.tokens+d*l.rate)
	}
	b.last = now
	if b.tokens >= 1 {
		b.tokens--
		return true, 0
	}
	return false, time.Duration((1 - b.tokens) / l.rate * float64(time.Second))
}

// slots limits how many requests run at once: per user and overall.
type slots struct {
	mu      sync.Mutex
	perUser int
	users   map[int64]chan struct{}
	global  chan struct{}
}

func newSlots(perUser, global int) *slots {
	return &slots{perUser: perUser, users: map[int64]chan struct{}{}, global: make(chan struct{}, global)}
}

// acquire waits up to wait for a free slot for user, and returns the
// function that frees it, or false.
func (s *slots) acquire(ctx context.Context, user int64, wait time.Duration) (func(), bool) {
	s.mu.Lock()
	u, ok := s.users[user]
	if !ok {
		u = make(chan struct{}, s.perUser)
		s.users[user] = u
	}
	s.mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	// A free slot is taken even when the wait is up: select picks at
	// random among ready cases.
	take := func(c chan struct{}) bool {
		select {
		case c <- struct{}{}:
			return true
		default:
		}
		select {
		case c <- struct{}{}:
			return true
		case <-ctx.Done():
			return false
		}
	}
	if !take(u) {
		return nil, false
	}
	if !take(s.global) {
		<-u
		return nil, false
	}
	return func() { <-s.global; <-u }, true
}
