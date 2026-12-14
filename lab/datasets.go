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

func (b *Bench) listBindingSources(w http.ResponseWriter, r *http.Request) {
	if !b.requireOperator(w, r, false) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	sources, err := b.pg.BindingSources(ctx)
	if err != nil {
		previewError(w, 503, "暂时无法读取已安装终端")
		return
	}
	jsonReply(w, 200, sources)
}

func (b *Bench) listDatasets(w http.ResponseWriter, r *http.Request) {
	if !b.requireOperator(w, r, false) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	rows, err := b.pg.Datasets(ctx)
	if err != nil {
		previewError(w, http.StatusServiceUnavailable, "暂时无法读取数据表")
		return
	}
	jsonReply(w, http.StatusOK, rows)
}

func (b *Bench) createDataset(w http.ResponseWriter, r *http.Request) {
	if !b.requireOperator(w, r, true) {
		return
	}
	ct, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || ct != "application/json" {
		previewError(w, http.StatusUnsupportedMediaType, "只接受 JSON 配置")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	defer r.Body.Close()
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	var def storage.LabDataset
	if err = dec.Decode(&def); err != nil || dec.Decode(new(any)) != io.EOF {
		previewError(w, http.StatusBadRequest, "数据表配置无效或超长")
		return
	}
	err = b.createLabDataset(r.Context(), def)
	switch {
	case errors.Is(err, storage.ErrDatasetDefinition):
		previewError(w, http.StatusUnprocessableEntity, "检查表标识、字段类型或重复字段")
	case errors.Is(err, storage.ErrDatasetExists):
		previewError(w, http.StatusConflict, "已有同标识的数据表")
	case errors.Is(err, storage.ErrDatasetLimit):
		previewError(w, http.StatusConflict, "本机实验数据表数量已达上限")
	case err != nil:
		previewError(w, http.StatusServiceUnavailable, "未确认创建结果，请重新读取数据表")
	default:
		def.Revision = 1
		jsonReply(w, http.StatusCreated, def)
	}
}

func (b *Bench) createLabDataset(ctx context.Context, d storage.LabDataset) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	select {
	case <-b.closing:
		return errors.New("closed bench")
	default:
	}
	if b.pg == nil || b.storageErr != nil {
		return errors.New("healthy PostgreSQL lab required")
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	return b.pg.CreateDataset(ctx, d)
}

func (b *Bench) saveDatasetBinding(w http.ResponseWriter, r *http.Request) {
	if !b.requireOperator(w, r, true) {
		return
	}
	ct, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || ct != "application/json" {
		previewError(w, http.StatusUnsupportedMediaType, "只接受 JSON 配置")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 8<<10)
	defer r.Body.Close()
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	var binding storage.LabBinding
	if err = dec.Decode(&binding); err != nil || dec.Decode(new(any)) != io.EOF {
		previewError(w, http.StatusBadRequest, "映射配置无效或超长")
		return
	}
	err = b.bindLabDataset(r.Context(), binding)
	switch {
	case errors.Is(err, storage.ErrBindingDefinition):
		previewError(w, http.StatusUnprocessableEntity, "检查终端、目标表与源字段类型")
	case errors.Is(err, storage.ErrBindingExists):
		previewError(w, http.StatusConflict, "该终端已有此表的入库映射")
	case err != nil:
		previewError(w, http.StatusServiceUnavailable, "未确认映射结果，请核对后再操作")
	default:
		binding.Revision = 1
		jsonReply(w, http.StatusCreated, binding)
	}
}

func (b *Bench) bindLabDataset(ctx context.Context, d storage.LabBinding) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	select {
	case <-b.closing:
		return errors.New("closed bench")
	default:
	}
	if b.pg == nil || b.storageErr != nil {
		return errors.New("healthy PostgreSQL lab required")
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	return b.pg.SaveBinding(ctx, d)
}
