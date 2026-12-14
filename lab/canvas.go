package lab

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/Fahaxiki123/device-workbench/storage"
)

func (b *Bench) readCanvas(w http.ResponseWriter, r *http.Request) {
	if !b.requireOperator(w, r, false) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	layout, err := b.pg.DashboardCanvas(ctx)
	if err != nil {
		previewError(w, 503, "无法读取已保存画布")
		return
	}
	at := time.Now().UTC()
	data, err := b.pg.DashboardValues(ctx, at)
	if err != nil {
		previewError(w, 503, "无法读取画布数据，未显示替代数据")
		return
	}
	type tileReading struct {
		Key   string                     `json:"key"`
		State string                     `json:"state"`
		Value *storage.LabDashboardValue `json:"reading,omitempty"`
	}
	readings := make([]tileReading, 0, len(layout.Tiles))
	cards := make([]storage.LabDashboardCard, 0, len(data))
	indexed := make(map[string]storage.LabDashboardValue, len(data))
	for _, v := range data {
		cards = append(cards, v.Card)
		indexed[v.Card.Key] = v
	}
	for _, tile := range layout.Tiles {
		v, ok := indexed[tile.Key]
		if !ok || v.Card.Revision != tile.CardRevision {
			readings = append(readings, tileReading{Key: tile.Key, State: "source_changed"})
			continue
		}
		readings = append(readings, tileReading{tile.Key, v.State, &v})
	}
	jsonReply(w, 200, struct {
		Width    int                        `json:"width"`
		Height   int                        `json:"height"`
		AsOf     time.Time                  `json:"asOf"`
		Layout   storage.LabCanvas          `json:"layout"`
		Cards    []storage.LabDashboardCard `json:"cards"`
		Readings []tileReading              `json:"readings"`
	}{storage.LabCanvasWidth, storage.LabCanvasHeight, at, layout, cards, readings})
}

func (b *Bench) saveCanvas(w http.ResponseWriter, r *http.Request) {
	var next storage.LabCanvas
	if !b.parseDatasetQuery(w, r, &next) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.pg == nil || b.storageErr != nil || ctx.Err() != nil {
		previewError(w, 503, "实验库不可用，画布未确认保存")
		return
	}
	select {
	case <-b.closing:
		previewError(w, 503, "本机正在关闭")
		return
	default:
	}
	saved, err := b.pg.SaveDashboardCanvas(ctx, next)
	switch {
	case errors.Is(err, storage.ErrLabCanvasDefinition):
		previewError(w, 422, "画布卡片必须在范围内且不能重复或重叠")
	case errors.Is(err, storage.ErrLabCanvasRevision):
		previewError(w, 409, "画布或卡片来源已变化，请重新读取并明确确认")
	case err != nil:
		previewError(w, 503, "未确认保存，请重新读取画布")
	default:
		jsonReply(w, 200, saved)
	}
}
