package ratelimit

import (
	"testing"
	"time"
)

func TestAllowBurstThenRefill(t *testing.T) {
	l := New()
	now := time.Unix(1_700_000_000, 0)
	k := Key("agent", "res")
	for i := 0; i < 3; i++ {
		if !l.Allow(k, 3, now) {
			t.Fatalf("call %d within the burst was refused", i+1)
		}
	}
	if l.Allow(k, 3, now) {
		t.Fatal("call past the burst was allowed")
	}
	// 3/min refills one token every 20 s.
	if !l.Allow(k, 3, now.Add(20*time.Second)) {
		t.Fatal("call after one refill interval was refused")
	}
}

func TestAllowKeysAreSeparate(t *testing.T) {
	l := New()
	now := time.Unix(1_700_000_000, 0)
	if !l.Allow(Key("a", "r"), 1, now) || !l.Allow(Key("b", "r"), 1, now) {
		t.Fatal("one agent's call used up another agent's bucket")
	}
	if l.Allow(Key("a", "r"), 1, now) {
		t.Fatal("second call for the same key was allowed")
	}
}

func TestAllowNoLimit(t *testing.T) {
	l := New()
	for i := 0; i < 100; i++ {
		if !l.Allow("k", 0, time.Now()) {
			t.Fatal("a zero rate must not limit")
		}
	}
}
