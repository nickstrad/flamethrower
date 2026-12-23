package agent

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
)

// LogSpool receives every console byte of one attempt (PLAN.md section 4, step 7). It
// records up to Cap bytes into numbered segment files of SegmentSize bytes in Dir; past
// the cap it keeps accepting (so the guest never blocks) but drops the bytes and counts
// them. Write never fails because of the cap; it fails only on a local disk error, and
// then it stops recording and counts the rest as dropped.
type LogSpool struct {
	Dir         string
	Cap         int64
	SegmentSize int64

	mu       sync.Mutex
	recorded int64
	dropped  int64
	seq      int
	cur      *os.File
	curLen   int64
	sealed   []int // segment numbers that are full and closed
	err      error
	onSeal   func(seq int)
}

// NewLogSpool creates the spool directory.
func NewLogSpool(dir string, capBytes, segmentSize int64) (*LogSpool, error) {
	if segmentSize <= 0 {
		segmentSize = 1 << 20
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("log spool: %w", err)
	}
	return &LogSpool{Dir: dir, Cap: capBytes, SegmentSize: segmentSize}, nil
}

// OnSeal registers a callback invoked (outside the lock) when a segment fills.
func (s *LogSpool) OnSeal(fn func(seq int)) { s.mu.Lock(); s.onSeal = fn; s.mu.Unlock() }

// SegmentPath is the local file of segment seq.
func (s *LogSpool) SegmentPath(seq int) string {
	return filepath.Join(s.Dir, fmt.Sprintf("%06d.log", seq))
}

func (s *LogSpool) Write(p []byte) (int, error) {
	s.mu.Lock()
	var sealed []int
	n := len(p)
	for len(p) > 0 {
		if s.err != nil || s.recorded >= s.Cap {
			s.dropped += int64(len(p))
			break
		}
		if s.cur == nil {
			s.seq++
			f, err := os.OpenFile(s.SegmentPath(s.seq), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
			if err != nil {
				s.err = err
				continue
			}
			s.cur, s.curLen = f, 0
		}
		room := s.SegmentSize - s.curLen
		if left := s.Cap - s.recorded; left < room {
			room = left
		}
		chunk := p
		if int64(len(chunk)) > room {
			chunk = chunk[:room]
		}
		w, err := s.cur.Write(chunk)
		s.recorded += int64(w)
		s.curLen += int64(w)
		p = p[w:]
		if err != nil {
			s.err = err
			continue
		}
		if s.curLen >= s.SegmentSize {
			if err := s.cur.Close(); err != nil {
				s.err = err
			}
			s.cur = nil
			s.sealed = append(s.sealed, s.seq)
			sealed = append(sealed, s.seq)
		}
	}
	cb := s.onSeal
	s.mu.Unlock()
	if cb != nil {
		for _, q := range sealed {
			cb(q)
		}
	}
	return n, nil
}

// Flush seals the current segment if it holds any bytes, so a live follower sees them
// without waiting for the segment to fill (PLAN.md slice 6). Segment numbers stay
// contiguous: an empty segment is never sealed.
func (s *LogSpool) Flush() {
	s.mu.Lock()
	var sealed int
	if s.cur != nil && s.curLen > 0 {
		if err := s.cur.Close(); err != nil && s.err == nil {
			s.err = err
		}
		s.cur = nil
		s.sealed = append(s.sealed, s.seq)
		sealed = s.seq
	}
	cb := s.onSeal
	s.mu.Unlock()
	if cb != nil && sealed > 0 {
		cb(sealed)
	}
}

// Close seals the current segment. It returns the number of segments written.
func (s *LogSpool) Close() (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cur != nil {
		if err := s.cur.Close(); err != nil && s.err == nil {
			s.err = err
		}
		s.cur = nil
		s.sealed = append(s.sealed, s.seq)
	}
	return s.seq, s.err
}

// Stats reports recorded and dropped bytes.
func (s *LogSpool) Stats() (recorded, dropped int64, segments int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.recorded, s.dropped, s.seq
}
