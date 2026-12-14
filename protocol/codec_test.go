package protocol

import (
	"encoding/hex"
	"reflect"
	"testing"
	"time"
)

func fixture(t *testing.T, v Version) *Codec {
	t.Helper()
	c, err := New(Config{Version: v, Head: [2]byte{0xa5, 0x5a}, Tail: [2]byte{0x0d, 0x0a},
		CRC: CRC16Modbus, LegacyWords: map[uint16]int{7: 2}})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func encoded(t *testing.T, c *Codec, f Frame) []byte {
	t.Helper()
	p, err := c.Encode(f)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

var signal = Frame{Address: 11, Command: 7, Words: []uint32{0x330a0d44, 12}}

func TestDecodeBothVersions(t *testing.T) {
	if got := CRC16Modbus([]byte("123456789")); got != 0x4b37 {
		t.Fatalf("CRC %04x", got)
	}
	for _, v := range []Version{Legacy, LengthAndSequence} {
		c := fixture(t, v)
		p := encoded(t, c, signal)
		got, err := c.DecodeDatagram(p)
		if err != nil || !reflect.DeepEqual(got, signal) {
			t.Fatalf("%v %v", got, err)
		}
		for _, bad := range [][]byte{p[:len(p)-1], append(append([]byte{}, p...), p...)} {
			if _, err := c.DecodeDatagram(bad); err == nil {
				t.Fatalf("accepted incomplete or combined datagram")
			}
		}
	}
}

func TestIndependentGoldenVector(t *testing.T) {
	c := fixture(t, LengthAndSequence)
	golden, err := hex.DecodeString("a55a12000b0007000000440d0a331d430d0a")
	if err != nil {
		t.Fatal(err)
	}
	got, err := c.DecodeDatagram(golden)
	if err != nil || got.Address != 11 || got.Command != 7 || got.Sequence != 0 ||
		!reflect.DeepEqual(got.Words, []uint32{0x330a0d44}) {
		t.Fatalf("%+v: %v", got, err)
	}
}

func TestTwoFramesAllSplitPoints(t *testing.T) {
	c := fixture(t, LengthAndSequence)
	next := Frame{Address: 22, Command: 7, Sequence: 257, Words: []uint32{8}}
	all := append(encoded(t, c, signal), encoded(t, c, next)...)
	for split := 0; split <= len(all); split++ {
		s, _ := NewStream(c, time.Second)
		start := time.Unix(10, 0)
		var good []Frame
		emit := func(f Frame) { good = append(good, f) }
		s.Feed(start, all[:split], emit)
		s.Feed(start.Add(time.Millisecond), all[split:], emit)
		if !reflect.DeepEqual(good, []Frame{signal, next}) {
			t.Fatalf("split %d, got %v", split, good)
		}
	}
}

func TestInvalidAndStalledCandidateRecovery(t *testing.T) {
	c := fixture(t, LengthAndSequence)
	good := encoded(t, c, signal)
	for _, lead := range [][]byte{
		{0xa5, 0x5a, 10, 0},
		{0xa5, 0x5a, 0x84, 0x03},
		{0xa5, 0x5a, 0, 2},    // 512 within cap but not 14 + 4N
		{0xa5, 0x5a, 0xfe, 1}, // 510 is plausible; Tick must unstick it
		append([]byte{}, good...),
	} {
		if len(lead) == len(good) {
			lead[len(lead)-4] ^= 1
		}
		s, _ := NewStream(c, time.Second)
		start := time.Unix(10, 0)
		var found []Frame
		emit := func(f Frame) { found = append(found, f) }
		s.Feed(start, append(lead, good...), emit)
		s.Tick(start.Add(time.Second), emit)
		if !reflect.DeepEqual(found, []Frame{signal}) {
			t.Fatalf("lead %x got %v", lead, found)
		}
		if len(lead) == 4 && lead[2] == 0xfe && s.Stats().ExpiredCandidates != 1 {
			t.Fatal(s.Stats())
		}
	}
}

func TestBoundedLargestAndLegacyUnknown(t *testing.T) {
	c := fixture(t, LengthAndSequence)
	p := encoded(t, c, Frame{Words: make([]uint32, 124)})
	if len(p) != 510 {
		t.Fatalf("len=%d", len(p))
	}
	if _, err := c.Encode(Frame{Words: make([]uint32, 125)}); err == nil {
		t.Fatal("oversize encoded")
	}
	l := fixture(t, Legacy)
	if _, err := l.Encode(Frame{Command: 0xffff, Words: signal.Words}); err == nil {
		t.Fatal("unknown legacy command encoded")
	}
}

func FuzzStreamStaysBounded(f *testing.F) {
	f.Add([]byte{0xa5, 0x5a, 0xfe, 1})
	f.Add([]byte{0xa5, 0x5a, 0x0d, 0x0a})
	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > 16384 {
			t.Skip()
		}
		c := fixture(t, LengthAndSequence)
		d, _ := NewStream(c, time.Millisecond)
		now := time.Unix(1, 0)
		d.Feed(now, data, func(Frame) {})
		d.Tick(now.Add(2*time.Millisecond), func(Frame) {})
		if d.used >= MaxFrame {
			t.Fatal("stream buffer over capacity")
		}
	})
}
