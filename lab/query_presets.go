package lab

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/Fahaxiki123/device-workbench/storage"
)

func (b *Bench) readQueryPresets(w http.ResponseWriter, r *http.Request) {
	if !b.requireOperator(w, r, false) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	out, err := b.pg.QueryPresets(ctx)
	if err != nil {
		previewError(w, 503, "无法读取查询预设")
		return
	}
	jsonReply(w, 200, out)
}

func (b *Bench) saveQueryPreset(w http.ResponseWriter, r *http.Request) {
	var next storage.LabQueryPreset
	if !b.parseDatasetQuery(w, r, &next) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.pg == nil || b.storageErr != nil || ctx.Err() != nil {
		previewError(w, 503, "实验库不可用，未确认保存")
		return
	}
	select {
	case <-b.closing:
		previewError(w, 503, "本机正在关闭")
		return
	default:
	}
	out, err := b.pg.SaveQueryPreset(ctx, next)
	switch {
	case errors.Is(err, storage.ErrLabQueryPreset), errors.Is(err, storage.ErrQueryFilter):
		previewError(w, 422, "检查预设名称、已安装终端、数字字段和相对时段")
	case errors.Is(err, storage.ErrLabQueryPresetLimit):
		previewError(w, 422, "已达到 12 个预设，可更新已保存的预设")
	case errors.Is(err, storage.ErrLabQueryPresetRevision):
		previewError(w, 409, "已存在同名标识，或预设有更新；请重新读取")
	case err != nil:
		datasetQueryFailure(w, err)
	default:
		jsonReply(w, 200, out)
	}
}
