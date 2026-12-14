package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"math"
	"strconv"
	"strings"
	"time"
)

const LabPageLimit = 256
const LabExportLimit = 20000

var (
	ErrDatasetRevision = errors.New("lab dataset revision changed")
	ErrDatasetMissing  = errors.New("lab dataset does not exist")
	ErrQueryFilter     = errors.New("invalid lab dataset filter")
	ErrSortLimit       = errors.New("too many rows for bounded custom sort")
	ErrExportLimit     = errors.New("too many rows to export at once")
)

// LabNumberCondition is a single allowlisted numeric test. Missing is SQL
// NULL, intentionally distinct from a measured zero.
type LabNumberCondition struct {
	Column   string   `json:"column"`
	Operator string   `json:"operator"`
	Value    *float64 `json:"value,omitempty"`
}

func (c *LabNumberCondition) valid() bool {
	if c == nil {
		return true
	}
	if !labIdentifier.MatchString(c.Column) {
		return false
	}
	switch c.Operator {
	case "missing":
		return c.Value == nil
	case "eq", "ge", "le":
		return c.Value != nil && !math.IsNaN(*c.Value) && !math.IsInf(*c.Value, 0)
	default:
		return false
	}
}

// LabNumericSort refers only to a declared numeric column.
type LabNumericSort struct {
	Column    string `json:"column"`
	Direction string `json:"direction"`
}

func (s *LabNumericSort) valid() bool {
	return s == nil || labIdentifier.MatchString(s.Column) && (s.Direction == "asc" || s.Direction == "desc")
}
func labNumericField(d LabDataset, key string) string {
	for _, field := range d.Columns {
		if field.Key == key && field.Kind == "number" && labIdentifier.MatchString(field.Key) {
			return "field_" + field.Key
		}
	}
	return ""
}

type LabQuery struct {
	Dataset string              `json:"dataset"`
	Device  uint16              `json:"device,omitempty"`
	From    time.Time           `json:"from,omitempty"`
	To      time.Time           `json:"to,omitempty"`
	Number  *LabNumberCondition `json:"number,omitempty"`
	Sort    *LabNumericSort     `json:"sort,omitempty"`
}

func (q LabQuery) check() error {
	if !q.Number.valid() || !q.Sort.valid() || !labIdentifier.MatchString(q.Dataset) || (!q.From.IsZero() && !q.To.IsZero() && !q.To.After(q.From)) {
		return ErrQueryFilter
	}
	return nil
}

type LabDatasetRow struct {
	Device uint16    `json:"device"`
	At     time.Time `json:"at"`
	Values []any     `json:"values"`
	Number int64     `json:"-"`
}

type LabDatasetPage struct {
	Columns  []LabColumn     `json:"columns"`
	Rows     []LabDatasetRow `json:"rows"`
	Total    int64           `json:"total"`
	Revision int32           `json:"revision"`
	Fence    int64           `json:"-"`
	More     bool            `json:"more"`
}

