package lab

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/Fahaxiki123/device-workbench/storage"
)

func (b *Bench) trendDataset(w http.ResponseWriter, r *http.Request) {
	if !b.requireOperator(w, r, true) {
		return
	}
	b.trendDatasetAs(w, r, datasetAccess{gate: b.operator})
}
func (b *Bench) trendDatasetAs(w http.ResponseWriter, r *http.Request, access datasetAccess) {

	var req struct {
		Snapshot string `json:"snapshot"`
		Column   string `json:"column"`
	}
	if !parseDatasetBody(w, r, &req) {
		return
	}
	stamp, ok := access.decode(req.Snapshot)
	if !ok || stamp.Before != 0 {
		previewError(w, http.StatusConflict, "趋势查询快照已失效，请重新查询")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	out, err := b.pg.DatasetReader(access.scope != nil).TrendDataset(ctx, stamp.Query, stamp.Fence, stamp.Revision, req.Column)
	switch {
	case errors.Is(err, storage.ErrTrendWindow):
		previewError(w, http.StatusUnprocessableEntity, "趋势需要有起止时间，且不超过七天；请调整筛选后重新查询")
	case errors.Is(err, storage.ErrSummaryColumn):
		previewError(w, http.StatusUnprocessableEntity, "请选择当前表中有效的数值字段")
	case errors.Is(err, storage.ErrSummaryLimit):
		previewError(w, http.StatusUnprocessableEntity, "趋势覆盖超过 20,000 行，请缩小时间范围")
	case err != nil:
		datasetQueryFailure(w, err)
	default:
		jsonReply(w, http.StatusOK, out)
	}
}
