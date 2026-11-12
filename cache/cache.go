// Package cache is a sharded in-memory cache with TTL and generics.
//
//	users := cache.New[int64, User](cache.Options{TTL: 5 * time.Minute})
//	u, err := users.Remember(id, 0, func() (User, error) { return model.Find[User](ctx, id) })
package cache

import (
	"hash/maphash"
	"sync"
	"time"
)

const shardCount = 32

// Options configure a cache.
type Options struct {
	// TTL used when Set/Remember receive 0. 0 = never expire.
	TTL time.Duration
	// MaxEntries per cache (approximate, enforced per shard). 0 = unlimited.
	MaxEntries int
	// CleanupInterval for expired entries (default 1 minute).
	CleanupInterval time.Duration
}

type entry[V any] struct {
	value   V
	expires int64 // unix nano, 0 = never
}

type call[V any] struct {
	wg  sync.WaitGroup
	val V
	err error
}

type shard[K comparable, V any] struct {
	mu    sync.RWMutex
	items map[K]entry[V]
	calls map[K]*call[V]
}

// Cache is safe for concurrent use.
type Cache[K comparable, V any] struct {
	opts   Options
	seed   maphash.Seed
	shards [shardCount]*shard[K, V]
	stop   chan struct{}
	once   sync.Once
}

// New creates a cache and starts its janitor goroutine (stop it with Close).
func New[K comparable, V any](opts ...Options) *Cache[K, V] {
	var o Options
	if len(opts) > 0 {
		o = opts[0]
	}
	if o.CleanupInterval <= 0 {
		o.CleanupInterval = time.Minute
	}
	c := &Cache[K, V]{opts: o, seed: maphash.MakeSeed(), stop: make(chan struct{})}
	for i := range c.shards {
		c.shards[i] = &shard[K, V]{items: map[K]entry[V]{}, calls: map[K]*call[V]{}}
	}
	go c.janitor()
	return c
}

func (c *Cache[K, V]) shard(key K) *shard[K, V] {
	return c.shards[maphash.Comparable(c.seed, key)%shardCount]
}

func (c *Cache[K, V]) expiry(ttl time.Duration) int64 {
	if ttl == 0 {
		ttl = c.opts.TTL
	}
	if ttl <= 0 {
		return 0
	}
	return time.Now().Add(ttl).UnixNano()
}

// Get returns the value and true when present and not expired.
func (c *Cache[K, V]) Get(key K) (V, bool) {
	s := c.shard(key)
	s.mu.RLock()
	e, ok := s.items[key]
	s.mu.RUnlock()
	if !ok || (e.expires != 0 && time.Now().UnixNano() > e.expires) {
		var zero V
		return zero, false
	}
	return e.value, true
}

// Set stores a value. ttl 0 uses Options.TTL; negative means no expiry.
func (c *Cache[K, V]) Set(key K, value V, ttl time.Duration) {
	s := c.shard(key)
	exp := int64(0)
	if ttl >= 0 {
		exp = c.expiry(ttl)
	}
	s.mu.Lock()
	if c.opts.MaxEntries > 0 && len(s.items) >= c.opts.MaxEntries/shardCount+1 {
		if _, exists := s.items[key]; !exists {
			for k := range s.items { // evict one arbitrary entry
				delete(s.items, k)
				break
			}
		}
	}
	s.items[key] = entry[V]{value: value, expires: exp}
	s.mu.Unlock()
}

// Delete removes a key.
func (c *Cache[K, V]) Delete(key K) {
	s := c.shard(key)
	s.mu.Lock()
	delete(s.items, key)
	s.mu.Unlock()
}

// DeleteFunc removes every key for which fn returns true.
func (c *Cache[K, V]) DeleteFunc(fn func(K) bool) {
	for _, s := range c.shards {
		s.mu.Lock()
		for k := range s.items {
			if fn(k) {
				delete(s.items, k)
			}
		}
		s.mu.Unlock()
	}
}

// Clear removes everything.
func (c *Cache[K, V]) Clear() {
	for _, s := range c.shards {
		s.mu.Lock()
		s.items = map[K]entry[V]{}
		s.mu.Unlock()
	}
}

// Len returns the number of stored entries (including not yet purged expired ones).
func (c *Cache[K, V]) Len() int {
	n := 0
	for _, s := range c.shards {
		s.mu.RLock()
		n += len(s.items)
		s.mu.RUnlock()
	}
	return n
}

// Remember returns the cached value or calls fn once (concurrent callers for
// the same key wait for the same call) and caches its result. Errors are not cached.
func (c *Cache[K, V]) Remember(key K, ttl time.Duration, fn func() (V, error)) (V, error) {
	if v, ok := c.Get(key); ok {
		return v, nil
	}
	s := c.shard(key)
	s.mu.Lock()
	if e, ok := s.items[key]; ok && (e.expires == 0 || time.Now().UnixNano() <= e.expires) {
		s.mu.Unlock()
		return e.value, nil
	}
	if cl, ok := s.calls[key]; ok {
		s.mu.Unlock()
		cl.wg.Wait()
		return cl.val, cl.err
	}
	cl := &call[V]{}
	cl.wg.Add(1)
	s.calls[key] = cl
	s.mu.Unlock()

	func() {
		defer func() {
			if r := recover(); r != nil {
				cl.err = panicError{r}
			}
		}()
		cl.val, cl.err = fn()
	}()
	if cl.err == nil {
		c.Set(key, cl.val, ttl)
	}
	s.mu.Lock()
	delete(s.calls, key)
	s.mu.Unlock()
	cl.wg.Done()
	return cl.val, cl.err
}

// Close stops the janitor goroutine.
func (c *Cache[K, V]) Close() { c.once.Do(func() { close(c.stop) }) }

func (c *Cache[K, V]) janitor() {
	t := time.NewTicker(c.opts.CleanupInterval)
	defer t.Stop()
	for {
		select {
		case <-c.stop:
			return
		case <-t.C:
			now := time.Now().UnixNano()
			for _, s := range c.shards {
				s.mu.Lock()
				for k, e := range s.items {
					if e.expires != 0 && now > e.expires {
						delete(s.items, k)
					}
				}
				s.mu.Unlock()
			}
		}
	}
}

type panicError struct{ v any }

func (p panicError) Error() string { return "cache: panic in Remember callback" }

// Default is a general purpose string-keyed cache.
var Default = New[string, any](Options{TTL: 10 * time.Minute})

// Get reads from Default.
func Get(key string) (any, bool) { return Default.Get(key) }

// Set writes to Default.
func Set(key string, v any, ttl time.Duration) { Default.Set(key, v, ttl) }

// Delete removes from Default.
func Delete(key string) { Default.Delete(key) }

// Remember uses Default with a typed result.
func Remember[V any](key string, ttl time.Duration, fn func() (V, error)) (V, error) {
	v, err := Default.Remember(key, ttl, func() (any, error) { return fn() })
	if err != nil {
		var zero V
		return zero, err
	}
	typed, _ := v.(V)
	return typed, nil
}
