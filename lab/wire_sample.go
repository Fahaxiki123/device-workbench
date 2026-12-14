package lab

import (
	"context"
	"errors"
	"net"
	"net/http"
	"strconv"
	"time"

	"github.com/Fahaxiki123/device-workbench/storage"
)

const sampleInterval = 500 * time.Millisecond

var (
	errSampleInactive = errors.New("synthetic listener is not current")
	errSampleRate     = errors.New("wait before submitting another sample")
	errSampleContents = errors.New("sample does not match active template")
)

func (b *Bench) sendWireSample(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Address  uint16 `json:"address"`
		Instance string `json:"instance"`
		Hex      string `json:"hex"`
	}
	if !b.parseDatasetQuery(w, r, &req) {
		return
	}
	packet, ok := parseWireHex(req.Hex)
	if !ok || req.Address == 0 || len(req.Instance) != 36 {
		previewError(w, 422, "请明确选择正在采集的终端，并粘贴一帧合成十六进制上报")
		return
	}
	err := b.pushWireSample(r.Context(), req.Address, req.Instance, packet)
	switch {
	case errors.Is(err, errSampleInactive):
		previewError(w, 409, "采集实例已变化，请先刷新")
	case errors.Is(err, errSampleContents):
		previewError(w, 422, "报文不是该终端模板的一帧有效上报")
	case errors.Is(err, errSampleRate):
		previewError(w, 429, "手动发送间隔至少半秒")
	case err != nil:
		previewError(w, 503, "未能确认报文送出；请查看查询结果，不要立即重试")
	default:
		jsonReply(w, 202, map[string]string{"state": "sent", "persistence": "unconfirmed"})
	}
}

// The only destination is a current, process-owned IPv4 loopback listener;
// the client never supplies an address to dial. Hold the registry lock through
// the bounded write so stop/start cannot replace that listener during send.
// No command, response, automatic retry or persistence claim is made.
func (b *Bench) pushWireSample(ctx context.Context, address uint16, instance string, packet []byte) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	select {
	case <-b.closing:
		return errSampleInactive
	default:
	}
	var ip net.IP
	var port int
	var network string
	var target *storage.WireIngest
	var next *time.Time
	switch {
	case b.wireTCP != nil && b.wireTCP.address == address && b.wireTCP.instance == instance:
		e := b.wireTCP
		addr, ok := e.listener.Addr().(*net.TCPAddr)
		if !ok || addr == nil {
			return errSampleInactive
		}
		ip, port, network, target, next = addr.IP, addr.Port, "tcp4", e.target, &e.nextSample
	case b.wireUDP != nil && b.wireUDP.address == address && b.wireUDP.instance == instance:
		e := b.wireUDP
		addr, ok := e.conn.LocalAddr().(*net.UDPAddr)
		if !ok || addr == nil {
			return errSampleInactive
		}
		ip, port, network, target, next = addr.IP, addr.Port, "udp4", e.target, &e.nextSample
	default:
		return errSampleInactive
	}
	if !ip.Equal(net.IPv4(127, 0, 0, 1)) || port < 1 || port > 65535 || target == nil {
		return errSampleInactive
	}
	if !target.AcceptsSample(packet) {
		return errSampleContents
	}
	now := time.Now()
	if now.Before(*next) {
		return errSampleRate
	}
	*next = now.Add(sampleInterval)
	bounded, cancel := context.WithTimeout(ctx, 250*time.Millisecond)
	defer cancel()
	dialer := net.Dialer{}
	conn, err := dialer.DialContext(bounded, network, net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		return err
	}
	defer conn.Close()
	deadline, _ := bounded.Deadline()
	if err = conn.SetWriteDeadline(deadline); err != nil {
		return err
	}
	if n, err := conn.Write(packet); err != nil || n != len(packet) {
		return errors.New("synthetic write not confirmed")
	}
	return nil
}
