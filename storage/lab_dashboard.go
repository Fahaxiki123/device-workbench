package storage

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"time"
)

const LabDashboardLimit = 6

var (
	ErrDashboardDefinition = errors.New("invalid lab dashboard settings")
	ErrDashboardRevision   = errors.New("dashboard card version changed")
	ErrDashboardLimit      = errors.New("too many saved lab dashboard cards")
)

type LabDashboardCard struct {
	Key      string `json:"key"`
	Label    string `json:"label"`
	Dataset  string `json:"dataset"`
	Column   string `json:"column"`
	Device   uint16 `json:"device"`
	Minutes  int    `json:"minutes"`
	Metric   string `json:"metric"`
	Revision int32  `json:"revision"`
}

func (c LabDashboardCard) valid() bool {
	if !labIdentifier.MatchString(c.Key) || !cleanLabLabel(c.Label) || !labIdentifier.MatchString(c.Dataset) ||
		!labIdentifier.MatchString(c.Column) || c.Revision < 0 {
		return false
	}
	switch c.Metric {
	case "mean", "minimum", "maximum", "samples":
	default:
		return false
	}
	switch c.Minutes {
	case 0, 15, 60, 1440:
		return true
	default:
		return false
	}
}

func (l *LabDB) initDashboard(ctx context.Context) error {
	tx, err := l.lock.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	_, err = tx.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS workbench_lab.dashboard_card (
		site_id uuid NOT NULL REFERENCES workbench.site,
		card_key workbench.short_key NOT NULL,
		label varchar(80) NOT NULL,
		dataset_key workbench.short_key NOT NULL,
		column_key workbench.short_key NOT NULL,
		device_code integer NOT NULL CONSTRAINT dashboard_device_range CHECK (device_code BETWEEN 0 AND 65535),
		minutes integer NOT NULL CHECK (minutes IN (0,15,60,1440)),
		metric text NOT NULL CHECK (metric IN ('mean','minimum','maximum','samples')),
		revision integer NOT NULL CHECK (revision > 0),
		PRIMARY KEY (site_id,card_key),
		FOREIGN KEY (site_id,dataset_key) REFERENCES workbench_lab.dataset
	)`)
	if err != nil {
		return err
	}
	// Version 1 restricted this owned lab table to its two built-in codes.
	// Install the wider type check before removing the old one, in one
	// transaction. Existing configs are never reset or rewritten.
	var legacy, ranges bool
	if err = tx.QueryRowContext(ctx, `SELECT
		COALESCE(bool_or(conname='dashboard_card_device_code_check'),false),
		COALESCE(bool_or(conname='dashboard_device_range'),false)
		FROM pg_constraint WHERE conrelid='workbench_lab.dashboard_card'::regclass AND contype='c'`).Scan(&legacy, &ranges); err != nil {
		return err
	}
	if !ranges {
		if !legacy {
			return ErrDashboardDefinition
		}
		if _, err = tx.ExecContext(ctx, `ALTER TABLE workbench_lab.dashboard_card
			ADD CONSTRAINT dashboard_device_range CHECK (device_code BETWEEN 0 AND 65535)`); err != nil {
			return err
		}
	}
	if legacy {
		if _, err = tx.ExecContext(ctx, `ALTER TABLE workbench_lab.dashboard_card
			DROP CONSTRAINT dashboard_card_device_code_check`); err != nil {
			return err
		}
	}
	_, err = tx.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS workbench_lab.dashboard_layout (
		site_id uuid PRIMARY KEY REFERENCES workbench.site,
		revision integer NOT NULL CHECK (revision > 0),
		placements jsonb NOT NULL CHECK (jsonb_typeof(placements) = 'array'
			AND jsonb_array_length(placements) BETWEEN 1 AND 6)
	);
	CREATE TABLE IF NOT EXISTS workbench_lab.dashboard_canvas (
		site_id uuid PRIMARY KEY REFERENCES workbench.site,
		revision integer NOT NULL CHECK (revision>0),
		tiles jsonb NOT NULL CHECK (jsonb_typeof(tiles)='array'
			AND jsonb_array_length(tiles)<=6 AND octet_length(tiles::text)<=4096)
	)`)
	if err != nil {
		return err
	}
	return tx.Commit()
}

