package lab

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/Fahaxiki123/device-workbench/storage"
)

func bindingResponseError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, storage.ErrBindingMissing):
		previewError(w, http.StatusNotFound, "此表和终端尚未建立入库映射")
	case errors.Is(err, storage.ErrBindingRevision):
		previewError(w, http.StatusConflict, "当前映射版本已改变，请先重新载入")
	case errors.Is(err, storage.ErrBindingDefinition):
		previewError(w, http.StatusUnprocessableEntity, "检查表、终端、字段类型；不能覆盖已有入库字段")
	default:
		previewError(w, http.StatusServiceUnavailable, "无法确认映射状态，请重新载入后再操作")
	}
}

func (b *Bench) readDatasetBinding(w http.ResponseWriter, r *http.Request) {
	if !b.requireOperator(w, r, false) {
		return
	}
	codes := r.URL.Query()["device"]
	names := r.URL.Query()["dataset"]
	if len(codes) != 1 || len(names) != 1 {
		bindingResponseError(w, storage.ErrBindingDefinition)
		return
	}
	code, err := strconv.ParseUint(codes[0], 10, 16)
	if err != nil {
		bindingResponseError(w, storage.ErrBindingDefinition)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	binding, err := b.pg.ReadLabBinding(ctx, names[0], uint16(code))
	if err != nil {
		bindingResponseError(w, err)
		return
	}
	jsonReply(w, http.StatusOK, binding)
}

func (b *Bench) extendDatasetBinding(w http.ResponseWriter, r *http.Request) {
	var update storage.LabBindingExtension
	if !b.parseDatasetQuery(w, r, &update) {
		return
	}
	next, err := b.extendLabBinding(r.Context(), update)
	if err != nil {
		bindingResponseError(w, err)
		return
	}
	jsonReply(w, http.StatusOK, next)
}

func (b *Bench) extendLabBinding(ctx context.Context, in storage.LabBindingExtension) (storage.LabBinding, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	select {
	case <-b.closing:
		return storage.LabBinding{}, errors.New("closed bench")
	default:
	}
	if b.pg == nil || b.storageErr != nil {
		return storage.LabBinding{}, errors.New("healthy PostgreSQL lab required")
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	return b.pg.ExtendLabBinding(ctx, in)
}
