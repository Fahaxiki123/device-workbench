package lab

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/Fahaxiki123/device-workbench/storage"
)

func (b *Bench) changeDatasetColumn(w http.ResponseWriter, r *http.Request) {
	var change storage.LabColumnChange
	if !b.parseDatasetQuery(w, r, &change) {
		return
	}
	updated, err := b.saveDatasetColumn(r.Context(), change)
	switch {
	case errors.Is(err, storage.ErrDatasetDefinition):
		previewError(w, http.StatusUnprocessableEntity, "检查字段标识、名称、类型及数量；不支持更换已有字段的类型")
	case errors.Is(err, storage.ErrDatasetRevision):
		previewError(w, http.StatusConflict, "字段版本已变化，请重新读取数据表再操作")
	case errors.Is(err, storage.ErrDatasetMissing):
		previewError(w, http.StatusNotFound, "目标表不存在")
	case err != nil:
		previewError(w, http.StatusServiceUnavailable, "无法确认修改结果，请先重新读取数据表，不要重复提交")
	default:
		jsonReply(w, http.StatusOK, updated)
	}
}

func (b *Bench) saveDatasetColumn(ctx context.Context, c storage.LabColumnChange) (storage.LabDataset, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	select {
	case <-b.closing:
		return storage.LabDataset{}, errors.New("closed bench")
	default:
	}
	if b.pg == nil || b.storageErr != nil {
		return storage.LabDataset{}, errors.New("healthy PostgreSQL lab required")
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	return b.pg.ChangeLabColumn(ctx, c)
}
