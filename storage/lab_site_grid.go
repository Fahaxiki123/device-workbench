package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"math"
)

const LabSiteColumns = 12
const LabSiteRows = 8

var (
	ErrLabSiteGrid     = errors.New("invalid local site grid")
	ErrLabSiteRevision = errors.New("site grid revision changed")
)

type LabSitePoint struct {
	Device uint16 `json:"device"`
	Column int    `json:"column"`
	Row    int    `json:"row"`
}

type LabSiteGrid struct {
	Revision int32          `json:"revision"`
	Points   []LabSitePoint `json:"points"`
}

func (g LabSiteGrid) valid() bool {
	if g.Revision < 0 || g.Points == nil || len(g.Points) > 2+LabWireTemplateLimit {
		return false
	}
	devices := make(map[uint16]bool)
	cells := make(map[[2]int]bool)
	for _, p := range g.Points {
		cell := [2]int{p.Column, p.Row}
		if p.Device == 0 || p.Column < 1 || p.Column > LabSiteColumns || p.Row < 1 || p.Row > LabSiteRows || devices[p.Device] || cells[cell] {
			return false
		}
		devices[p.Device], cells[cell] = true, true
	}
	return true
}

func (l *LabDB) initSiteGrid(ctx context.Context) error {
	_, err := l.db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS workbench_lab.site_grid (
		site_id uuid PRIMARY KEY REFERENCES workbench.site,
		revision integer NOT NULL CHECK (revision>0),
		points jsonb NOT NULL CHECK (jsonb_typeof(points)='array' AND jsonb_array_length(points)<=10)
	)`)
	return err
}

func readSiteGrid(ctx context.Context, q profileReader) (LabSiteGrid, error) {
	out := LabSiteGrid{Points: make([]LabSitePoint, 0)}
	var data string
	err := q.QueryRowContext(ctx, `SELECT revision, points::text FROM workbench_lab.site_grid WHERE site_id=$1`, syntheticSite).Scan(&out.Revision, &data)
	if errors.Is(err, sql.ErrNoRows) {
		return out, nil
	}
	if err != nil {
		return LabSiteGrid{}, err
	}
	if out.Revision < 1 || len(data) > 2048 || json.Unmarshal([]byte(data), &out.Points) != nil || !out.valid() {
		return LabSiteGrid{}, ErrLabSiteGrid
	}
	return out, nil
}

func (l *LabDB) SiteGrid(ctx context.Context) (LabSiteGrid, []LabBindingSource, error) {
	out, err := readSiteGrid(ctx, l.db)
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
			return out, nil, ErrLabSiteGrid
		}
	}
	return out, sources, nil
}

func (l *LabDB) SaveSiteGrid(ctx context.Context, next LabSiteGrid) (LabSiteGrid, error) {
	if !next.valid() || next.Revision == math.MaxInt32 {
		return LabSiteGrid{}, ErrLabSiteGrid
	}
	tx, err := l.lock.BeginTx(ctx, nil)
	if err != nil {
		return LabSiteGrid{}, err
	}
	defer tx.Rollback()
	current, err := readSiteGrid(ctx, tx)
	if err != nil {
		return LabSiteGrid{}, err
	}
	if current.Revision != next.Revision {
		return LabSiteGrid{}, ErrLabSiteRevision
	}
	for _, p := range next.Points {
		if err = checkDatasetDevice(ctx, tx, p.Device); err != nil {
			if errors.Is(err, ErrQueryFilter) {
				err = ErrLabSiteGrid
			}
			return LabSiteGrid{}, err
		}
	}
	raw, err := json.Marshal(next.Points)
	if err != nil {
		return LabSiteGrid{}, err
	}
	next.Revision++
	r, err := tx.ExecContext(ctx, `INSERT INTO workbench_lab.site_grid(site_id,revision,points)
		VALUES($1,$2,$3::jsonb) ON CONFLICT(site_id) DO UPDATE SET revision=excluded.revision,points=excluded.points
		WHERE workbench_lab.site_grid.revision=$4`, syntheticSite, next.Revision, string(raw), current.Revision)
	if err != nil {
		return LabSiteGrid{}, err
	}
	n, err := r.RowsAffected()
	if err != nil {
		return LabSiteGrid{}, err
	}
	if n != 1 {
		return LabSiteGrid{}, ErrLabSiteRevision
	}
	if err = tx.Commit(); err != nil {
		return LabSiteGrid{}, err
	}
	return next, nil
}
