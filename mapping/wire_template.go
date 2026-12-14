package mapping

import (
	"encoding/hex"
	"errors"

	"github.com/Fahaxiki123/device-workbench/protocol"
)

// WireTemplate describes a bounded synthetic telemetry format. It contains
// no raw frames, remote endpoints, or device-control configuration.
type WireTemplate struct {
	Layout  string  `json:"layout"`
	Order   string  `json:"order"`
	Head    string  `json:"head"`
	Tail    string  `json:"tail"`
	Address uint16  `json:"address"`
	Command *uint16 `json:"command"` // distinguish missing from command zero
	Words   int     `json:"words"`
	Fields  []Field `json:"fields"`
}

var errWireSetup = errors.New("invalid synthetic template")

func marker(hexValue string) ([2]byte, bool) {
	var m [2]byte
	if len(hexValue) != 4 {
		return m, false
	}
	n, err := hex.Decode(m[:], []byte(hexValue))
	return m, n == len(m) && err == nil
}

func (d WireTemplate) Compile(id string, revision uint64) (*protocol.Codec, Profile, error) {
	head, okHead := marker(d.Head)
	tail, okTail := marker(d.Tail)
	if !okHead || !okTail || d.Address == 0 || d.Command == nil {
		return nil, Profile{}, errWireSetup
	}
	var c protocol.Config
	c.Head, c.Tail, c.CRC = head, tail, protocol.CRC16Modbus
	switch d.Layout {
	case "legacy":
		c.Version = protocol.Legacy
		c.LegacyWords = map[uint16]int{*d.Command: d.Words}
	case "v2":
		c.Version = protocol.LengthAndSequence
	default:
		return nil, Profile{}, errWireSetup
	}
	switch d.Order {
	case "little":
		c.Endian = protocol.Little
	case "big":
		c.Endian = protocol.Big
	default:
		return nil, Profile{}, errWireSetup
	}
	p := Profile{ID: id, Revision: revision, Command: *d.Command, Words: d.Words, Fields: d.Fields}.Clone()
	if err := p.Check(); err != nil {
		return nil, Profile{}, errWireSetup
	}
	codec, err := protocol.New(c)
	if err != nil {
		return nil, Profile{}, errWireSetup
	}
	return codec, p, nil
}
