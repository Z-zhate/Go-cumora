package main

// In-memory LRU + TTL response cache for read endpoints.
//
// Only HTTP 200 responses whose body parses to envelope code==200 are ever
// stored (see main.go), so a cache hit always means "the real upstream answered
// successfully N seconds ago". Writes never populate the cache; they invalidate.

import (
	"container/list"
	"strings"
	"sync"
	"time"
)

// cacheItem is one stored upstream response.
type cacheItem struct {
	Key         string
	Path        string
	Status      int
	ContentType string
	Body        []byte
	Expires     time.Time
}

// lruCache is a bounded, mutex-guarded LRU with per-entry TTL.
type lruCache struct {
	mu    sync.Mutex
	max   int
	ll    *list.List               // front = most recently used
	items map[string]*list.Element // key → element holding cacheItem
}

func newLRUCache(max int) *lruCache {
	if max < 1 {
		max = 1
	}
	return &lruCache{max: max, ll: list.New(), items: make(map[string]*list.Element, max)}
}

// Get returns a live entry. Expired entries are dropped on access — there is no
// background sweeper, so an entry nobody reads again simply never gets evicted.
func (c *lruCache) Get(key string) (cacheItem, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	el, ok := c.items[key]
	if !ok {
		return cacheItem{}, false
	}
	item := el.Value.(cacheItem)
	if !item.Expires.After(time.Now()) {
		c.ll.Remove(el)
		delete(c.items, key)
		return cacheItem{}, false
	}
	c.ll.MoveToFront(el)
	return item, true
}

// Put stores (or refreshes) an entry, evicting the LRU tail when full.
func (c *lruCache) Put(item cacheItem) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if el, ok := c.items[item.Key]; ok {
		el.Value = item
		c.ll.MoveToFront(el)
		return
	}
	c.items[item.Key] = c.ll.PushFront(item)
	for c.ll.Len() > c.max {
		back := c.ll.Back()
		if back == nil {
			break
		}
		c.ll.Remove(back)
		delete(c.items, back.Value.(cacheItem).Key)
	}
}

// InvalidatePrefix drops every entry whose upstream path starts with prefix.
// Returns the number of entries dropped, which the log line reports.
func (c *lruCache) InvalidatePrefix(prefix string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := 0
	for key, el := range c.items {
		if strings.HasPrefix(el.Value.(cacheItem).Path, prefix) {
			c.ll.Remove(el)
			delete(c.items, key)
			n++
		}
	}
	return n
}

// Len reports the live entry count (tests use it).
func (c *lruCache) Len() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.ll.Len()
}
