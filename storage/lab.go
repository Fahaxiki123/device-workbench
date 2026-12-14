package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"

	"github.com/Fahaxiki123/device-workbench/mapping"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
)

const syntheticSite = "00000000-0000-4000-8000-000000000001"

type LabDB struct {
	db     *sql.DB
	lock   *sql.Conn
	reader *LabDB
}

type LabReading struct {
	Raw      uint32
	Sequence uint64
	Event
}

func labScope(device uint16) (Scope, string, error) {
	switch device {
	case 101:
		return Scope{syntheticSite, "00000000-0000-4000-8000-000000000101"}, "tcp_v2", nil
	case 202:
		return Scope{syntheticSite, "00000000-0000-4000-8000-000000000202"}, "udp_legacy", nil
	default:
		return Scope{}, "", errors.New("unknown synthetic device")
	}
}

func labConnection(conninfo string) (*pgx.ConnConfig, error) {
	if conninfo == "" {
		return nil, errors.New("missing DW_LAB_POSTGRES connection string")
	}
	cfg, err := pgx.ParseConfig(conninfo)
	if err != nil {
		return nil, errors.New("invalid PostgreSQL lab configuration")
	}
	if cfg.Database != "dw_lab" || cfg.Host != "127.0.0.1" || cfg.Password == "" || cfg.TLSConfig != nil ||
		len(cfg.Fallbacks) != 0 {
		return nil, errors.New("PostgreSQL lab requires a password, IPv4 loopback, database dw_lab and sslmode=disable")
	}
	return cfg, nil
}

// OpenLab is intentionally limited to a disposable PostgreSQL database on
// IPv4 loopback. It accepts only our two built-in profiles. It cannot be used
// as a remote or production connector.
func OpenLab(ctx context.Context, conninfo string, profiles []mapping.Profile) (*LabDB, error) {
	cfg, err := labConnection(conninfo)
	if err != nil {
		return nil, err
	}
	db := stdlib.OpenDB(*cfg)
	db.SetMaxOpenConns(3)
	lock, err := db.Conn(ctx)
	if err != nil {
		db.Close()
		return nil, errors.New("cannot connect to isolated lab database")
	}
	l := &LabDB{db: db, lock: lock}
	if err = l.init(ctx, profiles); err != nil {
		l.Close()
		return nil, err
	}
	return l, nil
}

func (l *LabDB) init(ctx context.Context, profiles []mapping.Profile) error {
	var got bool
	if err := l.lock.QueryRowContext(ctx, "SELECT pg_try_advisory_lock(1180054385, 2)").Scan(&got); err != nil || !got {
		return errors.New("cannot lock PostgreSQL lab; is another instance still running?")
	}
	var owned bool
	if err := l.db.QueryRowContext(ctx, "SELECT to_regclass('workbench_lab.owner') IS NOT NULL").Scan(&owned); err != nil {
		return errors.New("could not check lab database ownership")
	}
	if !owned {
		var foreign bool
		err := l.db.QueryRowContext(ctx, labForeignObjectsSQL).Scan(&foreign)
		if err != nil || foreign {
			return errors.New("refusing to migrate a nonempty database that is not a DeviceWorkbench lab")
		}
		if _, err = l.db.ExecContext(ctx, `CREATE SCHEMA workbench_lab;
			REVOKE ALL ON SCHEMA workbench_lab FROM PUBLIC;
			CREATE TABLE workbench_lab.owner (marker text PRIMARY KEY);
			INSERT INTO workbench_lab.owner VALUES ('`+labOwnerMarker+`')`); err != nil {
			return errors.New("could not initialize PostgreSQL lab marker")
		}
	}
	var marker string
	if err := l.db.QueryRowContext(ctx, "SELECT marker FROM workbench_lab.owner").Scan(&marker); err != nil || marker != labOwnerMarker {
		return errors.New("PostgreSQL lab marker does not match")
	}
	if err := Migrate(ctx, l.db); err != nil {
		return errors.New("PostgreSQL lab schema migration failed")
	}
	if _, err := l.db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS workbench_lab.observation (
		site_id uuid NOT NULL,
		device_id uuid NOT NULL,
		event_id uuid NOT NULL,
		sequence bigint NOT NULL CHECK (sequence > 0),
		raw_value bigint NOT NULL CHECK (raw_value BETWEEN 0 AND 4294967295),
		PRIMARY KEY (site_id,device_id,event_id),
		UNIQUE (site_id,device_id,sequence),
		FOREIGN KEY (site_id,device_id,event_id) REFERENCES workbench.telemetry_event
	)`); err != nil {
		return errors.New("could not create PostgreSQL lab observation table")
	}
	if _, err := l.db.ExecContext(ctx, "INSERT INTO workbench.site VALUES ($1,'Synthetic lab') ON CONFLICT DO NOTHING", syntheticSite); err != nil {
		return errors.New("could not initialize lab site")
	}
	for _, d := range []uint16{101, 202} {
		scope, id, _ := labScope(d)
		if _, err := l.db.ExecContext(ctx, "INSERT INTO workbench.device VALUES ($1,$2,$3) ON CONFLICT DO NOTHING", scope.Site, scope.Device, fmt.Sprintf("Synthetic %d", d)); err != nil {
			return errors.New("could not initialize lab device")
		}
		var p mapping.Profile
		for _, option := range profiles {
			if option.ID == id {
				p = option
				break
			}
		}
		if p.Revision != 1 || p.Check() != nil {
			return errors.New("invalid lab profile")
		}
		data, err := json.Marshal(p)
		if err != nil {
			return err
		}
		var match bool
		err = l.db.QueryRowContext(ctx, `SELECT definition=$3::jsonb FROM workbench.profile_revision
			WHERE site_id=$1 AND profile_key=$2 AND revision=1`, scope.Site, p.ID, string(data)).Scan(&match)
		if errors.Is(err, sql.ErrNoRows) {
			if err = InstallProfile(ctx, l.db, scope.Site, p); err != nil {
				return errors.New("could not install synthetic mapping profile")
			}
		} else if err != nil || !match {
			return errors.New("synthetic profile differs from stored definition")
		}
	}
	if _, err := l.db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS workbench_lab.active_profile (
		site_id uuid NOT NULL,
		profile_key workbench.short_key NOT NULL,
		revision bigint NOT NULL,
		PRIMARY KEY (site_id,profile_key),
		FOREIGN KEY (site_id,profile_key,revision) REFERENCES workbench.profile_revision
	)`); err != nil {
		return errors.New("could not initialize active profile table")
	}
	for _, id := range []string{"tcp_v2", "udp_legacy"} {
		if _, err := l.db.ExecContext(ctx, `INSERT INTO workbench_lab.active_profile
			(site_id,profile_key,revision) VALUES ($1,$2,1) ON CONFLICT DO NOTHING`, syntheticSite, id); err != nil {
			return errors.New("could not initialize active profile pointer")
		}
	}
	if err := l.initDatasets(ctx); err != nil {
		return errors.New("could not initialize synthetic dataset catalog")
	}
	if err := l.initBindings(ctx); err != nil {
		return errors.New("could not initialize synthetic dataset links")
	}
	if err := l.initWireTemplates(ctx); err != nil {
		return errors.New("could not initialize synthetic wire templates")
	}
	if err := l.initDashboard(ctx); err != nil {
		return errors.New("could not initialize synthetic dashboard")
	}
	if err := l.initSiteGrid(ctx); err != nil {
		return errors.New("could not initialize synthetic site grid")
	}
	if err := l.initGeoMap(ctx); err != nil {
		return errors.New("could not initialize synthetic geographic map")
	}
	if err := l.initQueryPresets(ctx); err != nil {
		return errors.New("could not initialize query presets")
	}
	if err := l.initDatasetOrdinals(ctx); err != nil {
		return errors.New("could not initialize dataset pagination")
	}
	return nil
}

