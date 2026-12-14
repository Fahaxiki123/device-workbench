package protocol

import (
	"errors"
	"time"
)

type StreamStats struct {
	InvalidCandidates uint64
	ExpiredCandidates uint64
}

// Stream belongs to a single transport session. Call Tick on read deadlines,
// even if no more bytes arrive. It retains at most MaxFrame pending bytes.
type Stream struct {
	codec     *Codec
	deadline  time.Duration
	candidate time.Time
	buf       [MaxFrame]byte
	used      int
	stats     StreamStats
}

func NewStream(c *Codec, deadline time.Duration) (*Stream, error) {
	if c == nil || deadline <= 0 {
		return nil, errors.New("codec and positive frame deadline required")
	}
	return &Stream{codec: c, deadline: deadline}, nil
}

func (s *Stream) Stats() StreamStats { return s.stats }

func (s *Stream) Feed(now time.Time, data []byte, emit func(Frame)) {
	s.scan(now, emit)
	for _, b := range data {
		if s.used == 0 {
			s.candidate = now
		}
		s.buf[s.used] = b
		s.used++
		s.scan(now, emit)
	}
}

func (s *Stream) Tick(now time.Time, emit func(Frame)) { s.scan(now, emit) }

func (s *Stream) drop(n int, now time.Time) {
	s.used = copy(s.buf[:], s.buf[n:s.used])
	s.candidate = now
}

func (s *Stream) scan(now time.Time, emit func(Frame)) {
	for s.used > 0 {
		if s.buf[0] != s.codec.head[0] || (s.used >= 2 && s.buf[1] != s.codec.head[1]) {
			s.drop(1, now)
			continue
		}
		p := s.buf[:s.used]
		n, err := s.codec.expected(p)
		if err != nil {
			s.stats.InvalidCandidates++
			s.drop(1, now)
			continue
		}
		if n == 0 || len(p) < n {
			if now.Sub(s.candidate) >= s.deadline {
				s.stats.ExpiredCandidates++
				s.drop(1, now)
				continue
			}
			return
		}
		f, err := s.codec.DecodeDatagram(p[:n])
		if err != nil {
			s.stats.InvalidCandidates++
			s.drop(1, now)
			continue
		}
		s.drop(n, now)
		emit(f)
	}
}
