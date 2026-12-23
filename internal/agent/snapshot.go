package agent

// State snapshots (CODING-APPROACH.md section 6): plain values for adapters at the edge.

// Snapshot is a node agent's vital signs.
type Snapshot struct {
	Running  int // attempts held: from grant until flamed has a definite answer
	Capacity Capacity
	Free     Capacity
	Draining bool
	Cache    CacheSnapshot
}

// CacheSnapshot is the blob cache's use. Used counts entries and reservations of
// fetches in flight; pinned entries cannot be evicted.
type CacheSnapshot struct {
	UsedBytes     int64
	CapBytes      int64
	PinnedBytes   int64
	Entries       int
	PinnedEntries int
}

// Snapshot reports the node's vital signs.
func (n *Node) Snapshot() Snapshot {
	s := Snapshot{Capacity: n.cfg.Capacity, Free: n.free()}
	n.mu.Lock()
	s.Running, s.Draining = len(n.attempts), n.draining
	n.mu.Unlock()
	if n.cache != nil {
		s.Cache = n.cache.Snapshot()
	}
	return s
}

// Snapshot reports the cache's use.
func (c *BlobCache) Snapshot() CacheSnapshot {
	c.mu.Lock()
	defer c.mu.Unlock()
	s := CacheSnapshot{UsedBytes: c.used, CapBytes: c.cap, Entries: len(c.entries)}
	for _, e := range c.entries {
		if e.pins > 0 {
			s.PinnedEntries++
			s.PinnedBytes += e.size
		}
	}
	return s
}
