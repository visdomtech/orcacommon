package ratelimit

import (
	"container/list"
	"crypto/sha256"
	"encoding/hex"
	"math"
	"strconv"
	"sync"
	"time"

	"golang.org/x/time/rate"
)

const (
	defaultMaxKeys    = 10_000
	defaultIdleTTL    = 10 * time.Minute
	defaultWindowKeys = 4_096
)

// BucketConfig configures a BucketLimiter.
type BucketConfig struct {
	RPS            float64
	Burst          int
	MaxKeys        int           // default 10,000
	IdleTTL        time.Duration // default 10m; pruned lazily on Allow
	OverflowShared bool          // true = route excess keys to a shared bucket; false = evict oldest LRU key
}

type bucketEntry struct {
	limiter *rate.Limiter
	lastUse time.Time
}

// BucketLimiter tracks one token-bucket rate.Limiter per SHA-256 hashed caller
// key with lazy idle pruning and O(1) LRU eviction (or optional shared overflow
// bucket) when MaxKeys is reached. No background goroutine; safe for concurrent use.
type BucketLimiter struct {
	mu        sync.Mutex
	cfg       BucketConfig
	entries   map[string]*bucketEntry
	lru       *list.List // front = most recently used; values = hashed key string
	elems     map[string]*list.Element
	overflow  *rate.Limiter
	lastPrune time.Time
}

// NewBucketLimiter constructs a BucketLimiter with sane bounds for zero fields.
func NewBucketLimiter(cfg BucketConfig) *BucketLimiter {
	if cfg.MaxKeys <= 0 {
		cfg.MaxKeys = defaultMaxKeys
	}
	if cfg.IdleTTL <= 0 {
		cfg.IdleTTL = defaultIdleTTL
	}
	if cfg.Burst <= 0 {
		cfg.Burst = 1
	}
	b := &BucketLimiter{
		cfg:     cfg,
		entries: make(map[string]*bucketEntry),
		lru:     list.New(),
		elems:   make(map[string]*list.Element),
	}
	if cfg.OverflowShared {
		b.overflow = rate.NewLimiter(rate.Limit(cfg.RPS), cfg.Burst)
	}
	return b
}

// Allow reports whether one event for key may proceed now.
func (b *BucketLimiter) Allow(key string) bool {
	return b.allowAt(key, time.Now())
}

func (b *BucketLimiter) allowAt(key string, now time.Time) bool {
	h := hashKey(key)
	b.mu.Lock()
	defer b.mu.Unlock()

	b.pruneIdleLocked(now)
	if e, ok := b.entries[h]; ok {
		e.lastUse = now
		b.lru.MoveToFront(b.elems[h])
		return e.limiter.AllowN(now, 1)
	}
	if len(b.entries) >= b.cfg.MaxKeys {
		if b.cfg.OverflowShared && b.overflow != nil {
			return b.overflow.AllowN(now, 1)
		}
		// Evict oldest LRU key.
		oldest := b.lru.Back()
		if oldest != nil {
			oldKey := oldest.Value.(string)
			delete(b.entries, oldKey)
			delete(b.elems, oldKey)
			b.lru.Remove(oldest)
		}
	}
	lim := rate.NewLimiter(rate.Limit(b.cfg.RPS), b.cfg.Burst)
	b.entries[h] = &bucketEntry{limiter: lim, lastUse: now}
	b.elems[h] = b.lru.PushFront(h)
	return lim.AllowN(now, 1)
}

// UpdateLimits updates the configured (rps, burst) on the limiter and all
// currently tracked per-key limiters (and the shared overflow limiter if set).
func (b *BucketLimiter) UpdateLimits(rps float64, burst int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if burst <= 0 {
		burst = 1
	}
	b.cfg.RPS = rps
	b.cfg.Burst = burst
	for _, e := range b.entries {
		e.limiter.SetLimit(rate.Limit(rps))
		e.limiter.SetBurst(burst)
	}
	if b.overflow != nil {
		b.overflow.SetLimit(rate.Limit(rps))
		b.overflow.SetBurst(burst)
	}
}

