package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"math"
)

type LabCardPlacement struct {
	Key   string `json:"key"`
	Width int    `json:"width"`
}

type LabDashboardLayout struct {
	Revision int32              `json:"revision"`
	Cards    []LabCardPlacement `json:"cards"`
}

func (l LabDashboardLayout) valid() bool {
	if l.Revision < 0 || len(l.Cards) > LabDashboardLimit || l.Cards == nil {
		return false
	}
	seen := make(map[string]bool, len(l.Cards))
	for _, card := range l.Cards {
		if !labIdentifier.MatchString(card.Key) || seen[card.Key] || (card.Width != 1 && card.Width != 2) {
			return false
		}
		seen[card.Key] = true
	}
	return true
}

func dashboardLayout(ctx context.Context, db profileReader, keys []string) (LabDashboardLayout, error) {
	out := LabDashboardLayout{Cards: make([]LabCardPlacement, 0, LabDashboardLimit)}
	var raw string
	err := db.QueryRowContext(ctx, `SELECT revision, placements::text FROM workbench_lab.dashboard_layout WHERE site_id=$1`, syntheticSite).Scan(&out.Revision, &raw)
	switch {
	case errors.Is(err, sql.ErrNoRows):
	case err != nil:
		return out, err
	default:
		if out.Revision < 1 || len(raw) > 2048 || json.Unmarshal([]byte(raw), &out.Cards) != nil || !out.valid() {
			return out, ErrDashboardDefinition
		}
	}
	remaining := make(map[string]bool, len(keys))
	for _, key := range keys {
		remaining[key] = true
	}
	for _, placement := range out.Cards {
		if !remaining[placement.Key] {
			return out, ErrDashboardRevision
		}
		delete(remaining, placement.Key)
	}
	for _, key := range keys {
		if remaining[key] {
			out.Cards = append(out.Cards, LabCardPlacement{Key: key, Width: 1})
		}
	}
	return out, nil
}

func (l *LabDB) DashboardLayout(ctx context.Context, values []LabDashboardValue) (LabDashboardLayout, error) {
	keys := make([]string, 0, len(values))
	for _, v := range values {
		keys = append(keys, v.Card.Key)
	}
	return dashboardLayout(ctx, l.db, keys)
}

func (l *LabDB) SaveDashboardLayout(ctx context.Context, next LabDashboardLayout) (LabDashboardLayout, error) {
	if !next.valid() || next.Revision == math.MaxInt32 {
		return LabDashboardLayout{}, ErrDashboardDefinition
	}
	tx, err := l.lock.BeginTx(ctx, nil)
	if err != nil {
		return LabDashboardLayout{}, err
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, `SELECT card_key FROM workbench_lab.dashboard_card
		WHERE site_id=$1 ORDER BY card_key LIMIT $2`, syntheticSite, LabDashboardLimit+1)
	if err != nil {
		return LabDashboardLayout{}, err
	}
	keys := make([]string, 0, LabDashboardLimit)
	for rows.Next() {
		var key string
		if err = rows.Scan(&key); err != nil {
			rows.Close()
			return LabDashboardLayout{}, err
		}
		keys = append(keys, key)
	}
	if err = rows.Err(); err != nil {
		rows.Close()
		return LabDashboardLayout{}, err
	}
	if err = rows.Close(); err != nil {
		return LabDashboardLayout{}, err
	}
	if len(keys) > LabDashboardLimit {
		return LabDashboardLayout{}, ErrDashboardDefinition
	}
	current, err := dashboardLayout(ctx, tx, keys)
	if err != nil {
		return LabDashboardLayout{}, err
	}
	if len(keys) == 0 || len(keys) != len(next.Cards) || current.Revision != next.Revision {
		return LabDashboardLayout{}, ErrDashboardRevision
	}
	exists := make(map[string]bool, len(keys))
	for _, key := range keys {
		exists[key] = true
	}
	for _, p := range next.Cards {
		if !exists[p.Key] {
			return LabDashboardLayout{}, ErrDashboardRevision
		}
	}
	raw, err := json.Marshal(next.Cards)
	if err != nil {
		return LabDashboardLayout{}, err
	}
	next.Revision++
	result, err := tx.ExecContext(ctx, `INSERT INTO workbench_lab.dashboard_layout(site_id,revision,placements)
		VALUES ($1,$2,$3::jsonb) ON CONFLICT (site_id) DO UPDATE
		SET revision=excluded.revision,placements=excluded.placements
		WHERE workbench_lab.dashboard_layout.revision=$4`, syntheticSite, next.Revision, string(raw), current.Revision)
	if err != nil {
		return LabDashboardLayout{}, err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return LabDashboardLayout{}, err
	}
	if count != 1 {
		return LabDashboardLayout{}, ErrDashboardRevision
	}
	if err = tx.Commit(); err != nil {
		return LabDashboardLayout{}, err
	}
	return next, nil
}
