package gitguard

import (
	"os"
	"sync"
	"syscall"
)

// Cache keeps what was read from each config file and hook, keyed by the
// file's identity and change time, so a poll of an unchanged repo runs no
// git and hashes nothing. Any write to a file changes its ctime. Safe for
// concurrent use; the zero value is not: use NewCache.
type Cache struct {
	mu     sync.Mutex
	config map[string]cached[[]keyValue]
	hashes map[string]cached[string]
}

type cached[T any] struct {
	id fileID
	v  T
}

// fileID is what changes whenever a file's content or metadata does.
type fileID struct {
	dev, ino         uint64
	size             int64
	mtimeNs, ctimeNs int64
	mode             uint32
}

// NewCache makes an empty cache.
func NewCache() *Cache {
	return &Cache{config: map[string]cached[[]keyValue]{}, hashes: map[string]cached[string]{}}
}

// idOf is path's identity (following links), or ok false.
func idOf(path string) (fileID, bool) {
	fi, err := os.Stat(path)
	if err != nil {
		return fileID{}, false
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return fileID{}, false
	}
	return fileID{
		dev: uint64(st.Dev), ino: st.Ino, size: st.Size, mode: uint32(st.Mode),
		mtimeNs: fi.ModTime().UnixNano(), ctimeNs: ctimeNs(st),
	}, true
}

func (c *Cache) getConfig(path string, id fileID) ([]keyValue, bool) {
	if c == nil {
		return nil, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.config[path]
	return e.v, ok && e.id == id
}

func (c *Cache) putConfig(path string, id fileID, kvs []keyValue) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.config[path] = cached[[]keyValue]{id, kvs}
}

func (c *Cache) getHash(path string, id fileID) (string, bool) {
	if c == nil {
		return "", false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.hashes[path]
	return e.v, ok && e.id == id
}

func (c *Cache) putHash(path string, id fileID, h string) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.hashes[path] = cached[string]{id, h}
}
