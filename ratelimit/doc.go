// Package ratelimit provides bounded, concurrency-safe per-key token-bucket
// (BucketLimiter) and sliding-window (WindowLimiter) rate limiters using
// SHA-256 hashed keys, O(1) LRU eviction, and lazy pruning with no background
// goroutines. Callers pass a key string (e.g. IP, subject, client ID); keys
// are hashed before storage so attacker-controlled long inputs cannot inflate
// retained memory.
package ratelimit
