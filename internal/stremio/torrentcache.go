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
	raw []byte
	at  time.Time
}

// torrentFileCache is a small, bounded, TTL cache mapping a play
// signature to its raw .torrent bytes. It bridges the stateless
// stream→play flow: the .torrent fetched while building the stream list
// (see prowlarr magnet-less resolution) is stashed here so the play
// handler can add it directly to qBittorrent instead of a metadata-less
// magnet. Misses are harmless — the play flow falls back to the magnet.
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

// put stores raw bytes for a release. No-op for an empty key or nil bytes.
func (c *torrentFileCache) put(key string, raw []byte) {
	if key == "" || len(raw) == 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.evictExpiredLocked()
	if len(c.entries) >= torrentFileCacheMax {
		c.evictOldestLocked()
	}
	c.entries[key] = torrentFileEntry{raw: raw, at: c.now()}
}

// get returns the cached bytes for key, or nil if absent/expired. The
// entry is left in place so a retried resolve still finds it.
func (c *torrentFileCache) get(key string) []byte {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.entries[key]
	if !ok {
		return nil
	}
	if c.now().Sub(e.at) > torrentFileCacheTTL {
		delete(c.entries, key)
		return nil
	}
	return e.raw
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
