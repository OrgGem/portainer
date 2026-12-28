package audit

import (
	"slices"
	"time"
)

const (
	// Losses closer together than this belong to one incident.
	gapJoinSeconds = 60
	maxGaps        = 64
)

// gap is a span of time in which events may be missing.
type gap struct{ from, to int64 }

func (s *Store) markGap(at int64) {
	s.gapMu.Lock()
	defer s.gapMu.Unlock()
	if n := len(s.gaps); n > 0 && at <= s.gaps[n-1].to+gapJoinSeconds {
		s.gaps[n-1] = gap{min(s.gaps[n-1].from, at), max(s.gaps[n-1].to, at)}
		return
	}
	s.gaps = append(s.gaps, gap{at, at})
	if len(s.gaps) > maxGaps {
		// Merging the two oldest only ever reports more as incomplete.
		s.gaps[1].from = s.gaps[0].from
		s.gaps = s.gaps[1:]
	}
}

// hasGap reports whether events may be missing between from and to. A zero to
// means no upper bound.
func (s *Store) hasGap(from, to int64) bool {
	s.gapMu.Lock()
	defer s.gapMu.Unlock()
	return slices.ContainsFunc(s.gaps, func(g gap) bool { return g.to >= from && (to == 0 || to > g.from) })
}

// expireGaps forgets losses from days that retention no longer keeps.
func (s *Store) expireGaps(now time.Time, days int) {
	oldest := (now.Unix()/86400 - int64(days) + 1) * 86400
	s.gapMu.Lock()
	defer s.gapMu.Unlock()
	s.gaps = slices.DeleteFunc(s.gaps, func(g gap) bool { return g.to < oldest })
}

func (s *Store) encodeGaps() []byte {
	s.gapMu.Lock()
	defer s.gapMu.Unlock()
	out := []byte{}
	for _, g := range s.gaps {
		out = append(out, key(uint64(g.from))...)
		out = append(out, key(uint64(g.to))...)
	}
	return out
}

func decodeGaps(data []byte) []gap {
	var out []gap
	for ; len(data) >= 16; data = data[16:] {
		out = append(out, gap{int64(decode(data[:8])), int64(decode(data[8:16]))})
	}
	return out
}
