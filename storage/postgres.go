// Package storage owns the normalized PostgreSQL telemetry store.
// Callers must resolve authenticated tenant/site scope before calling it;
// these methods do not authorize the caller.
package storage

import (
	"context"
	"crypto/sha256"
	"database/sql"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/Fahaxiki123/device-workbench/mapping"
)

//go:embed migrations/001_telemetry.sql
var schema001 string

const migration001 = 1

// Migrate applies the audited schema in the same transaction as its migration
// record. Concurrent starters serialize; a mismatch fails closed.
func Migrate(ctx context.Context, db *sql.DB) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, "SELECT pg_advisory_xact_lock(1180054385, 1)"); err != nil {
		return err
	}
	for _, sql := range []string{
		"CREATE SCHEMA IF NOT EXISTS workbench_deploy",
		"REVOKE ALL ON SCHEMA workbench_deploy FROM PUBLIC",
		"CREATE TABLE IF NOT EXISTS workbench_deploy.schema_migration (version integer PRIMARY KEY, sha256 text NOT NULL)",
	} {
		if _, err = tx.ExecContext(ctx, sql); err != nil {
			return err
		}
	}
	var newest sql.NullInt32
	if err = tx.QueryRowContext(ctx, "SELECT MAX(version) FROM workbench_deploy.schema_migration").Scan(&newest); err != nil {
		return err
	}
	if newest.Valid && newest.Int32 != migration001 {
		return errors.New("database migration version does not match this build")
	}
	hash := sha256.Sum256([]byte(schema001))
	expected := hex.EncodeToString(hash[:])
	var found string
	err = tx.QueryRowContext(ctx, "SELECT sha256 FROM workbench_deploy.schema_migration WHERE version=$1", migration001).Scan(&found)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		if _, err = tx.ExecContext(ctx, schema001); err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, "INSERT INTO workbench_deploy.schema_migration VALUES ($1,$2)", migration001, expected); err != nil {
			return err
		}
	case err != nil:
		return err
	case found != expected:
		return errors.New("migration checksum does not match this build")
	}
	return tx.Commit()
}

// InstallProfile stores one new, immutable revision. Mapping revision
// compare-and-swap for the editable configurator is a separate layer.
func InstallProfile(ctx context.Context, db *sql.DB, site string, p mapping.Profile) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = installProfile(ctx, tx, site, p); err != nil {
		return err
	}
	return tx.Commit()
}

func installProfile(ctx context.Context, tx *sql.Tx, site string, p mapping.Profile) error {
	if err := p.Check(); err != nil {
		return err
	}
	if p.Revision > math.MaxInt64 {
		return errors.New("revision exceeds PostgreSQL bigint")
	}
	definition, err := json.Marshal(p)
	if err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO workbench.profile_revision
		(site_id,profile_key,revision,definition) VALUES ($1,$2,$3,$4::jsonb)`, site, p.ID, int64(p.Revision), string(definition)); err != nil {
		return err
	}
	for _, f := range p.Fields {
		if _, err = tx.ExecContext(ctx, `INSERT INTO workbench.profile_field
			(site_id,profile_key,revision,field_key,kind,label,unit) VALUES ($1,$2,$3,$4,$5,$6,$7)`,
			site, p.ID, int64(p.Revision), f.ID, string(f.Kind), f.Label, f.Unit); err != nil {
			return err
		}
	}
	return nil
}

type Scope struct {
	Site, Device string
}

type Event struct {
	ID, Profile string
	Revision    int64
	ReceivedAt  time.Time
	Values      []mapping.Value
}

// Record inserts an observation and all its actual samples atomically. A
// duplicate ingestion ID is an error, never silently treated as another sample.
func Record(ctx context.Context, db *sql.DB, scope Scope, e Event) error {
	return record(ctx, db, scope, e, nil)
}

type txStarter interface {
	BeginTx(context.Context, *sql.TxOptions) (*sql.Tx, error)
}

func record(ctx context.Context, db txStarter, scope Scope, e Event, after func(*sql.Tx) error) error {
	if e.ReceivedAt.IsZero() || e.Revision < 1 || len(e.Values) == 0 || len(e.Values) > mapping.MaxFields {
		return errors.New("invalid observation")
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, `INSERT INTO workbench.telemetry_event
		(site_id, device_id, event_id, profile_key, revision, received_at)
		VALUES ($1,$2,$3,$4,$5,$6)`, scope.Site, scope.Device, e.ID, e.Profile, e.Revision, e.ReceivedAt); err != nil {
		return err
	}
	for _, v := range e.Values {
		if _, err = tx.ExecContext(ctx, `INSERT INTO workbench.telemetry_value
			(site_id,device_id,event_id,profile_key,revision,field_key,kind,numeric_value,boolean_value)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)`,
			scope.Site, scope.Device, e.ID, e.Profile, e.Revision, v.ID, string(v.Kind), v.Number, v.Boolean); err != nil {
			return err
		}
	}
	if after != nil {
		if err := after(tx); err != nil {
			return err
		}
	}
	return tx.Commit()
}

type Sample struct {
	Event, Profile string
	Revision       int64
	ReceivedAt     time.Time
	Value          mapping.Value
}

// RecentField returns actual samples for one field on one scoped terminal.
// The explicit scope is required and the parameterized query cannot escape it.
func RecentField(ctx context.Context, db *sql.DB, scope Scope, profile, field string, limit int) ([]Sample, error) {
	if limit < 1 || limit > 256 {
		return nil, fmt.Errorf("limit must be 1–256")
	}
	rows, err := db.QueryContext(ctx, `
		SELECT e.event_id::text,e.profile_key::text,e.revision,e.received_at,
		       v.kind,v.numeric_value,v.boolean_value,f.label,f.unit
		FROM workbench.telemetry_event e
		JOIN workbench.telemetry_value v USING (site_id,device_id,event_id,profile_key,revision)
		JOIN workbench.profile_field f USING (site_id,profile_key,revision,field_key,kind)
		WHERE e.site_id=$1 AND e.device_id=$2 AND e.profile_key=$3 AND v.field_key=$4
		ORDER BY e.received_at DESC,e.event_id DESC LIMIT $5`,
		scope.Site, scope.Device, profile, field, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]Sample, 0, limit)
	for rows.Next() {
		var s Sample
		var k string
		var n sql.NullFloat64
		var b sql.NullBool
		s.Value.ID = field
		if err = rows.Scan(&s.Event, &s.Profile, &s.Revision, &s.ReceivedAt,
			&k, &n, &b, &s.Value.Label, &s.Value.Unit); err != nil {
			return nil, err
		}
		s.Value.Kind = mapping.Kind(k)
		if n.Valid {
			s.Value.Number = &n.Float64
		}
		if b.Valid {
			s.Value.Boolean = &b.Bool
		}
		out = append(out, s)
	}
	return out, rows.Err()
}
