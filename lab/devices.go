package lab

import (
	"context"
	"github.com/Fahaxiki123/device-workbench/protocol"
	"io"
	"net"
	"time"
)

// SamplePair sends one invented measurement over each loopback transport.
func (b *Bench) SamplePair(ctx context.Context, v uint32) error {
	d := net.Dialer{Timeout: time.Second}
	tcp, err := d.DialContext(ctx, "tcp4", b.TCPAddress())
	if err != nil {
		return err
	}
	defer tcp.Close()
	udp, err := d.DialContext(ctx, "udp4", b.UDPAddress())
	if err != nil {
		return err
	}
	defer udp.Close()
	_ = tcp.SetWriteDeadline(time.Now().Add(time.Second))
	_ = udp.SetWriteDeadline(time.Now().Add(time.Second))
	a, err := codec(protocol.LengthAndSequence).Encode(protocol.Frame{Address: 101, Command: 7, Words: []uint32{v}})
	if err != nil {
		return err
	}
	for _, part := range [][]byte{a[:3], a[3:]} {
		n, err := tcp.Write(part)
		if err != nil {
			return err
		}
		if n != len(part) {
			return io.ErrShortWrite
		}
	}
	z, err := codec(protocol.Legacy).Encode(protocol.Frame{Address: 202, Command: 7, Words: []uint32{v + 60}})
	if err != nil {
		return err
	}
	n, err := udp.Write(z)
	if err != nil {
		return err
	}
	if n != len(z) {
		return io.ErrShortWrite
	}
	return nil
}
