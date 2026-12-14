package storage

import (
	"context"
	"errors"

	"github.com/Fahaxiki123/device-workbench/mapping"
	"github.com/jackc/pgx/v5/stdlib"
)

// DatasetReadStore is deliberately limited to the snapshot read surface.
type DatasetReadStore interface {
	QueryDataset(context.Context, LabQuery, *int64, int32, int64, int, bool) (LabDatasetPage, error)
	SummarizeDataset(context.Context, LabQuery, int64, int32, string) (LabSummary, error)
	TrendDataset(context.Context, LabQuery, int64, int32, string) (LabTrend, error)
}

func (l *LabDB) DatasetReader(scoped bool) DatasetReadStore {
	if scoped {
		// A scoped handler can never fall back to the owner connection.
		if l.reader == nil {
			return unavailableDatasetReader{}
		}
		return l.reader
	}
	return l
}

type unavailableDatasetReader struct{}

var errLabReaderUnavailable = errors.New("isolated lab reader unavailable")

func (unavailableDatasetReader) QueryDataset(context.Context, LabQuery, *int64, int32, int64, int, bool) (LabDatasetPage, error) {
	return LabDatasetPage{}, errLabReaderUnavailable
}
func (unavailableDatasetReader) SummarizeDataset(context.Context, LabQuery, int64, int32, string) (LabSummary, error) {
	return LabSummary{}, errLabReaderUnavailable
}
func (unavailableDatasetReader) TrendDataset(context.Context, LabQuery, int64, int32, string) (LabTrend, error) {
	return LabTrend{}, errLabReaderUnavailable
}

// OpenLabWithReader does not grant permissions. The database owner provisions an
// unprivileged login separately. Both connections must use the same isolated
// IPv4-lab endpoint; the reader never runs startup/migration or insert code.
func OpenLabWithReader(ctx context.Context, ownerDSN, readerDSN string, profiles []mapping.Profile) (*LabDB, error) {
	owner, err := labConnection(ownerDSN)
	if err != nil {
		return nil, err
	}
	reader, err := labConnection(readerDSN)
	if err != nil || reader.User == "" || reader.User == owner.User || reader.Port != owner.Port {
		return nil, errors.New("scoped viewers require a different PostgreSQL role on the same lab endpoint")
	}
	// Do not let DSN startup parameters silently switch the authenticated role.
	if _, ok := reader.RuntimeParams["role"]; ok {
		return nil, errors.New("reader connection must not set role at startup")
	}
	reader.RuntimeParams["search_path"] = "pg_catalog"
	pool := stdlib.OpenDB(*reader)
	pool.SetMaxOpenConns(3)
	var identity string
	var restricted bool
	err = pool.QueryRowContext(ctx, `
		SELECT current_user::text,
			NOT (r.rolsuper OR r.rolcreatedb OR r.rolcreaterole OR r.rolreplication OR r.rolbypassrls)
			AND session_user = current_user
			AND NOT EXISTS (SELECT 1 FROM pg_auth_members m WHERE m.member = r.oid)
			AND NOT has_database_privilege(current_database(), 'CREATE')
			AND NOT EXISTS (SELECT 1 FROM pg_namespace n
				WHERE n.nspname NOT LIKE 'pg_temp_%'
				AND has_schema_privilege(n.oid, 'CREATE'))
			AND NOT EXISTS (SELECT 1 FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
				WHERE n.nspname IN ('workbench_lab','workbench_lab_data','workbench')
				AND c.relkind IN ('r','p','v','m','f')
				AND (c.relowner = r.oid OR has_table_privilege(c.oid,'INSERT,UPDATE,DELETE,TRUNCATE,TRIGGER')
					OR has_any_column_privilege(c.oid,'INSERT,UPDATE,REFERENCES')))
		FROM pg_roles r WHERE r.rolname = current_user`).Scan(&identity, &restricted)
	if err != nil || identity != reader.User || !restricted {
		pool.Close()
		return nil, errors.New("PostgreSQL lab reader cannot connect or has excessive privileges")
	}
	l, err := OpenLab(ctx, ownerDSN, profiles)
	if err != nil {
		pool.Close()
		return nil, err
	}
	l.reader = &LabDB{db: pool}
	return l, nil
}