func (l *LabDB) Close() {
	if l.reader != nil {
		l.reader.Close()
	}
	if l.lock != nil {
		_ = l.lock.Close()
	}
	_ = l.db.Close()
}

func (l *LabDB) Append(ctx context.Context, device uint16, r LabReading) error {
	scope, profile, err := labScope(device)
	if err != nil || profile != r.Profile || r.Sequence == 0 || r.Sequence > math.MaxInt64 {
		return errors.New("invalid synthetic sample identity")
	}
	return record(ctx, l.lock, scope, r.Event, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO workbench_lab.observation
			(site_id,device_id,event_id,sequence,raw_value) VALUES ($1,$2,$3,$4,$5)`,
			scope.Site, scope.Device, r.ID, int64(r.Sequence), int64(r.Raw))
		if err != nil {
			return err
		}
		return appendDatasetRows(ctx, tx, scope, device, r.Event)
	})
}

func (l *LabDB) Recent(ctx context.Context, device uint16, limit int) ([]LabReading, error) {
	scope, profile, err := labScope(device)
	if err != nil || limit < 1 || limit > 256 {
		return nil, errors.New("invalid synthetic history filter")
	}
	// Limit at event level before joining fields. Each synthetic profile uses
	// one named field today; grouping also preserves all fields in extensions.
	rows, err := l.db.QueryContext(ctx, `
		WITH picked AS (
			SELECT site_id,device_id,event_id,sequence,raw_value
			FROM workbench_lab.observation WHERE site_id=$1 AND device_id=$2
			ORDER BY sequence DESC LIMIT $4
		)
		SELECT e.event_id::text,e.revision,e.received_at,o.sequence,o.raw_value,
			f.field_key::text,f.kind,f.label,f.unit,v.numeric_value,v.boolean_value
		FROM picked o JOIN workbench.telemetry_event e USING (site_id,device_id,event_id)
		JOIN workbench.telemetry_value v USING (site_id,device_id,event_id,profile_key,revision)
		JOIN workbench.profile_field f USING (site_id,profile_key,revision,field_key,kind)
		WHERE e.profile_key=$3
		ORDER BY o.sequence DESC,f.field_key`, scope.Site, scope.Device, profile, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]LabReading, 0, limit)
	for rows.Next() {
		var item LabReading
		var v mapping.Value
		var kind string
		var seq, raw int64
		var n sql.NullFloat64
		var b sql.NullBool
		if err := rows.Scan(&item.ID, &item.Revision, &item.ReceivedAt, &seq, &raw, &v.ID, &kind, &v.Label, &v.Unit, &n, &b); err != nil {
			return nil, err
		}
		item.Profile, item.Sequence, item.Raw = profile, uint64(seq), uint32(raw)
		v.Kind = mapping.Kind(kind)
		if n.Valid {
			v.Number = &n.Float64
		}
		if b.Valid {
			v.Boolean = &b.Bool
		}
		if len(out) == 0 || out[len(out)-1].Sequence != item.Sequence {
			out = append(out, item)
		}
		last := &out[len(out)-1]
		last.Values = append(last.Values, v)
	}
	return out, rows.Err()
}
