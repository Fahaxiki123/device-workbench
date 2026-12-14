package storage

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"time"
)

const LabEventJoinLimit = 500

var ErrEventJoinLimit = errors.New("too many input rows for event join")

type LabEventSource struct {
	Dataset string `json:"dataset"`
	Column  string `json:"column"`
}
type LabEventJoin struct {
	Device uint16         `json:"device"`
	From   time.Time      `json:"from"`
	To     time.Time      `json:"to"`
	Left   LabEventSource `json:"left"`
	Right  LabEventSource `json:"right"`
}
type LabJoinedEvent struct {
	At    time.Time `json:"at"`
	Left  *float64  `json:"left"`
	Right *float64  `json:"right"`
}
type LabEventPairs struct {
	Device    uint16           `json:"device"`
	LeftRows  int              `json:"leftRows"`
	RightRows int              `json:"rightRows"`
	Pairs     []LabJoinedEvent `json:"pairs"`
}

// EventPairs relates two tables inside a single database snapshot. It only
// matches the same site, device and stored event ID; time never acts as a key.
func (l *LabDB) EventPairs(ctx context.Context, req LabEventJoin) (LabEventPairs, error) {
	out := LabEventPairs{Device: req.Device, Pairs: make([]LabJoinedEvent, 0)}
	if req.Device == 0 || req.From.IsZero() || req.To.IsZero() || !req.To.After(req.From) ||
		req.To.Sub(req.From) > 24*time.Hour || req.From.Nanosecond()%1000 != 0 || req.To.Nanosecond()%1000 != 0 ||
		req.Left.Dataset == req.Right.Dataset || !labIdentifier.MatchString(req.Left.Dataset) ||
		!labIdentifier.MatchString(req.Right.Dataset) {
		return out, ErrQueryFilter
	}
	tx, err := l.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return out, err
	}
	defer tx.Rollback()
	if err = checkDatasetDevice(ctx, tx, req.Device); err != nil {
		return out, err
	}
	scope, _, _ := datasetScope(req.Device)
	left, _, a, err := scopedQueryDataset(ctx, tx, req.Left.Dataset)
	if err != nil {
		return out, err
	}
	right, _, b, err := scopedQueryDataset(ctx, tx, req.Right.Dataset)
	if err != nil {
		return out, err
	}
	acol, bcol := labNumericField(a, req.Left.Column), labNumericField(b, req.Right.Column)
	if acol == "" || bcol == "" {
		return out, ErrSummaryColumn
	}
	const filter = " WHERE dw_site_id=$1 AND dw_device_id=$2 AND dw_received_at >= $3 AND dw_received_at < $4"
	limit := strconv.Itoa(LabEventJoinLimit + 1)
	args := []any{syntheticSite, scope.Device, req.From.UTC(), req.To.UTC()}
	for _, src := range []struct {
		id int64
		n  *int
	}{{left, &out.LeftRows}, {right, &out.RightRows}} {
		if err = tx.QueryRowContext(ctx, "SELECT count(*) FROM (SELECT 1 FROM "+labDatasetRelation(src.id)+filter+" LIMIT "+limit+") AS bounded",
			args...).Scan(src.n); err != nil {
			return out, err
		}
		if *src.n > LabEventJoinLimit {
			return out, ErrEventJoinLimit
		}
	}
	base := "SELECT dw_site_id,dw_device_id,dw_event_id,dw_received_at,"
	join := "WITH a AS MATERIALIZED (" + base + acol + " AS value FROM " + labDatasetRelation(left) + filter + "), " +
		"b AS MATERIALIZED (" + base + bcol + " AS value FROM " + labDatasetRelation(right) + filter + ") " +
		"SELECT a.dw_received_at,a.value,b.value FROM a INNER JOIN b USING (dw_site_id,dw_device_id,dw_event_id) " +
		"ORDER BY a.dw_received_at DESC,a.dw_event_id ASC LIMIT " + limit
	rows, err := tx.QueryContext(ctx, join, args...)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var p LabJoinedEvent
		var av, bv sql.NullFloat64
		if err = rows.Scan(&p.At, &av, &bv); err != nil {
			return out, err
		}
		var af, bf bool
		p.Left, af = labFinite(av)
		p.Right, bf = labFinite(bv)
		if !af || !bf || len(out.Pairs) >= LabEventJoinLimit {
			return out, ErrDatasetDefinition
		}
		p.At = p.At.UTC()
		out.Pairs = append(out.Pairs, p)
	}
	if err = rows.Err(); err != nil {
		return out, err
	}
	if err = rows.Close(); err != nil {
		return out, err
	}
	return out, tx.Commit()
}
