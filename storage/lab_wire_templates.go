package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/Fahaxiki123/device-workbench/mapping"
)

const LabWireTemplateLimit = 8

var ErrWireTemplate = errors.New("invalid synthetic wire template")
var ErrWireTemplateExists = errors.New("synthetic address already configured or catalog is full")

type LabWireTemplate struct {
	mapping.WireTemplate
	Revision uint64 `json:"revision"`
}

func (l *LabDB) initWireTemplates(ctx context.Context) error {
	_, err := l.db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS workbench_lab.wire_template (
		site_id uuid NOT NULL REFERENCES workbench.site,
		address integer NOT NULL CHECK (address BETWEEN 1 AND 65535 AND address NOT IN (101,202)),
		revision integer NOT NULL DEFAULT 1 CHECK (revision = 1),
		definition jsonb NOT NULL CHECK (jsonb_typeof(definition)='object'
			AND octet_length(definition::text)<=16384 AND NOT (definition ? 'hex')),
		PRIMARY KEY (site_id,address)
	)`)
	return err
}

func validateWireTemplate(d mapping.WireTemplate) error {
	if d.Address < 1 || d.Address == 101 || d.Address == 202 {
		return ErrWireTemplate
	}
	_, _, err := d.Compile(fmt.Sprintf("wire_%d", d.Address), 1)
	if err != nil {
		return ErrWireTemplate
	}
	return nil
}

// CreateWireTemplate registers exactly one immutable revision for one synthetic
// address. It intentionally creates neither a device record nor a listener.
func (l *LabDB) CreateWireTemplate(ctx context.Context, d mapping.WireTemplate) (LabWireTemplate, error) {
	if err := validateWireTemplate(d); err != nil {
		return LabWireTemplate{}, err
	}
	payload, err := json.Marshal(d)
	if err != nil || len(payload) > 16<<10 {
		return LabWireTemplate{}, ErrWireTemplate
	}
	tx, err := l.lock.BeginTx(ctx, nil)
	if err != nil {
		return LabWireTemplate{}, err
	}
	defer tx.Rollback()
	var count int
	if err = tx.QueryRowContext(ctx, "SELECT count(*) FROM workbench_lab.wire_template WHERE site_id=$1", syntheticSite).Scan(&count); err != nil {
		return LabWireTemplate{}, err
	}
	if count >= LabWireTemplateLimit {
		return LabWireTemplate{}, ErrWireTemplateExists
	}
	result, err := tx.ExecContext(ctx, `INSERT INTO workbench_lab.wire_template(site_id,address,definition)
		VALUES ($1,$2,$3::jsonb) ON CONFLICT DO NOTHING`, syntheticSite, d.Address, string(payload))
	if err != nil {
		return LabWireTemplate{}, err
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 {
		return LabWireTemplate{}, ErrWireTemplateExists
	}
	if err = tx.Commit(); err != nil {
		return LabWireTemplate{}, err
	}
	return LabWireTemplate{WireTemplate: d, Revision: 1}, nil
}

func (l *LabDB) WireTemplates(ctx context.Context) ([]LabWireTemplate, error) {
	rows, err := l.db.QueryContext(ctx, `SELECT address,revision,definition::text FROM workbench_lab.wire_template
		WHERE site_id=$1 ORDER BY address LIMIT $2`, syntheticSite, LabWireTemplateLimit+1)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := make([]LabWireTemplate, 0, LabWireTemplateLimit)
	for rows.Next() {
		var entry LabWireTemplate
		var address int32
		var raw string
		if err = rows.Scan(&address, &entry.Revision, &raw); err != nil {
			return nil, err
		}
		if len(raw) > 16<<10 || len(result) >= LabWireTemplateLimit || entry.Revision != 1 ||
			json.Unmarshal([]byte(raw), &entry.WireTemplate) != nil || int32(entry.Address) != address ||
			validateWireTemplate(entry.WireTemplate) != nil {
			return nil, ErrWireTemplate
		}
		result = append(result, entry)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	return result, nil
}
