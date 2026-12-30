package stremio

import (
	"testing"
	"time"
)

func TestTorrentFileCachePutGet(t *testing.T) {
	c := newTorrentFileCache()
	c.put("abc", 0, []byte("data"))

	if got := c.get("abc").raw; string(got) != "data" {
		t.Errorf("get = %q, want data", got)
	}
	if got := c.get("missing").raw; got != nil {
		t.Errorf("get(missing) = %q, want nil", got)
	}
	// Empty inputs are ignored.
	c.put("", 0, []byte("x"))
	c.put("y", 0, nil)
	if c.get("y").raw != nil {
		t.Error("nil bytes should not be stored")
	}
}

func TestTorrentFileCacheTTL(t *testing.T) {
	now := time.Unix(1000, 0)
	c := newTorrentFileCache()
	c.now = func() time.Time { return now }

	c.put("abc", 0, []byte("data"))
	now = now.Add(torrentFileCacheTTL + time.Second)
	if got := c.get("abc").raw; got != nil {
		t.Errorf("expired entry returned %q, want nil", got)
	}
}

func TestTorrentFileCacheEvictsOldestOverCap(t *testing.T) {
	now := time.Unix(0, 0)
	c := newTorrentFileCache()
	c.now = func() time.Time { return now }

	// First inserted is the oldest; fill to capacity, then one more.
	c.put("oldest", 0, []byte("o"))
	for i := 0; i < torrentFileCacheMax; i++ {
		now = now.Add(time.Second)
		c.put(string(rune('A'+i%26))+time.Duration(i).String(), 0, []byte("x"))
	}
	if c.get("oldest").raw != nil {
		t.Error("oldest entry should have been evicted once over capacity")
	}
}
