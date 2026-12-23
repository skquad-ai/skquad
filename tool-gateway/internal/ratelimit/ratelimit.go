// Package ratelimit is the gateway's per-key leaky-bucket limiter: the
// semantics every driver's own copy has. Capacity equals the per-minute
// rate (one minute of burst), refilled continuously at rate/60 tokens
// per second. Keys are usually (agent id, resource id) pairs, so one
// busy agent cannot use up another's budget.
//
// Buckets are never evicted. Their number is bounded by the agents and
// resources the control plane knows, since keys come from validated ids
// in policy snapshots, never from free request input.
package ratelimit

import (
	"sync"
	"time"
)

// Limiters holds one bucket per key. Safe for concurrent use.
type Limiters struct {
	mu      sync.Mutex
	buckets map[string]*bucket
}

type bucket struct {
	tokens float64
	last   time.Time
}

// New returns an empty set of buckets.
func New() *Limiters {
	return &Limiters{buckets: make(map[string]*bucket)}
}

// Key joins an agent id and a resource id into a bucket key.
func Key(agentID, resourceID string) string {
	return agentID + "\x00" + resourceID
}

// Allow consumes one token for key at ratePerMin and reports whether
// one was there. A rate of zero or less means no limit. now is passed
// in so tests are deterministic.
func (l *Limiters) Allow(key string, ratePerMin int, now time.Time) bool {
	if ratePerMin <= 0 {
		return true
	}
	refillPerSec := float64(ratePerMin) / 60.0
	capacity := float64(ratePerMin)

	l.mu.Lock()
	defer l.mu.Unlock()

	b := l.buckets[key]
	if b == nil {
		b = &bucket{tokens: capacity, last: now}
		l.buckets[key] = b
	}
	b.tokens += now.Sub(b.last).Seconds() * refillPerSec
	if b.tokens > capacity {
		b.tokens = capacity
	}
	b.last = now
	if b.tokens >= 1 {
		b.tokens--
		return true
	}
	return false
}
