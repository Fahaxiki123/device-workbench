package lab

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/Fahaxiki123/device-workbench/storage"
)

func (b *Bench) readGeoMap(w http.ResponseWriter, r *http.Request) {
	if !b.requireOperator(w, r, false) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	sites, sources, err := b.pg.GeoMap(ctx)
	if err != nil {
		previewError(w, 503, "离线经纬度配置暂不可用，不显示推测位置")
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
		Map     storage.LabGeoMap `json:"map"`
		Bounds  [4]int            `json:"bounds"`
		Devices []device          `json:"devices"`
	}{sites, [4]int{storage.LabGeoWest, storage.LabGeoSouth, storage.LabGeoEast, storage.LabGeoNorth}, rows})
}

func (b *Bench) saveGeoMap(w http.ResponseWriter, r *http.Request) {
	var next storage.LabGeoMap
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
	out, err := b.pg.SaveGeoMap(ctx, next)
	switch {
	case errors.Is(err, storage.ErrLabGeoMap):
		previewError(w, 422, "只能配置已安装的模拟终端；每台一个点，且必须在合成底图范围内")
	case errors.Is(err, storage.ErrLabGeoRevision):
		previewError(w, 409, "经纬度配置已有更新，请重新读取")
	case err != nil:
		previewError(w, 503, "未确认保存，请重新读取")
	default:
		jsonReply(w, 200, out)
	}
}
