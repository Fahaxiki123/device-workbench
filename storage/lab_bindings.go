package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"regexp"
	"strconv"
	"strings"

	"github.com/Fahaxiki123/device-workbench/mapping"
)

type LabFieldLink struct {
	Column string `json:"column"`
	Field  string `json:"field"`
}

// LabBinding is a no-code, add-only binding for one synthetic terminal.
type LabBinding struct {
	Dataset  string         `json:"dataset"`
	Device   uint16         `json:"device"`
	Revision int32          `json:"revision,omitempty"`
	Fields   []LabFieldLink `json:"fields"`
}

var labSourceID = regexp.MustCompile(`^[a-z][a-z0-9_]{0,31}$`)

var ErrBindingDefinition = errors.New("invalid lab field mapping")
var ErrBindingExists = errors.New("this dataset already receives this terminal")

func (l *LabDB) initBindings(ctx context.Context) error {
	_, err := l.db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS workbench_lab.dataset_binding (
		site_id uuid NOT NULL, dataset_key workbench.short_key NOT NULL, device_id uuid NOT NULL,
		definition jsonb NOT NULL CHECK (jsonb_typeof(definition)='object' AND octet_length(definition::text)<=8192),
		PRIMARY KEY (site_id,dataset_key,device_id),
		FOREIGN KEY (site_id,dataset_key) REFERENCES workbench_lab.dataset,
		FOREIGN KEY (site_id,device_id) REFERENCES workbench.device
	);
	ALTER TABLE workbench_lab.dataset_binding ADD COLUMN IF NOT EXISTS binding_revision integer NOT NULL DEFAULT 1 CHECK (binding_revision > 0)`)
	return err
}

func bindingShape(b LabBinding, d LabDataset) bool {
	if !labIdentifier.MatchString(b.Dataset) || d.Key != b.Dataset || len(b.Fields) < 1 || len(b.Fields) > LabColumnLimit {
		return false
	}
	columns := make(map[string]string, len(d.Columns))
	for _, c := range d.Columns {
		columns[c.Key] = c.Kind
	}
	for _, f := range b.Fields {
		k, ok := columns[f.Column]
		if !ok || k == "text" || !labSourceID.MatchString(f.Field) {
			return false
		}
		delete(columns, f.Column)
	}
	return true
}

// SaveBinding validates against the current immutable field identities.
// Previous events are left untouched, and no client text is parsed as SQL.
func (l *LabDB) SaveBinding(ctx context.Context, b LabBinding) error {
	scope, id, err := datasetScope(b.Device)
	if err != nil || b.Revision != 0 || !labIdentifier.MatchString(b.Dataset) {
		return ErrBindingDefinition
	}
	tx, err := l.lock.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var raw string
	err = tx.QueryRowContext(ctx, `SELECT definition::text FROM workbench_lab.dataset
	  WHERE site_id=$1 AND dataset_key=$2`, scope.Site, b.Dataset).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrBindingDefinition
	}
	if err != nil {
		return err
	}
	var schema LabDataset
	if len(raw) > 16<<10 || json.Unmarshal([]byte(raw), &schema) != nil || schema.check() != nil || !bindingShape(b, schema) {
		return ErrBindingDefinition
	}
	if err := validateBindingProfile(ctx, tx, scope, id, b, schema); err != nil {
		return err
	}
	payload, err := json.Marshal(b)
	if err != nil {
		return err
	}
	result, err := tx.ExecContext(ctx, `INSERT INTO workbench_lab.dataset_binding
		(site_id,dataset_key,device_id,definition) VALUES ($1,$2,$3,$4::jsonb)
		ON CONFLICT (site_id,dataset_key,device_id) DO NOTHING`, scope.Site, b.Dataset, scope.Device, string(payload))
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return ErrBindingExists
	}
	return tx.Commit()
}

func validateBindingProfile(ctx context.Context, tx *sql.Tx, scope Scope, id string, b LabBinding, schema LabDataset) error {
	profile, err := bindingProfile(ctx, tx, scope, id, b.Device)
	if err != nil {
		return err
	}
	columnTypes := make(map[string]string, len(schema.Columns))
	for _, c := range schema.Columns {
		columnTypes[c.Key] = c.Kind
	}
	kinds := make(map[string]mapping.Kind, len(profile.Fields))
	for _, f := range profile.Fields {
		kinds[f.ID] = f.Kind
	}
	for _, f := range b.Fields {
		k, found := kinds[f.Field]
		if !found || (k == mapping.Bool) != (columnTypes[f.Column] == "boolean") {
			return ErrBindingDefinition
		}
	}
	return nil
}

type physicalBinding struct {
	number int64
	config LabBinding
	schema LabDataset
}

func lookupBindings(ctx context.Context, tx *sql.Tx, scope Scope, device uint16) ([]physicalBinding, error) {
	rows, err := tx.QueryContext(ctx, `SELECT d.dataset_number,d.definition::text,b.definition::text
		FROM workbench_lab.dataset_binding b JOIN workbench_lab.dataset d USING (site_id,dataset_key)
		WHERE b.site_id=$1 AND b.device_id=$2 ORDER BY d.dataset_number LIMIT $3`,
		scope.Site, scope.Device, labDatasetLimit+1)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]physicalBinding, 0)
	for rows.Next() {
		var p physicalBinding
		var config, schema string
		if err = rows.Scan(&p.number, &schema, &config); err != nil {
			return nil, err
		}
		if len(out) >= labDatasetLimit || p.number < 1 || len(config) > 8192 || len(schema) > 16<<10 ||
			json.Unmarshal([]byte(config), &p.config) != nil || json.Unmarshal([]byte(schema), &p.schema) != nil ||
			p.config.Device != device || p.schema.check() != nil || !bindingShape(p.config, p.schema) {
			return nil, errors.New("corrupt persisted dataset binding")
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func appendDatasetRows(ctx context.Context, tx *sql.Tx, scope Scope, device uint16, e Event) error {
	bindings, err := lookupBindings(ctx, tx, scope, device)
	if err != nil {
		return err
	}
	actual := make(map[string]mapping.Value, len(e.Values))
	for _, v := range e.Values {
		actual[v.ID] = v
	}
	for _, b := range bindings {
		names := []string{"dw_site_id", "dw_device_id", "dw_event_id", "dw_received_at"}
		args := []any{scope.Site, scope.Device, e.ID, e.ReceivedAt}
		kinds := make(map[string]string, len(b.schema.Columns))
		for _, c := range b.schema.Columns {
			kinds[c.Key] = c.Kind
		}
		for _, f := range b.config.Fields {
			v, ok := actual[f.Field]
			if !ok {
				continue
			}
			if kinds[f.Column] == "number" && v.Number != nil && v.Boolean == nil {
				args = append(args, *v.Number)
			} else if kinds[f.Column] == "boolean" && v.Boolean != nil && v.Number == nil {
				args = append(args, *v.Boolean)
			} else {
				return ErrBindingDefinition
			}
			names = append(names, "field_"+f.Column)
		}
		// An absent field is not its former value, fabricated zero, or false.
		if len(args) == 4 {
			continue
		}
		values := make([]string, len(args))
		for i := range args {
			values[i] = "$" + strconv.Itoa(i+1)
		}
		query := "INSERT INTO " + labDatasetRelation(b.number) + " (" + strings.Join(names, ",") + ") VALUES (" + strings.Join(values, ",") + ")"
		if _, err = tx.ExecContext(ctx, query, args...); err != nil {
			return err
		}
	}
	return nil
}
