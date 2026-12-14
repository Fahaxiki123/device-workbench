package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"math"
)

const LabGeoWest = 10_000_000
const LabGeoEast = 10_120_000
const LabGeoSouth = 45_000_000
const LabGeoNorth = 45_080_000

var (
	ErrLabGeoMap      = errors.New("invalid local geographic setup")
	ErrLabGeoRevision = errors.New("geographic setup revision changed")
)

type LabGeoPoint struct {
	Device uint16 `json:"device"`
	LonE6  int    `json:"lonE6"`
	LatE6  int    `json:"latE6"`
}

type LabGeoMap struct {
	Revision int32         `json:"revision"`
	Points   []LabGeoPoint `json:"points"`
}

func (g LabGeoMap) valid() bool {
	if g.Revision < 0 || g.Points == nil || len(g.Points) > 2+LabWireTemplateLimit {
		return false
	}
	devices := make(map[uint16]bool)
	for _, p := range g.Points {
		if p.Device == 0 || p.LonE6 < LabGeoWest || p.LonE6 > LabGeoEast || p.LatE6 < LabGeoSouth || p.LatE6 > LabGeoNorth || devices[p.Device] {
			return false
		}
		devices[p.Device] = true
	}
	return true
}

func (l *LabDB) initGeoMap(ctx context.Context) error {
	_, err := l.db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS workbench_lab.geo_map (
		site_id uuid PRIMARY KEY REFERENCES workbench.site,
		revision integer NOT NULL CHECK (revision>0),
		points jsonb NOT NULL CHECK (jsonb_typeof(points)='array' AND jsonb_array_length(points)<=10)
	)`)
	return err
}

func readGeoMap(ctx context.Context, q profileReader) (LabGeoMap, error) {
	out := LabGeoMap{Points: make([]LabGeoPoint, 0)}
	var data string
	err := q.QueryRowContext(ctx, `SELECT revision, points::text FROM workbench_lab.geo_map WHERE site_id=$1`, syntheticSite).Scan(&out.Revision, &data)
	if errors.Is(err, sql.ErrNoRows) {
		return out, nil
	}
	if err != nil {
		return LabGeoMap{}, err
	}
	if out.Revision < 1 || len(data) > 2048 || json.Unmarshal([]byte(data), &out.Points) != nil || !out.valid() {
		return LabGeoMap{}, ErrLabGeoMap
	}
	return out, nil
}

func (l *LabDB) GeoMap(ctx context.Context) (LabGeoMap, []LabBindingSource, error) {
	out, err := readGeoMap(ctx, l.db)
	if err != nil {
		return out, nil, err
	}
	sources, err := l.BindingSources(ctx)
	if err != nil {
		return out, nil, err
	}
	installed := make(map[uint16]bool, len(sources))
	for _, s := range sources {
		installed[s.Device] = true
	}
	for _, p := range out.Points {
		if !installed[p.Device] {
			return out, nil, ErrLabGeoMap
		}
	}
	return out, sources, nil
}

func (l *LabDB) SaveGeoMap(ctx context.Context, next LabGeoMap) (LabGeoMap, error) {
	if !next.valid() || next.Revision == math.MaxInt32 {
		return LabGeoMap{}, ErrLabGeoMap
	}
	tx, err := l.lock.BeginTx(ctx, nil)
	if err != nil {
		return LabGeoMap{}, err
	}
	defer tx.Rollback()
	current, err := readGeoMap(ctx, tx)
	if err != nil {
		return LabGeoMap{}, err
	}
	if current.Revision != next.Revision {
		return LabGeoMap{}, ErrLabGeoRevision
	}
	for _, p := range next.Points {
		if err = checkDatasetDevice(ctx, tx, p.Device); err != nil {
			if errors.Is(err, ErrQueryFilter) {
				err = ErrLabGeoMap
			}
			return LabGeoMap{}, err
		}
	}
	raw, err := json.Marshal(next.Points)
	if err != nil {
		return LabGeoMap{}, err
	}
	next.Revision++
	r, err := tx.ExecContext(ctx, `INSERT INTO workbench_lab.geo_map(site_id,revision,points)
		VALUES($1,$2,$3::jsonb) ON CONFLICT(site_id) DO UPDATE SET revision=excluded.revision,points=excluded.points
		WHERE workbench_lab.geo_map.revision=$4`, syntheticSite, next.Revision, string(raw), current.Revision)
	if err != nil {
		return LabGeoMap{}, err
	}
	n, err := r.RowsAffected()
	if err != nil {
		return LabGeoMap{}, err
	}
	if n != 1 {
		return LabGeoMap{}, ErrLabGeoRevision
	}
	if err = tx.Commit(); err != nil {
		return LabGeoMap{}, err
	}
	return next, nil
}
