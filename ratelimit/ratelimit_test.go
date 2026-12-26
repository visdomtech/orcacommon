package ratelimit

import (
	"strings"
	"testing"
	"time"
)

func TestWindowLimiterAllowAt(t *testing.T) {
	l := NewWindowLimiter(2, time.Minute, 3)
	base := time.Unix(1000, 0)
	if !l.AllowAt("user-a", base) || !l.AllowAt("user-a", base) {
		t.Fatal("expected first two events allowed")
	}
	if l.AllowAt("user-a", base) {
		t.Fatal("expected third event denied")
	}
	if !l.AllowAt("user-b", base) {
		t.Fatal("independent key should be allowed")
	}
	// After window elapses, budget resets.
	if !l.AllowAt("user-a", base.Add(61*time.Second)) {
		t.Fatal("expected budget to reset after window")
	}
	// LRU capacity eviction keeps map bounded.
	l2 := NewWindowLimiter(10, time.Minute, 2)
	l2.AllowAt("k1", base)
	l2.AllowAt("k2", base)
	l2.AllowAt("k3", base) // evicts k1
	if len(l2.hits) > 2 {
		t.Fatalf("expected at most 2 keys tracked, got %d", len(l2.hits))
	}
}

func TestBucketLimiter(t *testing.T) {
	b := NewBucketLimiter(BucketConfig{RPS: 1, Burst: 2, MaxKeys: 4})
	now := time.Unix(2000, 0)
	if !b.allowAt("a", now) || !b.allowAt("a", now) || b.allowAt("a", now) {
		t.Fatal("bucket burst=2 expected third deny")
	}
	// Long attacker-controlled key is hashed (fixed width map keys).
	longKey := strings.Repeat("x", 100_000)
	b.allowAt(longKey, now)
	for h := range b.entries {
		if len(h) != 64 {
			t.Fatalf("expected SHA-256 hex key of length 64, got %d", len(h))
		}
	}
	b.UpdateLimits(5, 10)
	if b.cfg.RPS != 5 || b.cfg.Burst != 10 {
		t.Fatalf("UpdateLimits not applied: %+v", b.cfg)
	}
}

func TestRetryAfterSeconds(t *testing.T) {
	if RetryAfterSeconds(4) != "1" {
		t.Fatalf("rps=4 expected 1s, got %s", RetryAfterSeconds(4))
	}
	if RetryAfterSeconds(0.5) != "2" {
		t.Fatalf("rps=0.5 expected 2s, got %s", RetryAfterSeconds(0.5))
	}
	if RetryAfterSeconds(0) != "1" {
		t.Fatalf("rps=0 expected 1s, got %s", RetryAfterSeconds(0))
	}
}
