package lab

import (
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/Fahaxiki123/device-workbench/control"
)

const (
	simControlBinding          = "101-indicator"
	simControlDevice    uint16 = 101
	simIndicatorCommand uint16 = 1
	simProofDelay              = 450 * time.Millisecond
	simControlTimeout          = 2 * time.Second
)

var (
	errSimTarget = errors.New("target is not an enabled synthetic control")
	errSimState  = errors.New("synthetic control view has changed")
	errSimClosed = errors.New("synthetic control stopped")
)

type simControlInput struct {
	Binding  string `json:"binding"`
	Device   uint16 `json:"device"`
	Token    string `json:"token"`
	On       *bool  `json:"on"`
	Scenario string `json:"scenario"`
}
type simControlStatus struct {
	Binding   string        `json:"binding"`
	Device    uint16        `json:"device"`
	Token     string        `json:"token"`
	State     control.State `json:"state"`
	Requested *bool         `json:"requested,omitempty"`
	Observed  *bool         `json:"observed,omitempty"`
	Sequence  uint16        `json:"sequence,omitempty"`
}

// simControl has no dependency on the TCP/UDP gateway, protocol encoder,
// telemetry, storage, hardware, or user-supplied receipt content.
type simControl struct {
	mu       sync.Mutex
	session  *control.Session
	run      string
	revision uint64
	closed   bool
	timer    *time.Timer
	deadline *time.Timer
	request  control.Request
	state    control.State
	// Last exact proof for the current request only. Never reused for another.
	observed *bool
}

func newSimControl() *simControl {
	// This is an in-process device episode, not a device authentication claim.
	// The session never reconnects. A restart invalidates the separate UI token.
	var data [8]byte
	var epoch uint64
	for epoch == 0 {
		_, _ = rand.Read(data[:])
		epoch = binary.LittleEndian.Uint64(data[:])
	}
	session, _ := control.NewSession(epoch, simControlDevice)
	return &simControl{session: session, run: rand.Text()}
}

func (s *simControl) tokenLocked() string {
	return s.run + "." + strconv.FormatUint(s.revision, 10)
}

func (s *simControl) viewLocked() simControlStatus {
	v := simControlStatus{Binding: simControlBinding, Device: simControlDevice,
		Token: s.tokenLocked(), State: s.state, Observed: s.observed}
	if s.request.Sequence != 0 {
		on := s.request.Value == 1
		v.Requested, v.Sequence = &on, s.request.Sequence
	}
	return v
}

func (s *simControl) view() simControlStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.expireLocked(time.Now())
	return s.viewLocked()
}

func (s *simControl) begin(in simControlInput) (simControlStatus, error) {
	if in.Binding != simControlBinding || in.Device != simControlDevice || in.On == nil {
		return simControlStatus{}, errSimTarget
	}
	switch in.Scenario {
	case "normal", "missing", "mismatch":
	default:
		return simControlStatus{}, errSimTarget
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return simControlStatus{}, errSimClosed
	}
	now := time.Now()
	s.expireLocked(now)
	if in.Token != s.tokenLocked() {
		return simControlStatus{}, errSimState
	}
	var value uint32
	if *in.On {
		value = 1
	}
	r, err := s.session.Begin(now, simIndicatorCommand, value, simControlTimeout)
	if err != nil {
		return simControlStatus{}, err
	}
	s.request, s.state, s.observed = r, control.Pending, nil
	s.revision++
	s.deadline = time.AfterFunc(time.Until(r.Deadline), func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.request == r {
			s.expireLocked(time.Now())
		}
	})
	if in.Scenario != "missing" {
		s.timer = time.AfterFunc(simProofDelay, func() {
			// This deliberately synthetic response models a distinct device
			// result. Neither enqueue nor HTTP acceptance counts as a proof.
			appliedValue := r.Value
			if in.Scenario == "mismatch" {
				appliedValue = 1 - appliedValue
			}
			s.receive(control.Receipt{Epoch: r.Epoch, Address: r.Address, Command: r.Command,
				Sequence: r.Sequence, Value: appliedValue, AppliedByDevice: true})
		})
	}
	return s.viewLocked(), nil
}

func (s *simControl) receive(receipt control.Receipt) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	s.expireLocked(now)
	if out, ok := s.session.Confirm(now, receipt); ok {
		applied := out.Request.Value == 1
		s.finishLocked(out.State, &applied)
	}
}

func (s *simControl) expireLocked(now time.Time) {
	if out, ok := s.session.Expire(now); ok {
		s.finishLocked(out.State, nil)
	}
}

func (s *simControl) finishLocked(state control.State, observed *bool) {
	for _, timer := range []*time.Timer{s.timer, s.deadline} {
		if timer != nil {
			timer.Stop()
		}
	}
	s.timer, s.deadline = nil, nil
	s.state, s.observed = state, observed
	s.revision++
}

func (s *simControl) close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = true
	if out, ok := s.session.Close(); ok {
		s.finishLocked(out.State, nil)
	}
}

func (b *Bench) simulatedControlStatus(w http.ResponseWriter, r *http.Request) {
	if b.requireOperator(w, r, false) {
		jsonReply(w, http.StatusOK, b.simControl.view())
	}
}

func (b *Bench) submitSimulatedControl(w http.ResponseWriter, r *http.Request) {
	if !b.requireOperator(w, r, true) {
		return
	}
	ct, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || ct != "application/json" {
		previewError(w, http.StatusUnsupportedMediaType, "只接受 JSON 配置")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1024)
	defer r.Body.Close()
	d := json.NewDecoder(r.Body)
	d.DisallowUnknownFields()
	var input simControlInput
	if err := d.Decode(&input); err != nil || d.Decode(new(any)) != io.EOF {
		previewError(w, http.StatusBadRequest, "模拟请求格式错误")
		return
	}
	view, err := b.simControl.begin(input)
	switch {
	case errors.Is(err, errSimTarget):
		previewError(w, http.StatusUnprocessableEntity, "目标绑定或模拟参数无效，不会改发给其他设备")
	case errors.Is(err, errSimState), errors.Is(err, control.ErrBusy):
		previewError(w, http.StatusConflict, "模拟状态已变化，请先读取，不会自动重试")
	case err != nil:
		previewError(w, http.StatusServiceUnavailable, "模拟会话暂不可用，未提交新指令")
	default:
		jsonReply(w, http.StatusAccepted, view)
	}
}
