package lab

import (
	"context"
	"errors"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Fahaxiki123/device-workbench/protocol"
	"github.com/Fahaxiki123/device-workbench/storage"
)

const (
	wireTCPMaxSessions   = 4
	wireTCPFrameDeadline = 250 * time.Millisecond
	wireTCPReadTick      = 50 * time.Millisecond
	wireTCPIdleDeadline  = 3 * time.Second
)

type labWireTCP struct {
	lastAcceptedAt                       time.Time // guarded by Bench.mu, recorded only after commit
	nextSample                           time.Time
	instance                             string
	stop                                 chan struct{}
	address                              uint16
	listener                             net.Listener
	target                               *storage.WireIngest
	done                                 chan struct{}
	accepted, rejected, failed, unserved atomic.Uint64
}

// StartSyntheticTCP receives read-only laboratory observations on one explicit
// committed V2 template. This is not a real-device listener and never writes
// to the connection; no authentication by frame address is implied.
func (b *Bench) StartSyntheticTCP(ctx context.Context, address uint16) (string, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	select {
	case <-b.closing:
		return "", errors.New("lab is closed")
	default:
	}
	if b.pg == nil || b.operator == nil || b.storageErr != nil {
		return "", errors.New("one explicit synthetic TCP target requires healthy PostgreSQL operator mode")
	}
	if b.wireTCP != nil {
		return "", errWireOccupied
	}
	instance, err := eventID()
	if err != nil {
		return "", err
	}
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	setup, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	target, err := b.pg.PrepareWireTCP(setup, address)
	if err != nil {
		_ = l.Close()
		return "", err
	}
	entry := &labWireTCP{instance: instance, stop: make(chan struct{}), address: address, listener: l, target: target, done: make(chan struct{})}
	b.wireTCP = entry
	go b.acceptSyntheticTCP(entry)
	return l.Addr().String(), nil
}

func (b *Bench) acceptSyntheticTCP(entry *labWireTCP) {
	defer close(entry.done)
	var sessions sync.WaitGroup
	defer sessions.Wait()
	slots := make(chan struct{}, wireTCPMaxSessions)
	for {
		conn, err := entry.listener.Accept()
		if err != nil {
			return
		}
		select {
		case slots <- struct{}{}:
			sessions.Add(1)
			go func(c net.Conn) {
				defer sessions.Done()
				defer func() { <-slots }()
				defer c.Close()
				b.readSyntheticTCP(entry, c)
			}(conn)
		default:
			entry.unserved.Add(1)
			_ = conn.Close()
		}
	}
}

func (b *Bench) readSyntheticTCP(entry *labWireTCP, conn net.Conn) {
	stream, err := entry.target.NewStream(wireTCPFrameDeadline)
	if err != nil {
		entry.failed.Add(1)
		return
	}
	buf := make([]byte, protocol.MaxFrame)
	lastRead := time.Now()
	for {
		select {
		case <-b.closing:
			return
		case <-entry.stop:
			return
		default:
		}
		if err := conn.SetReadDeadline(time.Now().Add(wireTCPReadTick)); err != nil {
			return
		}
		n, err := conn.Read(buf)
		now := time.Now()
		if n > 0 {
			lastRead = now
		}
		entry.rejected.Add(stream.Step(now, buf[:n], func(appendEvent func(context.Context, storage.Event) error) {
			b.mu.Lock()
			defer b.mu.Unlock()
			if b.wireTCP != entry {
				return
			}
			select {
			case <-b.closing:
				return
			default:
			}
			receivedAt := now.UTC()
			id, err := eventID()
			if err == nil {
				ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
				err = appendEvent(ctx, storage.Event{ID: id, ReceivedAt: receivedAt})
				cancel()
			}
			switch {
			case errors.Is(err, storage.ErrWireFrame):
				entry.rejected.Add(1)
			case err != nil:
				entry.failed.Add(1)
			default:
				entry.accepted.Add(1)
				if receivedAt.After(entry.lastAcceptedAt) {
					entry.lastAcceptedAt = receivedAt
				}
			}
		}))
		if err != nil {
			var ne net.Error
			if !errors.As(err, &ne) || !ne.Timeout() {
				return
			}
		}
		if now.Sub(lastRead) >= wireTCPIdleDeadline {
			return
		}
	}
}
