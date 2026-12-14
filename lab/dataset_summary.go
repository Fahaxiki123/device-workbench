package lab

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/Fahaxiki123/device-workbench/storage"
)

func (b *Bench) summarizeDataset(w http.ResponseWriter, r *http.Request) {
	if !b.requireOperator(w, r, true) {
		return
	}
	b.summarizeDatasetAs(w, r, datasetAccess{gate: b.operator})
}
func (b *Bench) summarizeDatasetAs(w http.ResponseWriter, r *http.Request, access datasetAccess) {

	var req struct {
		Snapshot string `json:"snapshot"`
		Column   string `json:"column"`
	}
	if !parseDatasetBody(w, r, &req) {
		return
	}
	stamp, ok := access.decode(req.Snapshot)
	if !ok || stamp.Before != 0 {
		previewError(w, http.StatusConflict, "统计凭据已失效，请重新查询")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	out, err := b.pg.DatasetReader(access.scope != nil).SummarizeDataset(ctx, stamp.Query, stamp.Fence, stamp.Revision, req.Column)
	switch {
	case errors.Is(err, storage.ErrSummaryColumn):
		previewError(w, http.StatusUnprocessableEntity, "请选择当前表中有效的数值字段")
	case errors.Is(err, storage.ErrSummaryLimit):
		previewError(w, http.StatusUnprocessableEntity, "统计范围超过 20,000 行，请缩小日期范围")
	case err != nil:
		datasetQueryFailure(w, err)
	default:
		jsonReply(w, http.StatusOK, out)
	}
}
