package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

const LabTrendLimit = 48

var ErrTrendWindow = errors.New("trend requires explicit endpoints at most seven days apart")

type LabTrendPoint struct {
	From    time.Time `json:"from"`
	To      time.Time `json:"to"`
	Rows    int64     `json:"rows"`
	Samples int64     `json:"samples"`
	Mean    *float64  `json:"mean"`
}
type LabTrend struct {
	Column      LabColumn       `json:"column"`
	StepMinutes int             `json:"stepMinutes"`
	Points      []LabTrendPoint `json:"points"`
}

// TrendDataset uses the pinned dataset revision, site, device and ordinal
// fence of the query. Bins are aligned to the requested start instant; the
// final bin can be shorter. A bin with no observed numeric value stays null.
func (l *LabDB) TrendDataset(ctx context.Context, q LabQuery, fence int64, revision int32, column string) (LabTrend, error) {
	var out LabTrend
	if q.check() != nil || fence < 0 || revision < 1 {
		return out, ErrQueryFilter
	}
	if !labIdentifier.MatchString(column) {
		return out, ErrSummaryColumn
	}
	q.From, q.To = q.From.UTC(), q.To.UTC()
	span := q.To.Sub(q.From)
	if q.From.IsZero() || q.To.IsZero() || span <= 0 || span > 7*24*time.Hour || q.From.Nanosecond()%1000 != 0 || q.To.Nanosecond()%1000 != 0 {
		return out, ErrTrendWindow
	}
	var step time.Duration
	for _, minutes := range []int{1, 5, 15, 60, 360} {
		step = time.Duration(minutes) * time.Minute
		if span <= LabTrendLimit*step {
			out.StepMinutes = minutes
			break
		}
	}
	if out.StepMinutes == 0 {
		return out, ErrTrendWindow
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
	if rev != revision {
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
	for at := q.From; at.Before(q.To); at = at.Add(step) {
		end := at.Add(step)
		if end.After(q.To) {
			end = q.To
		}
		out.Points = append(out.Points, LabTrendPoint{From: at, To: end})
	}
	where, args, err := datasetFilters(q, fence, d)
	if err != nil {
		return out, err
	}
	args = append(args, LabSummaryLimit+1, out.StepMinutes, q.From)
	query := fmt.Sprintf(`WITH chosen AS MATERIALIZED (
  SELECT dw_received_at, field_%s AS value FROM %s WHERE %s LIMIT $%d
 ), binned AS (
  SELECT date_bin(make_interval(mins=>$%d::integer), dw_received_at, $%d::timestamptz) AS bucket,value FROM chosen
 )
 SELECT bucket,count(*),count(value),avg(value) FROM binned GROUP BY bucket ORDER BY bucket`,
		out.Column.Key, labDatasetRelation(id), strings.Join(where, " AND "), len(args)-2, len(args)-1, len(args))
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	var selected int64
	for rows.Next() {
		var at time.Time
		var count, samples int64
		var mean sql.NullFloat64
		if err = rows.Scan(&at, &count, &samples, &mean); err != nil {
			return out, err
		}
		selected += count
		if selected > LabSummaryLimit {
			return out, ErrSummaryLimit
		}
		elapsed := at.Sub(q.From)
		index := int(elapsed / step)
		avg, finite := labFinite(mean)
		if elapsed < 0 || elapsed%step != 0 || index >= len(out.Points) || out.Points[index].Rows != 0 ||
			count <= 0 || samples < 0 || samples > count || !finite || (avg == nil) != (samples == 0) {
			return out, ErrDatasetDefinition
		}
		out.Points[index].Rows, out.Points[index].Samples, out.Points[index].Mean = count, samples, avg
	}
	if err = rows.Err(); err != nil {
		return out, err
	}
	if err = rows.Close(); err != nil {
		return out, err
	}
	return out, tx.Commit()
}
