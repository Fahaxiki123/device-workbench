package storage

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"strconv"
	"strings"
)

const LabSummaryLimit = 20000

var (
	ErrSummaryColumn = errors.New("dataset column must be numeric")
	ErrSummaryLimit  = errors.New("too many rows for one lab summary")
)

type LabMetric struct {
	Rows    int64    `json:"rows"`
	Samples int64    `json:"samples"`
	Mean    *float64 `json:"mean"`
	Minimum *float64 `json:"minimum"`
	Maximum *float64 `json:"maximum"`
}
type LabDeviceMetric struct {
	Device uint16 `json:"device"`
	LabMetric
}
type LabSummary struct {
	Column  LabColumn         `json:"column"`
	Total   LabMetric         `json:"total"`
	Devices []LabDeviceMetric `json:"devices"`
}

func labFinite(v sql.NullFloat64) (*float64, bool) {
	if !v.Valid {
		return nil, true
	}
	if math.IsNaN(v.Float64) || math.IsInf(v.Float64, 0) {
		return nil, false
	}
	return &v.Float64, true
}

// SummarizeDataset uses the same catalog revision, incoming-row fence and
// filter builder as pagination and CSV. SQL NULL is absent, not a sample.
// The query limits input before aggregation but rejects, not truncates, an
// oversized result. Grouping keys are device identifiers from stored rows.
func (l *LabDB) SummarizeDataset(ctx context.Context, q LabQuery, fence int64, revision int32, column string) (LabSummary, error) {
	return l.summarizeDataset(ctx, q, &fence, revision, column)
}

func (l *LabDB) summarizeDataset(ctx context.Context, q LabQuery, fence *int64, revision int32, column string) (LabSummary, error) {
	var out LabSummary
	if q.check() != nil || (fence != nil && (*fence < 0 || revision < 1)) || (fence == nil && revision != 0) {
		return out, ErrQueryFilter
	}
	if !labIdentifier.MatchString(column) {
		return out, ErrSummaryColumn
	}
	tx, err := l.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return out, err
	}
	defer tx.Rollback()
	if err = checkDatasetDevice(ctx, tx, q.Device); err != nil {
		return out, err
	}
	id, rev, d, err := scopedQueryDataset(ctx, tx, q.Dataset)
	if err != nil {
		return out, err
	}
	if fence != nil && rev != revision {
		return out, ErrDatasetRevision
	}
	for _, c := range d.Columns {
		if c.Key == column && c.Kind == "number" {
			out.Column = c
			break
		}
	}
	if out.Column.Key == "" {
		return out, ErrSummaryColumn
	}
	var end int64
	if fence != nil {
		end = *fence
	} else if err = tx.QueryRowContext(ctx, "SELECT COALESCE(max(dw_row_no),0) FROM "+labDatasetRelation(id)+" WHERE dw_site_id=$1", syntheticSite).Scan(&end); err != nil {
		return out, err
	}
	where, args, err := datasetFilters(q, end, d)
	if err != nil {
		return out, err
	}
	args = append(args, LabSummaryLimit+1)
	query := `WITH chosen AS MATERIALIZED (
		SELECT dw_device_id, field_` + out.Column.Key + ` AS metric FROM ` + labDatasetRelation(id) +
		" WHERE " + strings.Join(where, " AND ") + " LIMIT $" + strconv.Itoa(len(args)) + `
	)
	SELECT GROUPING(dw_device_id), COALESCE(dw_device_id::text,''), count(*), count(metric),
	       avg(metric), min(metric), max(metric)
	FROM chosen GROUP BY GROUPING SETS ((),(dw_device_id))
	ORDER BY GROUPING(dw_device_id) DESC, dw_device_id`
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	out.Devices = make([]LabDeviceMetric, 0, LabWireTemplateLimit+2)
	seenTotal := false
	for rows.Next() {
		var group int
		var did string
		var m LabMetric
		var mean, min, max sql.NullFloat64
		if err = rows.Scan(&group, &did, &m.Rows, &m.Samples, &mean, &min, &max); err != nil {
			return out, err
		}
		if m.Rows > LabSummaryLimit {
			return out, ErrSummaryLimit
		}
		var finite bool
		if m.Mean, finite = labFinite(mean); !finite {
			return out, ErrDatasetDefinition
		}
		if m.Minimum, finite = labFinite(min); !finite {
			return out, ErrDatasetDefinition
		}
		if m.Maximum, finite = labFinite(max); !finite {
			return out, ErrDatasetDefinition
		}
		if m.Samples > m.Rows || (m.Samples == 0) != (m.Mean == nil) {
			return out, ErrDatasetDefinition
		}
		if group == 1 {
			if seenTotal {
				return out, ErrDatasetDefinition
			}
			out.Total, seenTotal = m, true
		} else {
			dev := syntheticAddress(did)
			if !seenTotal || dev == 0 || len(out.Devices) >= LabWireTemplateLimit+2 {
				return out, ErrDatasetDefinition
			}
			out.Devices = append(out.Devices, LabDeviceMetric{Device: dev, LabMetric: m})
		}
	}
	if err = rows.Err(); err != nil {
		return out, err
	}
	if !seenTotal {
		return out, ErrDatasetDefinition
	}
	if err = rows.Close(); err != nil {
		return out, err
	}
	return out, tx.Commit()
}
