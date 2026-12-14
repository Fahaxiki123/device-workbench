package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"math"

	"github.com/Fahaxiki123/device-workbench/mapping"
)

func labProfile(id string) bool { return id == "tcp_v2" || id == "udp_legacy" }

func scanProfile(row *sql.Row, id string) (mapping.Profile, error) {
	var revision int64
	var raw string
	var p mapping.Profile
	if err := row.Scan(&revision, &raw); err != nil {
		return p, err
	}
	if revision < 1 || len(raw) > 32<<10 || json.Unmarshal([]byte(raw), &p) != nil ||
		p.ID != id || p.Revision != uint64(revision) || p.Check() != nil {
		return mapping.Profile{}, errors.New("invalid stored lab profile")
	}
	return p, nil
}

const activeDefinition = `SELECT a.revision,r.definition::text
	FROM workbench_lab.active_profile a JOIN workbench.profile_revision r USING (site_id,profile_key,revision)
	WHERE a.site_id=$1 AND a.profile_key=$2`

func (l *LabDB) ActiveProfiles(ctx context.Context) ([]mapping.Profile, error) {
	out := make([]mapping.Profile, 0, 2)
	for _, id := range []string{"tcp_v2", "udp_legacy"} {
		p, err := scanProfile(l.db.QueryRowContext(ctx, activeDefinition, syntheticSite, id), id)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, nil
}

// SaveProfile installs the immutable revision and advances the active pointer
// atomically, using the writer session holding the exclusive lab lock.
func (l *LabDB) SaveProfile(ctx context.Context, next mapping.Profile, expect uint64) error {
	if !labProfile(next.ID) || next.Check() != nil || next.Revision == 0 || next.Revision > math.MaxInt64 {
		return mapping.ErrProfile
	}
	tx, err := l.lock.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	old, err := scanProfile(tx.QueryRowContext(ctx, activeDefinition+" FOR UPDATE OF a", syntheticSite, next.ID), next.ID)
	if err != nil {
		return err
	}
	if old.Revision != expect {
		return mapping.ErrConflict
	}
	if err = mapping.CheckUpdate(old, next); err != nil {
		return err
	}
	if err = installProfile(ctx, tx, syntheticSite, next); err != nil {
		return err
	}
	changed, err := tx.ExecContext(ctx, `UPDATE workbench_lab.active_profile SET revision=$3
		WHERE site_id=$1 AND profile_key=$2 AND revision=$4`, syntheticSite, next.ID, int64(next.Revision), int64(expect))
	if err != nil {
		return err
	}
	n, err := changed.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return mapping.ErrConflict
	}
	return tx.Commit()
}
