package lab

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/Fahaxiki123/device-workbench/storage"
)

func (b *Bench) eventPairs(w http.ResponseWriter, r *http.Request) {
	var req storage.LabEventJoin
	if !b.parseDatasetQuery(w, r, &req) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	out, err := b.pg.EventPairs(ctx, req)
	switch {
	case errors.Is(err, storage.ErrEventJoinLimit):
		previewError(w, 422, "任一表超过 500 条，请缩短关联时段")
	case errors.Is(err, storage.ErrQueryFilter):
		previewError(w, 422, "请选择两张不同表、同一台终端和不超过 24 小时的起止时间")
	case errors.Is(err, storage.ErrSummaryColumn):
		previewError(w, 422, "请选择两张表中各自存在的数值字段")
	case err != nil:
		datasetQueryFailure(w, err)
	default:
		jsonReply(w, 200, out)
	}
}
