package lab

import (
	"context"
	"errors"
	"net"
	"net/http"
	"sync/atomic"
	"time"

	"github.com/Fahaxiki123/device-workbench/protocol"
	"github.com/Fahaxiki123/device-workbench/storage"
)

var errWireOccupied = errors.New("an explicit synthetic listener is already active")

type labWireUDP struct {
	lastAcceptedAt             time.Time // guarded by Bench.mu, recorded only after commit
	nextSample                 time.Time
	instance                   string
	address                    uint16
	conn                       *net.UDPConn
	target                     *storage.WireIngest
	done                       chan struct{}
	accepted, rejected, failed atomic.Uint64
}

// StartSyntheticUDP is a deliberate local trial opt-in, available only with
// PostgreSQL and the authenticated operator preview. No external bind, ACKs,
// outbound packets or production configuration are supported.
func (b *Bench) StartSyntheticUDP(ctx context.Context, address uint16) (string, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	select {
	case <-b.closing:
		return "", errors.New("lab is closed")
	default:
	}
	if b.pg == nil || b.operator == nil || b.storageErr != nil {
		return "", errors.New("one explicit synthetic UDP target requires healthy PostgreSQL operator mode")
	}
	if b.wireUDP != nil {
		return "", errWireOccupied
	}
	instance, err := eventID()
	if err != nil {
		return "", err
	}
	c, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		return "", err
	}
	setup, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	target, err := b.pg.PrepareWireUDP(setup, address)
	if err != nil {
		c.Close()
		return "", err
	}
	entry := &labWireUDP{instance: instance, address: address, conn: c, target: target, done: make(chan struct{})}
	b.wireUDP = entry
	go b.readSyntheticUDP(entry)
	return c.LocalAddr().String(), nil
}

func (b *Bench) readSyntheticUDP(entry *labWireUDP) {
	defer close(entry.done)
	buf := make([]byte, protocol.MaxFrame+1)
	for {
		n, _, err := entry.conn.ReadFromUDP(buf)
		if err != nil {
			return
		}
		select {
		case <-b.closing:
			return
		default:
		}
		receivedAt := time.Now().UTC()
		func() {
			b.mu.Lock()
			defer b.mu.Unlock()
			if b.wireUDP != entry {
				return
			}
			select {
			case <-b.closing:
				return
			default:
			}
			id, err := eventID()
			if err == nil {
				ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
				err = entry.target.AppendDatagram(ctx, buf[:n], storage.Event{ID: id, ReceivedAt: receivedAt})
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
		}()
	}
}

func (b *Bench) wireIngressStatus(w http.ResponseWriter, r *http.Request) {
	if !b.requireOperator(w, r, false) {
		return
	}
	b.mu.RLock()
	entry, tcp := b.wireUDP, b.wireTCP
	b.mu.RUnlock()
	transport := r.URL.Query().Get("transport")
	if transport != "" && transport != "tcp" && transport != "udp" {
		jsonReply(w, 422, map[string]any{"error": "unknown synthetic transport"})
		return
	}
	if transport == "tcp" || transport == "" && entry == nil && tcp != nil {
		if tcp == nil {
			jsonReply(w, 200, map[string]any{"active": false})
			return
		}
		jsonReply(w, 200, map[string]any{
			"active": true, "instance": tcp.instance, "layout": "v2", "transport": "tcp", "address": tcp.address, "revision": 1,
			"endpoint": tcp.listener.Addr().String(), "persisted": tcp.accepted.Load(),
			"rejected": tcp.rejected.Load(), "failed": tcp.failed.Load(), "unserved_sessions": tcp.unserved.Load(),
		})
		return
	}
	if entry == nil {
		jsonReply(w, 200, map[string]any{"active": false})
		return
	}
	jsonReply(w, 200, map[string]any{
		"active": true, "instance": entry.instance, "layout": "legacy", "transport": "udp", "address": entry.address, "revision": 1,
		"endpoint": entry.conn.LocalAddr().String(), "persisted": entry.accepted.Load(),
		"rejected": entry.rejected.Load(), "failed": entry.failed.Load(),
	})
}

// Start chooses transport from the already committed definition. The request
// never supplies a host, port, command, transport override or external URL.
func (b *Bench) startWireIngress(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Address uint16 `json:"address"`
	}
	if !b.parseDatasetQuery(w, r, &req) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	templates, err := b.pg.WireTemplates(ctx)
	if err != nil {
		previewError(w, 503, "暂时无法读取已保存模板")
		return
	}
	for _, item := range templates {
		if item.Address != req.Address {
			continue
		}
		var endpoint, transport string
		switch item.Layout {
		case "v2":
			transport = "tcp"
			endpoint, err = b.StartSyntheticTCP(ctx, item.Address)
		case "legacy":
			transport = "udp"
			endpoint, err = b.StartSyntheticUDP(ctx, item.Address)
		default:
			previewError(w, 422, "模板协议不支持本机仿真")
			return
		}
		switch {
		case errors.Is(err, errWireOccupied):
			previewError(w, 409, "该协议已有采集，请刷新状态后按需停止")
		case err != nil:
			previewError(w, 503, "启动未确认，请刷新状态")
		default:
			jsonReply(w, 201, map[string]any{"address": item.Address, "transport": transport, "endpoint": endpoint})
		}
		return
	}
	previewError(w, 422, "请先验证并保存该地址的合成模板")
}

// Stop compares an identity issued for the exact listener lifetime. A stale
// tab cannot stop a replacement listener using the same template address.
func (b *Bench) stopWireIngress(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Address  uint16 `json:"address"`
		Instance string `json:"instance"`
	}
	if !b.parseDatasetQuery(w, r, &req) {
		return
	}
	if req.Address == 0 || len(req.Instance) != 36 {
		previewError(w, 422, "请选择当前正在采集的终端")
		return
	}
	b.mu.Lock()
	select {
	case <-b.closing:
		b.mu.Unlock()
		previewError(w, 503, "实验台已关闭")
		return
	default:
	}
	var done <-chan struct{}
	switch {
	case b.wireTCP != nil && b.wireTCP.address == req.Address && b.wireTCP.instance == req.Instance:
		entry := b.wireTCP
		b.wireTCP = nil
		close(entry.stop)
		_ = entry.listener.Close()
		done = entry.done
	case b.wireUDP != nil && b.wireUDP.address == req.Address && b.wireUDP.instance == req.Instance:
		entry := b.wireUDP
		b.wireUDP = nil
		_ = entry.conn.Close()
		done = entry.done
	}
	b.mu.Unlock()
	if done == nil {
		previewError(w, 409, "采集状态已改变，请重新读取")
		return
	}
	select {
	case <-done:
		jsonReply(w, 200, map[string]any{"active": false})
	case <-r.Context().Done():
	}
}
