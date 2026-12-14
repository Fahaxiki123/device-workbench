package lab

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/Fahaxiki123/device-workbench/storage"
)

type trendSource struct {
	Snapshot string `json:"snapshot"`
	Column   string `json:"column"`
}

type comparedTrend struct {
	Dataset string           `json:"dataset"`
	Trend   storage.LabTrend `json:"trend"`
}

func (b *Bench) compareDatasetTrends(w http.ResponseWriter, r *http.Request) {
	var req struct {
		A trendSource `json:"a"`
		B trendSource `json:"b"`
	}
	if !b.parseDatasetQuery(w, r, &req) {
		return
	}
	a, aok := b.operator.decodeStamp(req.A.Snapshot)
	z, zok := b.operator.decodeStamp(req.B.Snapshot)
	if !aok || !zok || a.Before != 0 || z.Before != 0 {
		previewError(w, http.StatusConflict, "有数据源的快照已失效，请重新对照")
		return
	}
	if a.Query.Number != nil || z.Query.Number != nil || a.Query.Device == 0 || a.Query.Device != z.Query.Device ||
		!a.Query.From.Equal(z.Query.From) || !a.Query.To.Equal(z.Query.To) ||
		(a.Query.Dataset == z.Query.Dataset && (req.A.Column == req.B.Column || a.Fence != z.Fence || a.Revision != z.Revision)) {
		previewError(w, http.StatusUnprocessableEntity, "请选择同一终端、同一时间范围的两个不同且未加数值条件的数据源")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	// Each source retains its own captured fence and revision. We never join
	// rows or fill either trace from the other; this is not an atomic snapshot.
	out := struct {
		Device  uint16           `json:"device"`
		Sources [2]comparedTrend `json:"sources"`
	}{Device: a.Query.Device}
	for i, stamp := range [2]datasetStamp{a, z} {
		col := [2]trendSource{req.A, req.B}[i].Column
		trend, err := b.pg.DatasetReader(false).TrendDataset(ctx, stamp.Query, stamp.Fence, stamp.Revision, col)
		if err != nil {
			switch {
			case errors.Is(err, storage.ErrTrendWindow):
				previewError(w, http.StatusUnprocessableEntity, "对照需要明确的起止时间，最长七天")
			case errors.Is(err, storage.ErrSummaryColumn):
				previewError(w, http.StatusUnprocessableEntity, "请选择当前表的有效数值字段")
			case errors.Is(err, storage.ErrSummaryLimit):
				previewError(w, http.StatusUnprocessableEntity, "至少一个数据源超过 20,000 行，请缩小时间范围")
			default:
				datasetQueryFailure(w, err)
			}
			return
		}
		out.Sources[i] = comparedTrend{Dataset: stamp.Query.Dataset, Trend: trend}
	}
	jsonReply(w, http.StatusOK, out)
}
