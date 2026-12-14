package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"math"
)

type LabColumnChange struct {
	Dataset  string    `json:"dataset"`
	Expected int32     `json:"expectedRevision"`
	Action   string    `json:"action"`
	Column   LabColumn `json:"column"`
}

// ChangeLabColumn permits only adding a nullable typed column or changing a
// display label. Stable keys, historical rows, types and existing mappings
// are not rewritten. Physical DDL and catalog version move together.
func (l *LabDB) ChangeLabColumn(ctx context.Context, c LabColumnChange) (LabDataset, error) {
	if !labIdentifier.MatchString(c.Dataset) || c.Expected < 1 || !labIdentifier.MatchString(c.Column.Key) || !cleanLabLabel(c.Column.Label) {
		return LabDataset{}, ErrDatasetDefinition
	}
	typ, known := datasetSQLType(c.Column.Kind)
	if c.Action != "add" && c.Action != "label" || c.Action == "add" && !known || c.Action == "label" && c.Column.Kind != "" {
		return LabDataset{}, ErrDatasetDefinition
	}
	tx, err := l.lock.BeginTx(ctx, nil)
	if err != nil {
		return LabDataset{}, err
	}
	defer tx.Rollback()
	var id int64
	var raw string
	var revision int32
	err = tx.QueryRowContext(ctx, `SELECT dataset_number,definition::text,schema_revision
		FROM workbench_lab.dataset WHERE site_id=$1 AND dataset_key=$2 FOR UPDATE`, syntheticSite, c.Dataset).Scan(&id, &raw, &revision)
	if errors.Is(err, sql.ErrNoRows) {
		return LabDataset{}, ErrDatasetMissing
	}
	if err != nil {
		return LabDataset{}, err
	}
	var d LabDataset
	if id < 1 || revision < 1 || len(raw) > 16<<10 || json.Unmarshal([]byte(raw), &d) != nil || d.Key != c.Dataset || d.check() != nil {
		return LabDataset{}, ErrDatasetDefinition
	}
	if revision != c.Expected || revision == math.MaxInt32 {
		return LabDataset{}, ErrDatasetRevision
	}
	index := -1
	for i, col := range d.Columns {
		if col.Key == c.Column.Key {
			index = i
			break
		}
	}
	if c.Action == "label" {
		if index < 0 || d.Columns[index].Label == c.Column.Label {
			return LabDataset{}, ErrDatasetDefinition
		}
		d.Columns[index].Label = c.Column.Label
	} else {
		if index >= 0 || len(d.Columns) >= LabColumnLimit {
			return LabDataset{}, ErrDatasetDefinition
		}
		query := "ALTER TABLE " + labDatasetRelation(id) + " ADD COLUMN field_" + c.Column.Key + " " + typ
		if _, err = tx.ExecContext(ctx, query); err != nil {
			return LabDataset{}, err
		}
		d.Columns = append(d.Columns, c.Column)
	}
	d.Revision = 0
	next, err := json.Marshal(d)
	if err != nil {
		return LabDataset{}, err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE workbench_lab.dataset SET definition=$1::jsonb, schema_revision=$2
		WHERE site_id=$3 AND dataset_key=$4`, string(next), revision+1, syntheticSite, c.Dataset); err != nil {
		return LabDataset{}, err
	}
	if err = tx.Commit(); err != nil {
		return LabDataset{}, err
	}
	d.Revision = revision + 1
	return d, nil
}
