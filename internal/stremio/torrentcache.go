package stremio

import (
	"sync"
	"time"
)

// torrentFileCacheTTL bounds how long a fetched .torrent stays cached
// between a stream (browse) request and the play that follows it.
const torrentFileCacheTTL = 30 * time.Minute

// torrentFileCacheMax caps the number of cached .torrent files so a burst
// of searches cannot grow memory without bound. Oldest entries are
// evicted first.
const torrentFileCacheMax = 512

type torrentFileEntry struct {
	indexerID int
	raw       []byte
	at        time.Time
}

// torrentFileCache remembers the source and optional .torrent for each
// release between browse and play. On a miss the magnet still works, but
// an unknown source must not suppress a profile's next search.
type torrentFileCache struct {
	mu      sync.Mutex
	entries map[string]torrentFileEntry
	now     func() time.Time // injectable for tests
}

func newTorrentFileCache() *torrentFileCache {
	return &torrentFileCache{
		entries: map[string]torrentFileEntry{},
		now:     time.Now,
	}
}

func (c *torrentFileCache) put(key string, indexerID int, raw []byte) {
	if key == "" || indexerID <= 0 && len(raw) == 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.evictExpiredLocked()
	if len(c.entries) >= torrentFileCacheMax {
		c.evictOldestLocked()
	}
	c.entries[key] = torrentFileEntry{indexerID: indexerID, raw: raw, at: c.now()}
}

func (c *torrentFileCache) get(key string) torrentFileEntry {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.entries[key]
	if !ok {
		return torrentFileEntry{}
	}
	if c.now().Sub(e.at) > torrentFileCacheTTL {
		delete(c.entries, key)
		return torrentFileEntry{}
	}
	return e
}

func (c *torrentFileCache) evictExpiredLocked() {
	for h, e := range c.entries {
		if c.now().Sub(e.at) > torrentFileCacheTTL {
			delete(c.entries, h)
		}
	}
}

func (c *torrentFileCache) evictOldestLocked() {
	var oldestKey string
	var oldestAt time.Time
	for h, e := range c.entries {
		if oldestKey == "" || e.at.Before(oldestAt) {
			oldestKey, oldestAt = h, e.at
		}
	}
	if oldestKey != "" {
		delete(c.entries, oldestKey)
	}
}
