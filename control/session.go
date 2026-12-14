// Package control models the state of a simulated control session.
// It does not connect to any terminal and never sends a command itself.
package control

import (
	"errors"
	"sync"
	"time"
)

type State string

const (
	Pending State = "pending"
	Applied State = "applied"
	Unknown State = "unknown"
)

var ErrUnavailable = errors.New("no active simulated session or pending command")
var ErrBusy = errors.New("a command is already pending")
var ErrSessionExhausted = errors.New("sequence exhausted; close this session without replaying old commands")

type Request struct {
	Epoch                      uint64
	Address, Command, Sequence uint16
	Value                      uint32
	Deadline                   time.Time
}
type Receipt struct {
	Epoch                      uint64
	Address, Command, Sequence uint16
	Value                      uint32
	AppliedByDevice            bool
}
type Outcome struct {
	Request Request
	State   State
}

// Session tracks one test device and one authenticated transport incarnation.
// A future transport must assign a fresh Epoch and reject buffered old downlink;
// Epoch is not a claim that the wire sequence alone authenticates anything.
type Session struct {
	mu       sync.Mutex
	epoch    uint64
	address  uint16
	next     uint32
	live     bool
	inFlight *Request
}

func NewSession(epoch uint64, address uint16) (*Session, error) {
	if epoch == 0 {
		return nil, ErrUnavailable
	}
	return &Session{epoch: epoch, address: address, next: 1, live: true}, nil
}

func (s *Session) Begin(now time.Time, command uint16, value uint32, timeout time.Duration) (Request, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.live || timeout <= 0 {
		return Request{}, ErrUnavailable
	}
	if s.inFlight != nil {
		return Request{}, ErrBusy
	}
	if s.next > 0xffff {
		return Request{}, ErrSessionExhausted
	}
	r := Request{s.epoch, s.address, command, uint16(s.next), value, now.Add(timeout)}
	s.next++
	s.inFlight = &r
	return r, nil
}

// Retry returns only the exact still-pending request and never extends its deadline.
func (s *Session) Retry(now time.Time) (Request, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.live || s.inFlight == nil || !now.Before(s.inFlight.Deadline) {
		return Request{}, ErrUnavailable
	}
	return *s.inFlight, nil
}

func (s *Session) Confirm(now time.Time, a Receipt) (Outcome, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r := s.inFlight
	if !s.live || r == nil || !now.Before(r.Deadline) || !a.AppliedByDevice ||
		a.Epoch != r.Epoch || a.Address != r.Address || a.Command != r.Command ||
		a.Sequence != r.Sequence || a.Value != r.Value {
		return Outcome{}, false
	}
	s.inFlight = nil
	return Outcome{*r, Applied}, true
}

func (s *Session) Expire(now time.Time) (Outcome, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.inFlight == nil || now.Before(s.inFlight.Deadline) {
		return Outcome{}, false
	}
	r := *s.inFlight
	s.inFlight = nil
	return Outcome{r, Unknown}, true
}

func (s *Session) Close() (Outcome, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.live = false
	if s.inFlight == nil {
		return Outcome{}, false
	}
	r := *s.inFlight
	s.inFlight = nil
	return Outcome{r, Unknown}, true
}
