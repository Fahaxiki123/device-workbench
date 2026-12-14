package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"math"
)

const LabCanvasWidth = 100
const LabCanvasHeight = 60

var ErrLabCanvasDefinition = errors.New("invalid canvas placement")
var ErrLabCanvasRevision = errors.New("canvas or card revision changed")

// Canvas geometry is independent from the responsive grid. Pinning a revision
// deliberately prevents later card reassignment from silently changing a tile.
type LabCanvasTile struct {
	Key          string `json:"key"`
	CardRevision int32  `json:"cardRevision"`
	X            int    `json:"x"`
	Y            int    `json:"y"`
	Width        int    `json:"width"`
	Height       int    `json:"height"`
}

type LabCanvas struct {
	Revision int32           `json:"revision"`
	Tiles    []LabCanvasTile `json:"tiles"`
}

func (c LabCanvas) valid() bool {
	if c.Revision < 0 || c.Tiles == nil || len(c.Tiles) > LabDashboardLimit {
		return false
	}
	for i, t := range c.Tiles {
		if !labIdentifier.MatchString(t.Key) || t.CardRevision < 1 ||
			t.Width < 16 || t.Width > LabCanvasWidth || t.Height < 10 || t.Height > LabCanvasHeight ||
			t.X < 0 || t.X > LabCanvasWidth-t.Width || t.Y < 0 || t.Y > LabCanvasHeight-t.Height {
			return false
		}
		for _, o := range c.Tiles[:i] {
			if t.Key == o.Key || (t.X < o.X+o.Width && o.X < t.X+t.Width && t.Y < o.Y+o.Height && o.Y < t.Y+t.Height) {
				return false
			}
		}
	}
	return true
}

func readLabCanvas(ctx context.Context, q profileReader) (LabCanvas, error) {
	out := LabCanvas{Tiles: make([]LabCanvasTile, 0)}
	var raw string
	err := q.QueryRowContext(ctx, `SELECT revision,tiles::text FROM workbench_lab.dashboard_canvas WHERE site_id=$1`, syntheticSite).Scan(&out.Revision, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return out, nil
	}
	if err != nil {
		return LabCanvas{}, err
	}
	if out.Revision < 1 || len(raw) > 4096 || json.Unmarshal([]byte(raw), &out.Tiles) != nil || !out.valid() {
		return LabCanvas{}, ErrLabCanvasDefinition
	}
	return out, nil
}

func (l *LabDB) DashboardCanvas(ctx context.Context) (LabCanvas, error) {
	return readLabCanvas(ctx, l.db)
}

func (l *LabDB) SaveDashboardCanvas(ctx context.Context, next LabCanvas) (LabCanvas, error) {
	if !next.valid() || next.Revision == math.MaxInt32 {
		return LabCanvas{}, ErrLabCanvasDefinition
	}
	tx, err := l.lock.BeginTx(ctx, nil)
	if err != nil {
		return LabCanvas{}, err
	}
	defer tx.Rollback()
	prior, err := readLabCanvas(ctx, tx)
	if err != nil {
		return LabCanvas{}, err
	}
	if prior.Revision != next.Revision {
		return LabCanvas{}, ErrLabCanvasRevision
	}
	for _, tile := range next.Tiles {
		var rev int32
		err = tx.QueryRowContext(ctx, `SELECT revision FROM workbench_lab.dashboard_card
   WHERE site_id=$1 AND card_key=$2 FOR SHARE`, syntheticSite, tile.Key).Scan(&rev)
		if errors.Is(err, sql.ErrNoRows) {
			return LabCanvas{}, ErrLabCanvasRevision
		}
		if err != nil {
			return LabCanvas{}, err
		}
		if rev != tile.CardRevision {
			return LabCanvas{}, ErrLabCanvasRevision
		}
	}
	raw, err := json.Marshal(next.Tiles)
	if err != nil {
		return LabCanvas{}, err
	}
	next.Revision++
	r, err := tx.ExecContext(ctx, `INSERT INTO workbench_lab.dashboard_canvas(site_id,revision,tiles)
  VALUES($1,$2,$3::jsonb) ON CONFLICT(site_id) DO UPDATE SET revision=excluded.revision,tiles=excluded.tiles
  WHERE workbench_lab.dashboard_canvas.revision=$4`, syntheticSite, next.Revision, string(raw), prior.Revision)
	if err != nil {
		return LabCanvas{}, err
	}
	n, err := r.RowsAffected()
	if err != nil {
		return LabCanvas{}, err
	}
	if n != 1 {
		return LabCanvas{}, ErrLabCanvasRevision
	}
	if err = tx.Commit(); err != nil {
		return LabCanvas{}, err
	}
	return next, nil
}
