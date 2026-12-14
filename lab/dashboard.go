package lab

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/Fahaxiki123/device-workbench/storage"
)

func (b *Bench) readDashboard(w http.ResponseWriter, r *http.Request) {
	if !b.requireOperator(w, r, false) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	at := time.Now().UTC()
	values, err := b.pg.DashboardValues(ctx, at)
	if err != nil {
		previewError(w, http.StatusServiceUnavailable, "看板无法读取，未显示替代数据")
		return
	}
	layout, err := b.pg.DashboardLayout(ctx, values)
	if err != nil {
		previewError(w, http.StatusServiceUnavailable, "未能确认看板排版，请刷新")
		return
	}
	jsonReply(w, http.StatusOK, struct {
		AsOf   time.Time                   `json:"asOf"`
		Values []storage.LabDashboardValue `json:"values"`
		Layout storage.LabDashboardLayout  `json:"layout"`
	}{at, values, layout})
}

func (b *Bench) saveDashboard(w http.ResponseWriter, r *http.Request) {
	var card storage.LabDashboardCard
	if !b.parseDatasetQuery(w, r, &card) {
		return
	}
	next, err := b.saveDashboardCard(r.Context(), card)
	switch {
	case errors.Is(err, storage.ErrDashboardDefinition), errors.Is(err, storage.ErrDatasetMissing):
		previewError(w, http.StatusUnprocessableEntity, "检查卡片标识、名称、数值字段及已安装的终端")
	case errors.Is(err, storage.ErrDashboardRevision):
		previewError(w, http.StatusConflict, "卡片已存在或版本已更新，请重新读取")
	case errors.Is(err, storage.ErrDashboardLimit):
		previewError(w, http.StatusConflict, "最多保存六张看板卡片，可以调整已有卡片")
	case err != nil:
		previewError(w, http.StatusServiceUnavailable, "不能确认保存结果，请重新读取看板")
	default:
		jsonReply(w, http.StatusOK, next)
	}
}

func (b *Bench) saveDashboardCard(ctx context.Context, card storage.LabDashboardCard) (storage.LabDashboardCard, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	select {
	case <-b.closing:
		return storage.LabDashboardCard{}, errors.New("closed bench")
	default:
	}
	if b.pg == nil || b.storageErr != nil {
		return storage.LabDashboardCard{}, errors.New("healthy PostgreSQL lab required")
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	return b.pg.SaveDashboardCard(ctx, card)
}

func (b *Bench) saveDashboardLayout(w http.ResponseWriter, r *http.Request) {
	var layout storage.LabDashboardLayout
	if !b.parseDatasetQuery(w, r, &layout) {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.pg == nil || b.storageErr != nil || r.Context().Err() != nil {
		previewError(w, http.StatusServiceUnavailable, "本机存储不可用，排版未保存")
		return
	}
	select {
	case <-b.closing:
		previewError(w, http.StatusServiceUnavailable, "本机正在关闭")
		return
	default:
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	saved, err := b.pg.SaveDashboardLayout(ctx, layout)
	switch {
	case errors.Is(err, storage.ErrDashboardRevision):
		previewError(w, http.StatusConflict, "看板版本或卡片有变化，请刷新后重排")
	case errors.Is(err, storage.ErrDashboardDefinition):
		previewError(w, http.StatusUnprocessableEntity, "排版卡片重复或宽度不合法")
	case err != nil:
		previewError(w, http.StatusServiceUnavailable, "排版保存未确认，请刷新核对")
	default:
		jsonReply(w, http.StatusOK, saved)
	}
}
