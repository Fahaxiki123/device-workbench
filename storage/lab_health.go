package storage

import (
	"context"
	"database/sql"
	"strings"
)

func (l *LabDB) LabConnectionAvailable(ctx context.Context) bool {
	return l.db.PingContext(ctx) == nil
}

// ProbeLabViewer checks the scoped reader's actual relation and columns. It
// scans no history and never uses the owner pool or performs installation.
func (l *LabDB) ProbeLabViewer(ctx context.Context, q LabQuery) bool {
	if l.reader == nil || q.Device == 0 || q.check() != nil {
		return false
	}
	tx, err := l.reader.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return false
	}
	defer tx.Rollback()
	if checkDatasetDevice(ctx, tx, q.Device) != nil {
		return false
	}
	id, _, dataset, err := scopedQueryDataset(ctx, tx, q.Dataset)
	if err != nil {
		return false
	}
	cols := []string{"dw_row_no", "dw_site_id", "dw_device_id", "dw_received_at"}
	for _, column := range dataset.Columns {
		cols = append(cols, "field_"+column.Key)
	}
	rows, err := tx.QueryContext(ctx, "SELECT "+strings.Join(cols, ",")+" FROM "+labDatasetRelation(id)+" LIMIT 0")
	if err != nil || rows.Close() != nil {
		return false
	}
	return tx.Commit() == nil
}
