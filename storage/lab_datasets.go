package storage

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

const labDatasetLimit = 16
const LabColumnLimit = 12

var labIdentifier = regexp.MustCompile(`^[a-z][a-z0-9_]{0,23}$`)

var (
	ErrDatasetDefinition = errors.New("invalid lab dataset definition")
	ErrDatasetExists     = errors.New("dataset key already exists")
	ErrDatasetLimit      = errors.New("local lab dataset limit reached")
)

type LabColumn struct {
	Key   string `json:"key"`
	Label string `json:"label"`
	Kind  string `json:"kind"`
}

type LabDataset struct {
	Key      string      `json:"key"`
	Label    string      `json:"label"`
	Revision int32       `json:"revision,omitempty"`
	Columns  []LabColumn `json:"columns"`
}

type labDatasetEntry struct {
	LabDataset
	Number int64
}

func cleanLabLabel(s string) bool {
	return utf8.ValidString(s) && strings.TrimSpace(s) != "" && utf8.RuneCountInString(s) <= 80 &&
		!strings.ContainsFunc(s, func(r rune) bool { return unicode.IsControl(r) || unicode.In(r, unicode.Cf) })
}

func datasetSQLType(kind string) (string, bool) {
	switch kind {
	case "number":
		return "double precision", true
	case "boolean":
		return "boolean", true
	case "text":
		return "varchar(512)", true
	default:
		return "", false
	}
}

func (d LabDataset) check() error {
	if !labIdentifier.MatchString(d.Key) || !cleanLabLabel(d.Label) || len(d.Columns) < 1 || len(d.Columns) > LabColumnLimit {
		return ErrDatasetDefinition
	}
	seen := make(map[string]bool, len(d.Columns))
	for _, c := range d.Columns {
		_, knownKind := datasetSQLType(c.Kind)
		if !labIdentifier.MatchString(c.Key) || !cleanLabLabel(c.Label) || !knownKind || seen[c.Key] {
			return ErrDatasetDefinition
		}
		seen[c.Key] = true
	}
	return nil
}

// Physical relations use a database-generated numeric identifier instead of
// user text. Physical columns have a disjoint prefix and validated ASCII keys.
// Type clauses are drawn only from a closed set, never from user SQL.
func labDatasetRelation(id int64) string {
	return "workbench_lab_data.dataset_" + strconv.FormatInt(id, 10)
}

func (l *LabDB) initDatasets(ctx context.Context) error {
	_, err := l.db.ExecContext(ctx, `
		CREATE SCHEMA IF NOT EXISTS workbench_lab_data;
		REVOKE ALL ON SCHEMA workbench_lab_data FROM PUBLIC;
		CREATE TABLE IF NOT EXISTS workbench_lab.dataset (
			site_id uuid NOT NULL REFERENCES workbench.site,
			dataset_key workbench.short_key NOT NULL,
			dataset_number bigint GENERATED ALWAYS AS IDENTITY UNIQUE CHECK (dataset_number > 0),
			definition jsonb NOT NULL CHECK (jsonb_typeof(definition)='object' AND octet_length(definition::text)<=16384),
			created_at timestamptz NOT NULL DEFAULT statement_timestamp(),
			PRIMARY KEY (site_id,dataset_key)
		);
		ALTER TABLE workbench_lab.dataset ADD COLUMN IF NOT EXISTS schema_revision integer NOT NULL DEFAULT 1 CHECK (schema_revision > 0)`)
	return err
}

// CreateDataset creates a real table and records its matching definition in
// one PostgreSQL transaction.
func (l *LabDB) CreateDataset(ctx context.Context, d LabDataset) error {
	if d.Revision != 0 || d.check() != nil {
		return ErrDatasetDefinition
	}
	data, err := json.Marshal(d)
	if err != nil {
		return err
	}
	tx, err := l.lock.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var count int
	var exists bool
	if err = tx.QueryRowContext(ctx, `SELECT count(*), count(*) FILTER (WHERE dataset_key=$2)>0
		FROM workbench_lab.dataset WHERE site_id=$1`, syntheticSite, d.Key).Scan(&count, &exists); err != nil {
		return err
	}
	if exists {
		return ErrDatasetExists
	}
	if count >= labDatasetLimit {
		return ErrDatasetLimit
	}
	var id int64
	if err = tx.QueryRowContext(ctx, `INSERT INTO workbench_lab.dataset (site_id,dataset_key,definition)
		VALUES ($1,$2,$3::jsonb) RETURNING dataset_number`, syntheticSite, d.Key, string(data)).Scan(&id); err != nil {
		return err
	}
	if id < 1 {
		return ErrDatasetDefinition
	}
	ddl := []string{
		"dw_row_no bigint GENERATED ALWAYS AS IDENTITY",
		"dw_site_id uuid NOT NULL",
		"dw_device_id uuid NOT NULL",
		"dw_event_id uuid NOT NULL",
		"dw_received_at timestamptz NOT NULL CHECK (isfinite(dw_received_at))",
		"PRIMARY KEY (dw_site_id,dw_device_id,dw_event_id)",
		"FOREIGN KEY (dw_site_id,dw_device_id,dw_event_id) REFERENCES workbench.telemetry_event (site_id,device_id,event_id)",
	}
	for _, c := range d.Columns {
		typ, _ := datasetSQLType(c.Kind)
		ddl = append(ddl, "field_"+c.Key+" "+typ)
	}
	if _, err = tx.ExecContext(ctx, "CREATE TABLE "+labDatasetRelation(id)+" ("+strings.Join(ddl, ",")+")"); err != nil {
		return err
	}
	if err = ensureDatasetOrdinals(ctx, tx, id); err != nil {
		return err
	}
	return tx.Commit()
}

func (l *LabDB) Datasets(ctx context.Context) ([]LabDataset, error) {
	rows, err := l.db.QueryContext(ctx, `SELECT dataset_key,dataset_number,definition::text,schema_revision
		FROM workbench_lab.dataset WHERE site_id=$1 ORDER BY dataset_number LIMIT $2`, syntheticSite, labDatasetLimit+1)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]LabDataset, 0)
	for rows.Next() {
		var raw, name string
		var revision int32
		var e labDatasetEntry
		if err = rows.Scan(&name, &e.Number, &raw, &revision); err != nil {
			return nil, err
		}
		if e.Number < 1 || revision < 1 || len(raw) > 16<<10 || len(out) >= labDatasetLimit ||
			json.Unmarshal([]byte(raw), &e.LabDataset) != nil || e.Key != name || e.check() != nil {
			return nil, errors.New("invalid stored lab dataset definition")
		}
		e.Revision = revision
		out = append(out, e.LabDataset)
	}
	return out, rows.Err()
}