func (l *LabDB) DashboardCards(ctx context.Context) ([]LabDashboardCard, error) {
	rows, err := l.db.QueryContext(ctx, `SELECT card_key,label,dataset_key,column_key,device_code,minutes,metric,revision
		FROM workbench_lab.dashboard_card WHERE site_id=$1 ORDER BY card_key LIMIT $2`, syntheticSite, LabDashboardLimit+1)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]LabDashboardCard, 0, LabDashboardLimit)
	for rows.Next() {
		var c LabDashboardCard
		if err = rows.Scan(&c.Key, &c.Label, &c.Dataset, &c.Column, &c.Device, &c.Minutes, &c.Metric, &c.Revision); err != nil {
			return nil, err
		}
		if !c.valid() || c.Revision < 1 || len(out) >= LabDashboardLimit {
			return nil, ErrDashboardDefinition
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (l *LabDB) SaveDashboardCard(ctx context.Context, c LabDashboardCard) (LabDashboardCard, error) {
	if !c.valid() || c.Revision == math.MaxInt32 {
		return LabDashboardCard{}, ErrDashboardDefinition
	}
	tx, err := l.lock.BeginTx(ctx, nil)
	if err != nil {
		return LabDashboardCard{}, err
	}
	defer tx.Rollback()
	if err = checkDatasetDevice(ctx, tx, c.Device); err != nil {
		if errors.Is(err, ErrQueryFilter) {
			return LabDashboardCard{}, ErrDashboardDefinition
		}
		return LabDashboardCard{}, err
	}
	_, _, d, err := scopedQueryDataset(ctx, tx, c.Dataset)
	if err != nil {
		return LabDashboardCard{}, err
	}
	found := false
	for _, col := range d.Columns {
		if col.Key == c.Column && col.Kind == "number" {
			found = true
			break
		}
	}
	if !found {
		return LabDashboardCard{}, ErrDashboardDefinition
	}
	var current int32
	err = tx.QueryRowContext(ctx, `SELECT revision FROM workbench_lab.dashboard_card
		WHERE site_id=$1 AND card_key=$2 FOR UPDATE`, syntheticSite, c.Key).Scan(&current)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		if c.Revision != 0 {
			return LabDashboardCard{}, ErrDashboardRevision
		}
		var count int
		if err = tx.QueryRowContext(ctx, "SELECT count(*) FROM workbench_lab.dashboard_card WHERE site_id=$1", syntheticSite).Scan(&count); err != nil {
			return LabDashboardCard{}, err
		}
		if count >= LabDashboardLimit {
			return LabDashboardCard{}, ErrDashboardLimit
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO workbench_lab.dashboard_card
		(site_id,card_key,label,dataset_key,column_key,device_code,minutes,metric,revision)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,1)`, syntheticSite, c.Key, c.Label, c.Dataset, c.Column, c.Device, c.Minutes, c.Metric)
	case err != nil:
		return LabDashboardCard{}, err
	case current != c.Revision:
		return LabDashboardCard{}, ErrDashboardRevision
	default:
		_, err = tx.ExecContext(ctx, `UPDATE workbench_lab.dashboard_card SET label=$3,dataset_key=$4,column_key=$5,
		device_code=$6,minutes=$7,metric=$8,revision=revision+1 WHERE site_id=$1 AND card_key=$2`,
			syntheticSite, c.Key, c.Label, c.Dataset, c.Column, c.Device, c.Minutes, c.Metric)
	}
	if err != nil {
		return LabDashboardCard{}, err
	}
	if err = tx.Commit(); err != nil {
		return LabDashboardCard{}, err
	}
	c.Revision++
	return c, nil
}

type LabDashboardValue struct {
	Card    LabDashboardCard `json:"card"`
	Value   *float64         `json:"value"`
	Samples *int64           `json:"samples"`
	State   string           `json:"state"`
}

// Each card gets a consistent database snapshot at refresh. Different cards
// share the host's time cutoff, not an atomic cross-table snapshot.
func (l *LabDB) DashboardValues(ctx context.Context, at time.Time) ([]LabDashboardValue, error) {
	configs, err := l.DashboardCards(ctx)
	if err != nil {
		return nil, err
	}
	result := make([]LabDashboardValue, 0, len(configs))
	for _, c := range configs {
		q := LabQuery{Dataset: c.Dataset, Device: c.Device, To: at}
		if c.Minutes > 0 {
			q.From = at.Add(-time.Duration(c.Minutes) * time.Minute)
		}
		v := LabDashboardValue{Card: c}
		m, err := l.summarizeDataset(ctx, q, nil, 0, c.Column)
		switch {
		case errors.Is(err, ErrSummaryLimit):
			v.State = "limit"
		case err != nil:
			v.State = "unavailable"
		default:
			v.Samples = &m.Total.Samples
			if m.Total.Samples == 0 {
				v.State = "empty"
				break
			}
			v.State = "ready"
			switch c.Metric {
			case "mean":
				v.Value = m.Total.Mean
			case "minimum":
				v.Value = m.Total.Minimum
			case "maximum":
				v.Value = m.Total.Maximum
			case "samples":
				actual := float64(m.Total.Samples)
				v.Value = &actual
			}
		}
		result = append(result, v)
	}
	return result, nil
}
