package lab

import (
	"encoding/hex"
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"strings"

	"github.com/Fahaxiki123/device-workbench/mapping"
	"github.com/Fahaxiki123/device-workbench/protocol"
)

type wireDraft struct {
	mapping.WireTemplate
	Hex string `json:"hex"`
}

func (d wireDraft) compile() (*protocol.Codec, mapping.Profile, error) {
	return d.Compile("wire_preview", 1)
}

func (b *Bench) wirePreview(w http.ResponseWriter, r *http.Request) {
	// Explicit local authority, no CORS and no device/file/database effects.
	origin := r.Header.Values("Origin")
	if r.Host != b.http.Addr().String() || len(origin) != 1 || origin[0] != b.URL() {
		previewError(w, 403, "请从本机仿真页面打开")
		return
	}
	ct, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || ct != "application/json" {
		previewError(w, 415, "仅接受 JSON 预览请求")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	defer r.Body.Close()
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	var d wireDraft
	if dec.Decode(&d) != nil || dec.Decode(new(any)) != io.EOF || len(d.Hex) > 4*protocol.MaxFrame {
		previewError(w, 400, "预览请求无效，或超过大小限制")
		return
	}
	codec, p, err := d.compile()
	if err != nil {
		previewError(w, 422, "模板无效：请检查帧头、帧尾、设备地址、命令字和字段设置")
		return
	}
	data, validHex := parseWireHex(d.Hex)
	if !validHex {
		previewError(w, 400, "十六进制报文无效")
		return
	}
	f, err := codec.DecodeDatagram(data)
	if err != nil {
		previewError(w, 422, "帧长度、帧头帧尾、字节序或 CRC 不符")
		return
	}
	if f.Address != d.Address {
		previewError(w, 422, "帧地址与模板不符")
		return
	}
	projection, err := p.Map(f)
	if err != nil {
		previewError(w, 422, "命令字、遥测序号、字数或数据类型不符")
		return
	}
	jsonReply(w, 200, struct {
		Mode    string `json:"mode"`
		Address uint16 `json:"address"`
		mapping.Projection
	}{"preview-only", f.Address, projection})
}

func parseWireHex(input string) ([]byte, bool) {
	if len(input) > 4*protocol.MaxFrame {
		return nil, false
	}
	data, err := hex.DecodeString(strings.Join(strings.Fields(input), ""))
	return data, err == nil && len(data) <= protocol.MaxFrame
}
