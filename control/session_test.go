package control

import (
	"errors"
	"testing"
	"time"
)

func TestOldReplyAndReconnectNeverApplyPending(t *testing.T) {
	now := time.Unix(0, 0)
	old, _ := NewSession(1, 11)
	first, err := old.Begin(now, 7, 65, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	retry, err := old.Retry(now)
	if retry != first || err != nil {
		t.Fatalf("retry is different %+v, %v", retry, err)
	}
	if _, err := old.Begin(now, 7, 65, time.Second); !errors.Is(err, ErrBusy) {
		t.Fatal(err)
	}
	lost, ok := old.Close()
	if !ok || lost.State != Unknown {
		t.Fatal(lost)
	}
	if _, err := old.Retry(now); !errors.Is(err, ErrUnavailable) {
		t.Fatal(err)
	}

	current, _ := NewSession(2, 11)
	second, err := current.Begin(now, 7, 65, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	receipt := Receipt{1, 11, 7, first.Sequence, 65, true}
	if _, ok := current.Confirm(now, receipt); ok {
		t.Fatal("old epoch confirmed")
	}
	receipt.Epoch = 2
	receipt.Sequence = second.Sequence
	receipt.Address = 22
	if _, ok := current.Confirm(now, receipt); ok {
		t.Fatal("wrong device confirmed")
	}
	receipt.Address = 11
	receipt.AppliedByDevice = false
	if _, ok := current.Confirm(now, receipt); ok {
		t.Fatal("transport-only receipt confirmed")
	}
	receipt.AppliedByDevice = true
	if done, ok := current.Confirm(now, receipt); !ok || done.State != Applied {
		t.Fatal(done)
	}
	if _, ok := current.Confirm(now, receipt); ok {
		t.Fatal("duplicate completion")
	}
}

func TestTimeoutAndSequenceNeverWrapWithinSession(t *testing.T) {
	now := time.Unix(1, 0)
	session, _ := NewSession(3, 11)
	session.next = 0xffff
	r, err := session.Begin(now, 7, 101, time.Second)
	if err != nil || r.Sequence != 0xffff {
		t.Fatal(err, r)
	}
	later := now.Add(time.Second)
	if _, ok := session.Confirm(later, Receipt{3, 11, 7, r.Sequence, 101, true}); ok {
		t.Fatal("late completion")
	}
	if state, ok := session.Expire(later); !ok || state.State != Unknown {
		t.Fatal(state)
	}
	if _, err := session.Begin(later, 7, 101, time.Second); !errors.Is(err, ErrSessionExhausted) {
		t.Fatal(err)
	}
}
