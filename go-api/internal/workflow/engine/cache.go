package engine

import (
	"container/list"
	"crypto/sha256"
	"sync"
)

type PlanKey struct {
	Tenant, App, Workflow, Revision, Entry string
}

type cacheKey struct {
	PlanKey
	digest [sha256.Size]byte
}

type cacheEntry struct {
	key  cacheKey
	plan *Plan
}

// Cache bounds the number of retained published plans. A cache belongs to
// one compiler (registry). Drafts and incomplete identities bypass it.
type Cache struct {
	compiler Compiler
	capacity int
	mu       sync.Mutex
	entries  map[cacheKey]*list.Element
	lru      list.List
}

func NewCache(c Compiler, capacity int) *Cache {
	return &Cache{compiler: c, capacity: capacity, entries: make(map[cacheKey]*list.Element)}
}

func (c *Cache) lookup(k cacheKey) *Plan {
	if item := c.entries[k]; item != nil {
		c.lru.MoveToFront(item)
		return item.Value.(cacheEntry).plan
	}
	return nil
}

func (c *Cache) Compile(key PlanKey, raw []byte) (*Plan, error) {
	if c.capacity <= 0 || key.Tenant == "" || key.App == "" || key.Workflow == "" || key.Revision == "" || key.Revision == "draft" {
		return c.compiler.Compile(raw, key.Entry)
	}
	k := cacheKey{key, sha256.Sum256(raw)}
	c.mu.Lock()
	cached := c.lookup(k)
	c.mu.Unlock()
	if cached != nil {
		return cached, nil
	}
	// Leave hits and unrelated compilations unblocked on a cold miss.
	plan, err := c.compiler.Compile(raw, key.Entry)
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if other := c.lookup(k); other != nil {
		return other, nil
	}
	if c.lru.Len() >= c.capacity {
		old := c.lru.Back()
		delete(c.entries, old.Value.(cacheEntry).key)
		c.lru.Remove(old)
	}
	c.entries[k] = c.lru.PushFront(cacheEntry{k, plan})
	return plan, nil
}
