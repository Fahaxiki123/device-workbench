package storage

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"

	"github.com/jackc/pgx/v5/stdlib"
)

const labOwnerMarker = "deviceworkbench-loopback-only-v1"
const labForeignObjectsSQL = `SELECT EXISTS (
	SELECT 1 FROM pg_catalog.pg_namespace WHERE nspname NOT IN ('public','information_schema')
		AND left(nspname,3)<>'pg_'
	UNION ALL SELECT 1 FROM pg_catalog.pg_class c JOIN pg_catalog.pg_namespace n ON c.relnamespace=n.oid
		WHERE n.nspname='public')`

type LabPreflight struct {
	Database        string `json:"database"`
	Setup           string `json:"setup"`
	PostgresMajor   int    `json:"postgresMajor"`
	RuntimeVerified bool   `json:"runtimeVerified"`
}

// InspectLab is a bounded, read-only diagnostic. It owns no sockets other
// than its PostgreSQL connection, creates no database objects and never
// reveals conninfo, database records, errors from pgx or credentials.
func InspectLab(ctx context.Context, conninfo string) (LabPreflight, error) {
	var out LabPreflight
	cfg, err := labConnection(conninfo)
	if err != nil {
		return out, err
	}
	for key := range cfg.RuntimeParams {
		switch key {
		case "application_name", "client_encoding", "search_path", "timezone", "TimeZone":
		default:
			return out, errors.New("unsupported server settings in preflight connection")
		}
	}
	cfg.RuntimeParams["search_path"] = "pg_catalog"
	db := stdlib.OpenDB(*cfg)
	defer db.Close()
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(0)
	tx, err := db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return out, errors.New("cannot connect to isolated lab database")
	}
	defer tx.Rollback()
	out.Database = "reachable"
	var version int
	var writable, busy, owned bool
	err = tx.QueryRowContext(ctx, `SELECT current_setting('server_version_num')::int,
	  has_database_privilege(current_database(),'CREATE'),
	  EXISTS (SELECT 1 FROM pg_locks WHERE locktype='advisory' AND database=
	    (SELECT oid FROM pg_database WHERE datname=current_database()) AND
	    classid=1180054385::oid AND objid=2::oid AND objsubid=2 AND granted),
	  to_regclass('workbench_lab.owner') IS NOT NULL`).Scan(&version, &writable, &busy, &owned)
	if err != nil {
		return out, errors.New("could not inspect lab database catalog")
	}
	out.PostgresMajor = version / 10000
	switch {
	case out.PostgresMajor != 16:
		return out, errors.New("this preflight expects PostgreSQL 16")
	case busy:
		return out, errors.New("another DeviceWorkbench instance is using the lab database")
	case !owned:
		var foreign bool
		if err = tx.QueryRowContext(ctx, labForeignObjectsSQL).Scan(&foreign); err != nil || foreign {
			return out, errors.New("refusing a nonempty database that is not a DeviceWorkbench lab")
		}
		if !writable {
			return out, errors.New("lab account cannot create its initial schema")
		}
		out.Setup = "empty_not_initialized"
	default:
		var marker string
		if err = tx.QueryRowContext(ctx, "SELECT marker FROM workbench_lab.owner LIMIT 2").Scan(&marker); err != nil || marker != labOwnerMarker {
			return out, errors.New("PostgreSQL lab marker does not match")
		}
		var count int
		if err = tx.QueryRowContext(ctx, "SELECT count(*) FROM (SELECT 1 FROM workbench_lab.owner LIMIT 2) AS owner_rows").Scan(&count); err != nil || count != 1 {
			return out, errors.New("PostgreSQL lab marker does not match")
		}
		var n int
		var recorded sql.NullString
		checksum := sha256.Sum256([]byte(schema001))
		if err = tx.QueryRowContext(ctx, "SELECT count(*),max(sha256) FILTER(WHERE version=$1) FROM workbench_deploy.schema_migration",
			migration001).Scan(&n, &recorded); err != nil || n != 1 || !recorded.Valid || recorded.String != hex.EncodeToString(checksum[:]) {
			return out, errors.New("lab migration version or checksum does not match this build")
		}
		var complete bool
		err = tx.QueryRowContext(ctx, `SELECT
		  to_regclass('workbench.telemetry_event') IS NOT NULL AND
		  to_regclass('workbench.telemetry_value') IS NOT NULL AND
		  to_regclass('workbench_lab.observation') IS NOT NULL AND
		  to_regclass('workbench_lab.dataset') IS NOT NULL AND
		  to_regclass('workbench_lab.dataset_binding') IS NOT NULL AND
		  to_regclass('workbench_lab.wire_template') IS NOT NULL AND
		  to_regclass('workbench_lab.dashboard_layout') IS NOT NULL AND
		  to_regclass('workbench_lab.dashboard_canvas') IS NOT NULL AND
		  to_regclass('workbench_lab.site_grid') IS NOT NULL AND
		  to_regclass('workbench_lab.geo_map') IS NOT NULL AND
		  to_regclass('workbench_lab.query_preset') IS NOT NULL`).Scan(&complete)
		if err != nil {
			return out, errors.New("could not inspect installed lab tables")
		}
		if !complete {
			return out, errors.New("lab marker exists but expected tables are missing; back up before upgrade or repair")
		}
		out.Setup = "recognized_schema"
	}
	if err = tx.Commit(); err != nil {
		return out, errors.New("preflight did not complete")
	}
	return out, nil
}
