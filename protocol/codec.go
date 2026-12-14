// Package protocol implements an explicitly configured framed word protocol.
// It owns no network listeners and performs no device actions.
package protocol

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
)

const MaxFrame = 512

var ErrFrame = errors.New("invalid frame")
var ErrSize = errors.New("invalid frame size")

type Version uint8

const (
	Legacy            Version = 1
	LengthAndSequence Version = 2
)

type Frame struct {
	Address  uint16
	Command  uint16
	Sequence uint16 // V2: zero for unsolicited telemetry
	Words    []uint32
}

type Endian uint8

const (
	Little Endian = iota // Default matches existing profiles.
	Big
)

type Config struct {
	Version    Version
	Endian     Endian // Length, address, command, sequence, words and CRC code.
	Head, Tail [2]byte
	CRC        func([]byte) uint16
	// Legacy sizes are configured by command, not inferred from the terminator.
	LegacyWords map[uint16]int
}

type Codec struct {
	version    Version
	head, tail [2]byte
	crc        func([]byte) uint16
	legacy     map[uint16]int
	order      binary.ByteOrder
}

func New(c Config) (*Codec, error) {
	if (c.Version != Legacy && c.Version != LengthAndSequence) || c.Endian > Big || c.Head == c.Tail || c.CRC == nil {
		return nil, errors.New("invalid protocol configuration")
	}
	if c.Version == Legacy && len(c.LegacyWords) == 0 {
		return nil, errors.New("legacy command lengths are required")
	}
	legacy := make(map[uint16]int, len(c.LegacyWords))
	for k, n := range c.LegacyWords {
		if n < 0 || n > (MaxFrame-10)/4 {
			return nil, ErrSize
		}
		legacy[k] = n
	}
	var order binary.ByteOrder = binary.LittleEndian
	if c.Endian == Big {
		order = binary.BigEndian
	}
	return &Codec{version: c.Version, head: c.Head, tail: c.Tail, crc: c.CRC, legacy: legacy, order: order}, nil
}

// CRC16Modbus is one available profile, not an assertion about a real board.
func CRC16Modbus(data []byte) uint16 {
	crc := uint16(0xffff)
	for _, b := range data {
		crc ^= uint16(b)
		for i := 0; i < 8; i++ {
			if crc&1 != 0 {
				crc = crc>>1 ^ 0xa001
			} else {
				crc >>= 1
			}
		}
	}
	return crc
}

func (c *Codec) layout() (address, payload int) {
	if c.version == Legacy {
		return 2, 6
	}
	return 4, 10
}

// expected accepts only a recognized prefix and returns 0 for an incomplete header.
func (c *Codec) expected(p []byte) (int, error) {
	if len(p) < 2 {
		return 0, nil
	}
	if !bytes.Equal(p[:2], c.head[:]) {
		return 0, ErrFrame
	}
	if c.version == LengthAndSequence {
		if len(p) < 4 {
			return 0, nil
		}
		n := int(c.order.Uint16(p[2:4]))
		if n < 14 || n > MaxFrame || (n-14)%4 != 0 {
			return 0, ErrSize
		}
		return n, nil
	}
	if len(p) < 6 {
		return 0, nil
	}
	words, known := c.legacy[c.order.Uint16(p[4:6])]
	if !known {
		return 0, fmt.Errorf("%w: unknown legacy command", ErrFrame)
	}
	return 10 + 4*words, nil
}

// DecodeDatagram requires exactly one full frame. It never concatenates UDP packets.
func (c *Codec) DecodeDatagram(p []byte) (Frame, error) {
	n, err := c.expected(p)
	if err != nil {
		return Frame{}, err
	}
	if n == 0 || len(p) != n {
		return Frame{}, ErrSize
	}
	end := n - 4
	if !bytes.Equal(p[n-2:], c.tail[:]) || c.order.Uint16(p[end:end+2]) != c.crc(p[:end]) {
		return Frame{}, ErrFrame
	}
	a, d := c.layout()
	f := Frame{Address: c.order.Uint16(p[a : a+2]), Command: c.order.Uint16(p[a+2 : a+4])}
	if c.version == LengthAndSequence {
		f.Sequence = c.order.Uint16(p[8:10])
	}
	f.Words = make([]uint32, 0, (end-d)/4)
	for i := d; i < end; i += 4 {
		f.Words = append(f.Words, c.order.Uint32(p[i:i+4]))
	}
	return f, nil
}

func (c *Codec) Encode(f Frame) ([]byte, error) {
	a, d := c.layout()
	if len(f.Words) > (MaxFrame-d-4)/4 {
		return nil, ErrSize
	}
	if c.version == Legacy {
		words, known := c.legacy[f.Command]
		if !known || words != len(f.Words) || f.Sequence != 0 {
			return nil, ErrFrame
		}
	}
	n := d + 4 + 4*len(f.Words)
	p := make([]byte, n)
	copy(p, c.head[:])
	if c.version == LengthAndSequence {
		c.order.PutUint16(p[2:4], uint16(n))
		c.order.PutUint16(p[8:10], f.Sequence)
	}
	c.order.PutUint16(p[a:a+2], f.Address)
	c.order.PutUint16(p[a+2:a+4], f.Command)
	for j, w := range f.Words {
		c.order.PutUint32(p[d+j*4:d+j*4+4], w)
	}
	end := n - 4
	c.order.PutUint16(p[end:end+2], c.crc(p[:end]))
	copy(p[n-2:], c.tail[:])
	return p, nil
}
