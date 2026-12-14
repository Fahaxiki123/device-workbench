package lab

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/Fahaxiki123/device-workbench/storage"
)

func (b *Bench) readSiteGrid(w http.ResponseWriter, r *http.Request) {
	if !b.requireOperator(w, r, false) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	grid, sources, err := b.pg.SiteGrid(ctx)
	if err != nil {
		previewError(w, 503, "现场示意暂不可用，不显示推测位置")
		return
	}
	type device struct {
		Address uint16 `json:"device"`
		Label   string `json:"label"`
	}
	rows := make([]device, 0, len(sources))
	for _, s := range sources {
		rows = append(rows, device{s.Device, s.Label})
	}
	jsonReply(w, 200, struct {
		Grid    storage.LabSiteGrid `json:"grid"`
		Columns int                 `json:"columns"`
		Rows    int                 `json:"rows"`
		Devices []device            `json:"devices"`
	}{grid, storage.LabSiteColumns, storage.LabSiteRows, rows})
}

func (b *Bench) saveSiteGrid(w http.ResponseWriter, r *http.Request) {
	var next storage.LabSiteGrid
	if !b.parseDatasetQuery(w, r, &next) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.pg == nil || b.storageErr != nil || ctx.Err() != nil {
		previewError(w, 503, "实验库不可用，未能保存")
		return
	}
	select {
	case <-b.closing:
		previewError(w, 503, "本机正在关闭")
		return
	default:
	}
	out, err := b.pg.SaveSiteGrid(ctx, next)
	switch {
	case errors.Is(err, storage.ErrLabSiteGrid):
		previewError(w, 422, "只能配置已安装的模拟终端；位置须在网格内且不能重叠")
	case errors.Is(err, storage.ErrLabSiteRevision):
		previewError(w, 409, "示意图已有更新，请重新读取")
	case err != nil:
		previewError(w, 503, "未确认保存，请重新读取")
	default:
		jsonReply(w, 200, out)
	}
}
