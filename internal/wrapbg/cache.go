package wrapbg

import (
	"container/list"
	"crypto/sha256"
	hexenc "encoding/hex"
	"encoding/json"
	"strconv"
	"sync"
)

// Key names a share image by what it shows: the user, the year, the
// card's data and anything else drawn over it (say, whether names are
// hidden). Any change to them is another key, so a cached image is never
// stale; the cache is in memory, so a deploy that changes a drawing
// starts it empty.
func Key(user int64, year int, c Card, extra ...string) string {
	h := sha256.New()
	h.Write([]byte(strconv.FormatInt(user, 10) + "/" + strconv.Itoa(year) + "/"))
	data, _ := json.Marshal(c) // plain data: it can't fail
	h.Write(data)
	for _, e := range extra {
		h.Write([]byte{0})
		h.Write([]byte(e))
	}
	return hexenc.EncodeToString(h.Sum(nil))
}

// Cache keeps rendered share images in memory, least recently used out
// first once they pass a byte budget. Safe for concurrent use; two misses
// on one key at once may both build it.
type Cache struct {
	mu    sync.Mutex
	limit int
	size  int
	order *list.List // front: most recently used
	items map[string]*list.Element
}

type entry struct {
	key  string
	data []byte
}

// NewCache keeps up to limit bytes of images.
func NewCache(limit int) *Cache {
	return &Cache{limit: limit, order: list.New(), items: map[string]*list.Element{}}
}

// Get returns key's image, building it on a miss and keeping it when
// build says it's whole.
func (c *Cache) Get(key string, build func() (data []byte, whole bool, err error)) ([]byte, error) {
	c.mu.Lock()
	if e, ok := c.items[key]; ok {
		c.order.MoveToFront(e)
		data := e.Value.(*entry).data
		c.mu.Unlock()
		return data, nil
	}
	c.mu.Unlock()
	data, whole, err := build()
	if err != nil {
		return nil, err
	}
	if !whole {
		return data, nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.items[key]; ok || len(data) > c.limit {
		return data, nil
	}
	c.items[key] = c.order.PushFront(&entry{key, data})
	c.size += len(data)
	for c.size > c.limit {
		last := c.order.Back()
		e := last.Value.(*entry)
		c.order.Remove(last)
		delete(c.items, e.key)
		c.size -= len(e.data)
	}
	return data, nil
}
