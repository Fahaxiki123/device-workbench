package lab

import (
	"encoding/hex"
	"encoding/json"
	"github.com/Fahaxiki123/device-workbench/mapping"
	"github.com/Fahaxiki123/device-workbench/protocol"
	"io"
	"net/http"
	"strings"
)

func benchProfiles() *mapping.Registry {
	r := mapping.NewRegistry()
	for _, id := range []string{"tcp_v2", "udp_legacy"} {
		p := mapping.Profile{ID: id, Revision: 1, Command: 7, Words: 1,
			Fields: []mapping.Field{{ID: "reading", Label: "模拟读数", Word: 0, Kind: mapping.U32}}}
		if err := r.Put(p, 0); err != nil {
			panic(err)
		}
	}
	return r
}
func routeInfo(route string) (string, protocol.Version, bool) {
	switch route {
	case "tcp-v2":
		return "tcp_v2", protocol.LengthAndSequence, true
	case "udp-legacy":
		return "udp_legacy", protocol.Legacy, true
	}
	return "", 0, false
}
func jsonReply(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}
func previewError(w http.ResponseWriter, status int, problem string) {
	jsonReply(w, status, map[string]string{"error": problem})
}

type draftPreview struct {
	Route string           `json:"route"`
	Hex   string           `json:"hex"`
	Draft *mapping.Profile `json:"draft,omitempty"`
}

func (b *Bench) mappingPreview(w http.ResponseWriter, r *http.Request) {
	// This endpoint is read-only even with draft input, so a preview cannot
	// affect active mapping, network listeners, counters, or persistence.
	if ct := strings.SplitN(r.Header.Get("Content-Type"), ";", 2)[0]; !strings.EqualFold(strings.TrimSpace(ct), "application/json") {
		previewError(w, 415, "仅接受 JSON 预览请求")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	defer r.Body.Close()
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	var q draftPreview
	if err := dec.Decode(&q); err != nil || dec.Decode(new(any)) != io.EOF {
		previewError(w, 400, "预览请求无效，或超过大小限制")
		return
	}
	id, version, ok := routeInfo(q.Route)
	if !ok {
		previewError(w, 400, "请选择受支持的模拟协议")
		return
	}
	if len(q.Hex) > 4*protocol.MaxFrame {
		previewError(w, 400, "报文太长")
		return
	}
	bytes, err := hex.DecodeString(strings.Join(strings.Fields(q.Hex), ""))
	if err != nil || len(bytes) > protocol.MaxFrame {
		previewError(w, 400, "十六进制报文无效")
		return
	}
	f, err := codec(version).DecodeDatagram(bytes)
	if err != nil {
		previewError(w, 422, "报文长度、校验或帧格式不符")
		return
	}
	p, ok := b.profiles.Get(id)
	if !ok {
		previewError(w, 404, "模拟模板不存在")
		return
	}
	if q.Draft != nil {
		p = *q.Draft
	}
	projection, err := p.Map(f)
	if err != nil {
		previewError(w, 422, "字段映射、字段数量或数据类型不符")
		return
	}
	jsonReply(w, 200, projection)
}

func (b *Bench) mappingExample(w http.ResponseWriter, r *http.Request) {
	route := r.URL.Query().Get("route")
	_, version, ok := routeInfo(route)
	if !ok {
		previewError(w, 400, "请选择受支持的模拟协议")
		return
	}
	device := uint16(101)
	if version == protocol.Legacy {
		device = 202
	}
	payload, err := codec(version).Encode(protocol.Frame{Address: device, Command: 7, Words: []uint32{25}})
	if err != nil {
		previewError(w, 500, "示例不可用")
		return
	}
	jsonReply(w, 200, map[string]string{"hex": strings.ToUpper(hex.EncodeToString(payload))})
}
