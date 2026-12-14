package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"math"
)

const LabQueryPresetLimit = 12

var (
	ErrLabQueryPreset         = errors.New("invalid query preset")
	ErrLabQueryPresetLimit    = errors.New("too many query presets")
	ErrLabQueryPresetRevision = errors.New("query preset version changed")
)

// A preset is a recipe, never a saved result, credential or snapshot.
type LabPresetCriteria struct {
	Dataset string              `json:"dataset"`
	Device  uint16              `json:"device,omitempty"`
	Number  *LabNumberCondition `json:"number,omitempty"`
	Sort    *LabNumericSort     `json:"sort,omitempty"`
}

func (c LabPresetCriteria) query() LabQuery {
	return LabQuery{Dataset: c.Dataset, Device: c.Device, Number: c.Number, Sort: c.Sort}
}

type LabQueryPreset struct {
	Key      string            `json:"key"`
	Label    string            `json:"label"`
	Revision int32             `json:"revision"`
	Minutes  int               `json:"minutes"`
	Query    LabPresetCriteria `json:"query"`
}

func (p LabQueryPreset) valid() bool {
	if !labIdentifier.MatchString(p.Key) || !cleanLabLabel(p.Label) || p.Revision < 0 ||
		p.Query.query().check() != nil {
		return false
	}
	switch p.Minutes {
	case 0, 15, 60, 1440:
		return true
	default:
		return false
	}
}

func (l *LabDB) initQueryPresets(ctx context.Context) error {
	_, err := l.db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS workbench_lab.query_preset (
	  site_id uuid NOT NULL REFERENCES workbench.site,
	  preset_key text NOT NULL CHECK (preset_key ~ '^[a-z][a-z0-9_]{0,23}$'),
	  revision integer NOT NULL CHECK (revision>0),
	  recipe jsonb NOT NULL CHECK (jsonb_typeof(recipe)='object' AND octet_length(recipe::text)<=4096),
	  PRIMARY KEY(site_id,preset_key)
	)`)
	return err
}

func (l *LabDB) QueryPresets(ctx context.Context) ([]LabQueryPreset, error) {
	rows, err := l.db.QueryContext(ctx, `SELECT preset_key,revision,recipe::text FROM workbench_lab.query_preset
	  WHERE site_id=$1 ORDER BY preset_key LIMIT $2`, syntheticSite, LabQueryPresetLimit+1)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]LabQueryPreset, 0)
	for rows.Next() {
		var key, raw string
		var revision int32
		var p LabQueryPreset
		if err = rows.Scan(&key, &revision, &raw); err != nil {
			return nil, err
		}
		if len(out) >= LabQueryPresetLimit || len(raw) > 4096 || json.Unmarshal([]byte(raw), &p) != nil ||
			p.Key != key || p.Revision != revision || revision <= 0 || !p.valid() {
			return nil, ErrLabQueryPreset
		}
		out = append(out, p)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func (l *LabDB) SaveQueryPreset(ctx context.Context, p LabQueryPreset) (LabQueryPreset, error) {
	if !p.valid() || p.Revision == math.MaxInt32 {
		return LabQueryPreset{}, ErrLabQueryPreset
	}
	tx, err := l.lock.BeginTx(ctx, nil)
	if err != nil {
		return LabQueryPreset{}, err
	}
	defer tx.Rollback()
	if err = checkDatasetDevice(ctx, tx, p.Query.Device); err != nil {
		return LabQueryPreset{}, err
	}
	_, _, d, err := scopedQueryDataset(ctx, tx, p.Query.Dataset)
	if err != nil {
		return LabQueryPreset{}, err
	}
	if _, _, err = datasetFilters(p.Query.query(), 0, d); err != nil {
		return LabQueryPreset{}, err
	}
	prior := p.Revision
	p.Revision++
	raw, err := json.Marshal(p)
	if err != nil {
		return LabQueryPreset{}, err
	}
	var count int
	if prior == 0 {
		if err = tx.QueryRowContext(ctx, `SELECT count(*) FROM workbench_lab.query_preset WHERE site_id=$1`, syntheticSite).Scan(&count); err != nil {
			return LabQueryPreset{}, err
		}
		if count >= LabQueryPresetLimit {
			return LabQueryPreset{}, ErrLabQueryPresetLimit
		}
	}
	var changed int32
	if prior == 0 {
		err = tx.QueryRowContext(ctx, `INSERT INTO workbench_lab.query_preset(site_id,preset_key,revision,recipe)
		  VALUES($1,$2,$3,$4::jsonb) ON CONFLICT DO NOTHING RETURNING revision`,
			syntheticSite, p.Key, p.Revision, string(raw)).Scan(&changed)
	} else {
		err = tx.QueryRowContext(ctx, `UPDATE workbench_lab.query_preset SET revision=$3,recipe=$4::jsonb
		  WHERE site_id=$1 AND preset_key=$2 AND revision=$5 RETURNING revision`,
			syntheticSite, p.Key, p.Revision, string(raw), prior).Scan(&changed)
	}
	if changed != p.Revision && err == nil {
		return LabQueryPreset{}, ErrLabQueryPresetRevision
	}
	if err != nil {
		// No row means a competing stale update or duplicate creation.
		if errors.Is(err, sql.ErrNoRows) {
			return LabQueryPreset{}, ErrLabQueryPresetRevision
		}
		return LabQueryPreset{}, err
	}
	if err = tx.Commit(); err != nil {
		return LabQueryPreset{}, err
	}
	return p, nil
}