func (b *BucketLimiter) pruneIdleLocked(now time.Time) {
	if now.Sub(b.lastPrune) < b.cfg.IdleTTL {
		return
	}
	cutoff := now.Add(-b.cfg.IdleTTL)
	for h, e := range b.entries {
		if e.lastUse.Before(cutoff) {
			delete(b.entries, h)
			if el, ok := b.elems[h]; ok {
				b.lru.Remove(el)
				delete(b.elems, h)
			}
		}
	}
	b.lastPrune = now
}

// RetryAfterSeconds returns a positive integer Retry-After header value in
// seconds corresponding to one token refill interval at rps.
func RetryAfterSeconds(rps float64) string {
	secs := 1
	if rps > 0 {
		secs = int(math.Ceil(1.0 / rps))
		if secs < 1 {
			secs = 1
		}
	}
	return strconv.Itoa(secs)
}

type windowEntry struct {
	times []time.Time
}

// WindowLimiter enforces at most maxEvents per window per SHA-256 hashed key
// with bounded MaxKeys and O(1) LRU eviction. No background goroutine.
type WindowLimiter struct {
	mu        sync.Mutex
	hits      map[string][]time.Time
	lru       *list.List
	elems     map[string]*list.Element
	maxEvents int
	window    time.Duration
	maxKeys   int
	lastPrune time.Time
}

// NewWindowLimiter constructs a WindowLimiter (maxKeys defaults to 4096 when <= 0).
func NewWindowLimiter(maxEvents int, window time.Duration, maxKeys int) *WindowLimiter {
	if maxKeys <= 0 {
		maxKeys = defaultWindowKeys
	}
	return &WindowLimiter{
		hits:      make(map[string][]time.Time),
		lru:       list.New(),
		elems:     make(map[string]*list.Element),
		maxEvents: maxEvents,
		window:    window,
		maxKeys:   maxKeys,
	}
}

// Allow records one event at the current time and reports whether it is within budget.
func (l *WindowLimiter) Allow(key string) bool {
	return l.AllowAt(key, time.Now())
}

// AllowAt is Allow evaluated at a specific timestamp (deterministic for tests
// and batch callers carrying a single request timestamp).
func (l *WindowLimiter) AllowAt(key string, now time.Time) bool {
	h := hashKey(key)
	l.mu.Lock()
	defer l.mu.Unlock()

	cutoff := now.Add(-l.window)
	pruned := false
	if now.Sub(l.lastPrune) >= l.window {
		l.pruneLocked(cutoff)
		l.lastPrune = now
		pruned = true
	}

	entries := l.hits[h]
	kept := entries[:0]
	for _, hit := range entries {
		if hit.After(cutoff) {
			kept = append(kept, hit)
		}
	}
	if len(kept) >= l.maxEvents {
		l.hits[h] = kept
		return false
	}
	if _, exists := l.hits[h]; !exists && len(l.hits) >= l.maxKeys {
		if !pruned {
			l.pruneLocked(cutoff)
		}
		if len(l.hits) >= l.maxKeys {
			oldest := l.lru.Back()
			if oldest != nil {
				oldKey := oldest.Value.(string)
				l.removeLocked(oldKey)
			}
		}
	}
	l.hits[h] = append(kept, now)
	if el, ok := l.elems[h]; ok {
		l.lru.MoveToFront(el)
	} else {
		l.elems[h] = l.lru.PushFront(h)
	}
	return true
}

func (l *WindowLimiter) removeLocked(h string) {
	delete(l.hits, h)
	if el, ok := l.elems[h]; ok {
		l.lru.Remove(el)
		delete(l.elems, h)
	}
}

func (l *WindowLimiter) pruneLocked(cutoff time.Time) {
	for h, times := range l.hits {
		if len(times) == 0 || !times[len(times)-1].After(cutoff) {
			l.removeLocked(h)
		}
	}
}

func hashKey(key string) string {
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:])
}
