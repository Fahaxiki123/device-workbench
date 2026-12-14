package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"math"
)

var (
	ErrBindingMissing  = errors.New("no matching lab binding")
	ErrBindingRevision = errors.New("lab binding revision changed")
)

type LabBindingExtension struct {
	Dataset  string         `json:"dataset"`
	Device   uint16         `json:"device"`
	Expected int32          `json:"expectedRevision"`
	Fields   []LabFieldLink `json:"fields"`
}

func scanLabBinding(row *sql.Row, dataset string, device uint16) (LabBinding, error) {
	var out LabBinding
	var raw string
	var revision int32
	err := row.Scan(&raw, &revision)
	if errors.Is(err, sql.ErrNoRows) {
		return out, ErrBindingMissing
	}
	if err != nil {
		return out, err
	}
	if revision < 1 || len(raw) > 8192 || json.Unmarshal([]byte(raw), &out) != nil ||
		out.Dataset != dataset || out.Device != device || out.Revision != 0 || len(out.Fields) < 1 || len(out.Fields) > LabColumnLimit {
		return LabBinding{}, ErrBindingDefinition
	}
	seen := make(map[string]bool, len(out.Fields))
	for _, link := range out.Fields {
		if !labIdentifier.MatchString(link.Column) || !labSourceID.MatchString(link.Field) || seen[link.Column] {
			return LabBinding{}, ErrBindingDefinition
		}
		seen[link.Column] = true
	}
	out.Revision = revision
	return out, nil
}

func (l *LabDB) ReadLabBinding(ctx context.Context, dataset string, device uint16) (LabBinding, error) {
	scope, profile, err := datasetScope(device)
	if err != nil || !labIdentifier.MatchString(dataset) {
		return LabBinding{}, ErrBindingDefinition
	}
	if !labProfile(profile) {
		if _, err := bindingProfile(ctx, l.db, scope, profile, device); err != nil {
			return LabBinding{}, err
		}
	}
	return scanLabBinding(l.db.QueryRowContext(ctx, `SELECT definition::text,binding_revision FROM workbench_lab.dataset_binding
		WHERE site_id=$1 AND dataset_key=$2 AND device_id=$3`, scope.Site, dataset, scope.Device), dataset, device)
}

// ExtendLabBinding is add-only; an existing column cannot be implicitly
// rebound, even to the same source field. Historic rows are never updated.
func (l *LabDB) ExtendLabBinding(ctx context.Context, in LabBindingExtension) (LabBinding, error) {
	scope, id, err := datasetScope(in.Device)
	if err != nil || !labIdentifier.MatchString(in.Dataset) || in.Expected < 1 || len(in.Fields) < 1 || len(in.Fields) > LabColumnLimit {
		return LabBinding{}, ErrBindingDefinition
	}
	tx, err := l.lock.BeginTx(ctx, nil)
	if err != nil {
		return LabBinding{}, err
	}
	defer tx.Rollback()
	out, err := scanLabBinding(tx.QueryRowContext(ctx, `SELECT definition::text,binding_revision FROM workbench_lab.dataset_binding
		WHERE site_id=$1 AND dataset_key=$2 AND device_id=$3 FOR UPDATE`, scope.Site, in.Dataset, scope.Device), in.Dataset, in.Device)
	if err != nil {
		return LabBinding{}, err
	}
	if out.Revision != in.Expected || out.Revision == math.MaxInt32 {
		return LabBinding{}, ErrBindingRevision
	}
	var raw string
	if err = tx.QueryRowContext(ctx, `SELECT definition::text FROM workbench_lab.dataset WHERE site_id=$1 AND dataset_key=$2`,
		scope.Site, in.Dataset).Scan(&raw); err != nil {
		return LabBinding{}, err
	}
	var schema LabDataset
	out.Fields = append(out.Fields, in.Fields...)
	if len(raw) > 16<<10 || json.Unmarshal([]byte(raw), &schema) != nil || schema.check() != nil || !bindingShape(out, schema) {
		return LabBinding{}, ErrBindingDefinition
	}
	if err = validateBindingProfile(ctx, tx, scope, id, out, schema); err != nil {
		return LabBinding{}, err
	}
	next := out.Revision + 1
	out.Revision = 0
	payload, err := json.Marshal(out)
	if err != nil {
		return LabBinding{}, err
	}
	result, err := tx.ExecContext(ctx, `UPDATE workbench_lab.dataset_binding SET definition=$1::jsonb,binding_revision=$2
		WHERE site_id=$3 AND dataset_key=$4 AND device_id=$5 AND binding_revision=$6`,
		string(payload), next, scope.Site, in.Dataset, scope.Device, in.Expected)
	if err != nil {
		return LabBinding{}, err
	}
	if affected, err := result.RowsAffected(); err != nil || affected != 1 {
		return LabBinding{}, ErrBindingRevision
	}
	if err = tx.Commit(); err != nil {
		return LabBinding{}, err
	}
	out.Revision = next
	return out, nil
}
