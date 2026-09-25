// Package ratelimit throttles repeated authentication failures per key (an IP,
// a username, ...) with exponential lockouts.
package ratelimit

import (
	"sync"
	"time"
)

// Limiter allows Free failures per key, then locks the key for Base, doubling
// on every further failure up to Max. A success resets the key.
type Limiter struct {
	Free int
	Base time.Duration
	Max  time.Duration

	mu   sync.Mutex
	keys map[string]*state
	now  func() time.Time
}

type state struct {
	fails int
	until time.Time
	seen  time.Time
}

// New returns a limiter with the given policy.
func New(free int, base, max time.Duration) *Limiter {
	return &Limiter{Free: free, Base: base, Max: max, keys: map[string]*state{}, now: time.Now}
}

// Check reports how long each of keys is still locked (0 = allowed); the
// longest wait wins.
func (l *Limiter) Check(keys ...string) time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()
	var wait time.Duration
	now := l.now()
	for _, k := range keys {
		if s, ok := l.keys[k]; ok && s.until.After(now) {
			wait = max(wait, s.until.Sub(now))
		}
	}
	return wait
}

// Fail records a failure against every key.
func (l *Limiter) Fail(keys ...string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	l.gc(now)
	for _, k := range keys {
		s := l.keys[k]
		if s == nil {
			s = &state{}
			l.keys[k] = s
		}
		s.fails++
		s.seen = now
		if over := s.fails - l.Free; over > 0 {
			d := l.Base << min(over-1, 20)
			if d > l.Max || d <= 0 {
				d = l.Max
			}
			s.until = now.Add(d)
		}
	}
}

// Reset clears keys after a success.
func (l *Limiter) Reset(keys ...string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, k := range keys {
		delete(l.keys, k)
	}
}

// gc drops keys idle for a day so the map can't grow without bound.
func (l *Limiter) gc(now time.Time) {
	if len(l.keys) < 10000 {
		return
	}
	for k, s := range l.keys {
		if now.Sub(s.seen) > 24*time.Hour && !s.until.After(now) {
			delete(l.keys, k)
		}
	}
}
