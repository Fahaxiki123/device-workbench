package lab

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"time"

	"github.com/Fahaxiki123/device-workbench/storage"
)

func (b *Bench) listWireTemplates(w http.ResponseWriter, r *http.Request) {
	if !b.requireOperator(w, r, false) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	rows, err := b.pg.WireTemplates(ctx)
	if err != nil {
		previewError(w, http.StatusServiceUnavailable, "暂时无法读取模板目录")
		return
	}
	jsonReply(w, http.StatusOK, rows)
}

func (b *Bench) saveWireTemplate(w http.ResponseWriter, r *http.Request) {
	if !b.requireOperator(w, r, true) {
		return
	}
	ct, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || ct != "application/json" {
		previewError(w, 415, "只接受 JSON 配置")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	defer r.Body.Close()
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	var draft wireDraft
	if dec.Decode(&draft) != nil || dec.Decode(new(any)) != io.EOF {
		previewError(w, 400, "模板配置无效或超过大小限制")
		return
	}
	c, p, err := draft.compile()
	bytes, ok := parseWireHex(draft.Hex)
	if err != nil || !ok {
		previewError(w, 422, "模板与合成报文必须先通过演练")
		return
	}
	frame, err := c.DecodeDatagram(bytes)
	if err != nil || frame.Address != draft.Address {
		previewError(w, 422, "合成报文的帧格式或设备地址不匹配")
		return
	}
	if _, err = p.Map(frame); err != nil {
		previewError(w, 422, "合成报文的命令或字段不匹配")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	b.mu.Lock()
	defer b.mu.Unlock()
	select {
	case <-b.closing:
		previewError(w, 503, "实验台已关闭")
		return
	default:
	}
	if b.storageErr != nil {
		previewError(w, 503, "试验数据库暂时不可写")
		return
	}
	item, err := b.pg.CreateWireTemplate(ctx, draft.WireTemplate)
	switch {
	case errors.Is(err, storage.ErrWireTemplate):
		previewError(w, 422, "无法将模板用于内置设备地址")
	case errors.Is(err, storage.ErrWireTemplateExists):
		previewError(w, 409, "此地址已有模板，或试验目录已满")
	case err != nil:
		previewError(w, 503, "未确认保存，请重新读取模板目录")
	default:
		jsonReply(w, 201, item)
	}
}
