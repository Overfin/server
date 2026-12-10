package images

import (
	"container/list"
	"strings"
	"sync"
)

// ---- Encoded image cache ------------------------------------------------------

type entry struct {
	data        []byte
	contentType string
}

// lru keeps the most recently used images, up to a total size in bytes.
type lru struct {
	mu       sync.Mutex
	max, cur int
	order    *list.List // front = most recent
	items    map[string]*list.Element
}

type lruItem struct {
	key string
	val entry
}

func newLRU(maxBytes int) *lru {
	return &lru{max: maxBytes, order: list.New(), items: make(map[string]*list.Element)}
}

func (c *lru) get(key string) (entry, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	el, ok := c.items[key]
	if !ok {
		return entry{}, false
	}
	c.order.MoveToFront(el)
	return el.Value.(*lruItem).val, true
}

func (c *lru) put(key string, val entry) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(val.data) > c.max {
		return // larger than the whole cache: don't keep it
	}
	if el, ok := c.items[key]; ok {
		c.cur -= len(el.Value.(*lruItem).val.data)
		c.order.Remove(el)
		delete(c.items, key)
	}
	c.items[key] = c.order.PushFront(&lruItem{key: key, val: val})
	c.cur += len(val.data)
	for c.cur > c.max {
		oldest := c.order.Back()
		it := oldest.Value.(*lruItem)
		c.order.Remove(oldest)
		delete(c.items, it.key)
		c.cur -= len(it.val.data)
	}
}

// dropPrefix forgets every image whose key starts with prefix.
func (c *lru) dropPrefix(prefix string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for key, el := range c.items {
		if strings.HasPrefix(key, prefix) {
			c.cur -= len(el.Value.(*lruItem).val.data)
			c.order.Remove(el)
			delete(c.items, key)
		}
	}
}

// ---- Access decisions -----------------------------------------------------------
