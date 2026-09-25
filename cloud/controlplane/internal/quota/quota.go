// Package quota limits how often a device may start cloud sessions.
package quota

import (
	"sync"
	"time"
)

// Limiter decides whether a device may start a session now. The in-memory
// implementation is enough for one control-plane instance; a Redis-backed one
// can implement the same interface when there are several.
type Limiter interface {
	// Allow reserves one session for device, or returns how long to wait and
	// why not.
	Allow(device string) (ok bool, retryAfter time.Duration, reason string)
}

// Memory is a per-device rate limit (min gap between sessions) plus a daily
// quota, reset at UTC midnight.
type Memory struct {
	MinGap time.Duration
	Daily  int

	mu   sync.Mutex
	devs map[string]*dev
	now  func() time.Time
}

type dev struct {
	last  time.Time
	day   string
	count int
}

// NewMemory returns an in-memory limiter.
func NewMemory(minGap time.Duration, daily int) *Memory {
	return &Memory{MinGap: minGap, Daily: daily, devs: map[string]*dev{}, now: time.Now}
}

// SetClock replaces the clock (tests).
func (m *Memory) SetClock(f func() time.Time) { m.now = f }

// Allow implements Limiter.
func (m *Memory) Allow(device string) (bool, time.Duration, string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.now().UTC()
	day := now.Format("2006-01-02")
	d := m.devs[device]
	if d == nil {
		d = &dev{}
		m.devs[device] = d
	}
	if d.day != day {
		d.day, d.count = day, 0
	}
	if m.Daily > 0 && d.count >= m.Daily {
		midnight := time.Date(now.Year(), now.Month(), now.Day()+1, 0, 0, 0, 0, time.UTC)
		return false, midnight.Sub(now), "daily quota reached"
	}
	if gap := now.Sub(d.last); !d.last.IsZero() && gap < m.MinGap {
		return false, m.MinGap - gap, "too many sessions, slow down"
	}
	d.last = now
	d.count++
	return true, 0, ""
}