// An immutable arrival sequence makes paging deterministic even for events
// with identical timestamps or late older timestamps. Upgrade only our own
// cataloged tables before exposing the listener.
func (l *LabDB) initDatasetOrdinals(ctx context.Context) error {
	tx, err := l.lock.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, `SELECT dataset_number FROM workbench_lab.dataset
		WHERE site_id=$1 ORDER BY dataset_number LIMIT $2`, syntheticSite, labDatasetLimit+1)
	if err != nil {
		return err
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err = rows.Scan(&id); err != nil || id < 1 || len(ids) >= labDatasetLimit {
			rows.Close()
			return errors.New("invalid lab dataset sequence metadata")
		}
		ids = append(ids, id)
	}
	if err = rows.Err(); err != nil {
		rows.Close()
		return err
	}
	if err = rows.Close(); err != nil {
		return err
	}
	for _, id := range ids {
		if err = ensureDatasetOrdinals(ctx, tx, id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func ensureDatasetOrdinals(ctx context.Context, tx *sql.Tx, id int64) error {
	rel := labDatasetRelation(id)
	if _, err := tx.ExecContext(ctx, "ALTER TABLE "+rel+" ADD COLUMN IF NOT EXISTS dw_row_no bigint GENERATED ALWAYS AS IDENTITY"); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, "CREATE UNIQUE INDEX IF NOT EXISTS dataset_"+strconv.FormatInt(id, 10)+"_row_no ON "+rel+" (dw_row_no)")
	return err
}

// QueryDataset reads a pinned result set. nil fence starts a new snapshot,
// including the empty-table case. Before is the exclusive row ordinal in the
// default order, or the offset within the same immutable sorted result.
func (l *LabDB) QueryDataset(ctx context.Context, q LabQuery, fence *int64, revision int32, before int64, limit int, export bool) (LabDatasetPage, error) {
	var out LabDatasetPage
	if err := q.check(); err != nil {
		return out, err
	}
	if (fence == nil && (revision != 0 || before != 0)) || (fence != nil && revision < 1) || before < 0 || (!export && (limit < 1 || limit > LabPageLimit)) || (export && (before != 0 || fence == nil)) ||
		(fence != nil && (*fence < 0 || before > *fence)) {
		return out, ErrQueryFilter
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
	out.Revision = rev
	if fence != nil && revision != out.Revision {
		return out, ErrDatasetRevision
	}
	rel := labDatasetRelation(id)
	if fence == nil {
		if err = tx.QueryRowContext(ctx, "SELECT COALESCE(max(dw_row_no),0) FROM "+rel+" WHERE dw_site_id=$1", syntheticSite).Scan(&out.Fence); err != nil {
			return out, err
		}
	} else {
		out.Fence = *fence
	}
	where, args, err := datasetFilters(q, out.Fence, d)
	if err != nil {
		return out, err
	}
	countWhere := " WHERE " + strings.Join(where, " AND ")
	countSQL := "SELECT count(*) FROM " + rel + countWhere
	var ordering string
	if q.Sort != nil {
		column := labNumericField(d, q.Sort.Column)
		if column == "" {
			return out, ErrQueryFilter
		}
		direction := " ASC"
		if q.Sort.Direction == "desc" {
			direction = " DESC"
		}
		ordering = column + direction + " NULLS LAST, "
		// Never sort an unbounded matched set or silently sort a truncated
		// prefix. The request's timeout also bounds the cost of scanning.
		countSQL = "SELECT count(*) FROM (SELECT 1 FROM " + rel + countWhere +
			" LIMIT " + strconv.Itoa(LabExportLimit+1) + ") AS bounded"
	}
	if err = tx.QueryRowContext(ctx, countSQL, args...).Scan(&out.Total); err != nil {
		return out, err
	}
	if q.Sort != nil {
		if out.Total > LabExportLimit {
			return out, ErrSortLimit
		}
		if before > 0 && before >= out.Total {
			return out, ErrQueryFilter
		}
	}
	if export {
		if out.Total > LabExportLimit {
			return out, ErrExportLimit
		}
		limit = int(out.Total)
	} else if before > 0 && q.Sort == nil {
		where, args = addDatasetFilter(where, args, "dw_row_no", "<", before)
	}
	out.Columns = d.Columns
	out.Rows = make([]LabDatasetRow, 0, min(limit+1, 4096))
	if limit == 0 {
		return out, tx.Commit()
	}
	cols := []string{"dw_row_no", "dw_device_id::text", "dw_received_at"}
	for _, c := range d.Columns {
		cols = append(cols, "field_"+c.Key)
	}
	args = append(args, limit+1)
	query := "SELECT " + strings.Join(cols, ",") + " FROM " + rel + " WHERE " + strings.Join(where, " AND ") +
		" ORDER BY " + ordering + "dw_row_no DESC LIMIT $" + strconv.Itoa(len(args))
	if q.Sort != nil && before > 0 {
		args = append(args, before)
		query += " OFFSET $" + strconv.Itoa(len(args))
	}
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	bytesSeen := 0
	for rows.Next() {
		if len(out.Rows) >= limit {
			if export {
				return out, ErrExportLimit
			}
			out.More = true
			break
		}
		var row LabDatasetRow
		var did string
		row.Values = make([]any, len(d.Columns))
		targets := []any{&row.Number, &did, &row.At}
		for i := range row.Values {
			targets = append(targets, &row.Values[i])
		}
		if err = rows.Scan(targets...); err != nil {
			return out, err
		}
		row.Device = syntheticAddress(did)
		if row.Device == 0 {
			return out, ErrDatasetDefinition
		}
		for _, value := range row.Values {
			if t, ok := value.(string); ok {
				bytesSeen += len(t)*2 + 8
			} else {
				bytesSeen += 48
			}
		}
		bytesSeen += 96
		if export && bytesSeen > 8<<20 {
			return out, ErrExportLimit
		}
		row.At = row.At.UTC()
		out.Rows = append(out.Rows, row)
	}
	if err = rows.Err(); err != nil {
		return out, err
	}
	if err = rows.Close(); err != nil {
		return out, err
	}
	return out, tx.Commit()
}

func scopedQueryDataset(ctx context.Context, tx *sql.Tx, key string) (int64, int32, LabDataset, error) {
	var revision int32
	var id int64
	var raw string
	err := tx.QueryRowContext(ctx, `SELECT dataset_number,definition::text,schema_revision FROM workbench_lab.dataset
		WHERE site_id=$1 AND dataset_key=$2`, syntheticSite, key).Scan(&id, &raw, &revision)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, 0, LabDataset{}, ErrDatasetMissing
	}
	if err != nil {
		return 0, 0, LabDataset{}, err
	}
	var d LabDataset
	if id < 1 || revision < 1 || len(raw) > 16<<10 || json.Unmarshal([]byte(raw), &d) != nil || d.Key != key || d.check() != nil {
		return 0, 0, LabDataset{}, ErrDatasetDefinition
	}
	return id, revision, d, nil
}

func addDatasetFilter(where []string, args []any, column, op string, value any) ([]string, []any) {
	args = append(args, value)
	where = append(where, column+op+"$"+strconv.Itoa(len(args)))
	return where, args
}

func datasetFilters(q LabQuery, fence int64, d LabDataset) ([]string, []any, error) {
	if q.Sort != nil && (!q.Sort.valid() || labNumericField(d, q.Sort.Column) == "") {
		return nil, nil, ErrQueryFilter
	}
	args := []any{syntheticSite, fence}
	where := []string{"dw_site_id=$1", "dw_row_no<=$2"}
	if q.Device != 0 {
		scope, _, _ := datasetScope(q.Device)
		where, args = addDatasetFilter(where, args, "dw_device_id", "=", scope.Device)
	}
	if !q.From.IsZero() {
		where, args = addDatasetFilter(where, args, "dw_received_at", ">=", q.From)
	}
	if !q.To.IsZero() {
		where, args = addDatasetFilter(where, args, "dw_received_at", "<", q.To)
	}

	if c := q.Number; c != nil {
		if !c.valid() {
			return nil, nil, ErrQueryFilter
		}
		// Derive the physical column only from checked catalog metadata. SQL
		// operators are constants; the threshold is always a bound parameter.
		column := labNumericField(d, c.Column)
		if column == "" {
			return nil, nil, ErrQueryFilter
		}
		switch c.Operator {
		case "missing":
			where = append(where, column+" IS NULL")
		case "eq":
			where, args = addDatasetFilter(where, args, column, "=", *c.Value)
		case "ge":
			where, args = addDatasetFilter(where, args, column, ">=", *c.Value)
		case "le":
			where, args = addDatasetFilter(where, args, column, "<=", *c.Value)
		}
	}
	return where, args, nil
}

func syntheticAddress(id string) uint16 {
	for _, code := range []uint16{101, 202} {
		scope, _, _ := labScope(code)
		if scope.Device == id {
			return code
		}
	}
	return wireAddressFromID(id)
}
