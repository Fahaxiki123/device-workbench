package lab

import (
	"context"
	"crypto/rand"
	"fmt"
	"time"

	"github.com/Fahaxiki123/device-workbench/mapping"
	"github.com/Fahaxiki123/device-workbench/storage"
)

// CheckPostgres runs only the read-only owner database setup check.
func CheckPostgres(ctx context.Context, conninfo, key string, checkOperator bool) (storage.LabPreflight, error) {
	if checkOperator {
		if _, err := newOperatorGate(key); err != nil {
			return storage.LabPreflight{}, err
		}
	}
	setup, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	return storage.InspectLab(setup, conninfo)
}

// StartWithPostgres runs the same two-device loopback bench using a disposable
// PostgreSQL database instead of a file or in-memory history.
func StartWithPostgres(ctx context.Context, conninfo string) (*Bench, error) {
	return startPostgres(ctx, conninfo, "", nil, nil)
}

// StartWithPostgresOperator opts in to protected local edits of synthetic
// mappings. This shared key is not general multi-user authentication.
func StartWithPostgresOperator(ctx context.Context, conninfo, key string) (*Bench, error) {
	gate, err := newOperatorGate(key)
	if err != nil {
		return nil, err
	}
	return startPostgres(ctx, conninfo, "", gate, nil)
}

// StartWithPostgresViewers opts into local scoped lab readers in addition to
// the operator. The JSON configuration contains secrets and is never echoed.
func StartWithPostgresViewers(ctx context.Context, conninfo, readerConninfo, key, config string) (*Bench, error) {
	gate, err := newOperatorGate(key)
	if err != nil {
		return nil, err
	}
	readers, err := readViewerConfig(config, gate)
	if err != nil {
		return nil, err
	}
	return startPostgres(ctx, conninfo, readerConninfo, gate, readers)
}

func startPostgres(ctx context.Context, conninfo, readerConninfo string, gate *operatorGate, readers []datasetAccess) (*Bench, error) {
	setup, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var db *storage.LabDB
	var err error
	if len(readers) > 0 {
		db, err = storage.OpenLabWithReader(setup, conninfo, readerConninfo, benchProfiles().List())
	} else {
		db, err = storage.OpenLab(setup, conninfo, benchProfiles().List())
	}
	if err != nil {
		return nil, err
	}
	bench, err := start(ctx, "", db, gate, readers)
	if err != nil {
		db.Close()
	}
	return bench, err
}

func pgInitial(ctx context.Context, pg *storage.LabDB) (observations, error) {
	loaded := emptyObservations()
	for _, d := range []uint16{101, 202} {
		rows, err := pgRecent(ctx, pg, d, 1)
		if err != nil {
			return observations{}, err
		}
		for _, row := range rows {
			loaded.add(row)
		}
	}
	return loaded, nil
}

func pgRecent(ctx context.Context, pg *storage.LabDB, device uint16, limit int) ([]Reading, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	data, err := pg.Recent(ctx, device, limit)
	if err != nil {
		return nil, err
	}
	out := make([]Reading, 0, len(data))
	for _, item := range data {
		out = append(out, Reading{
			Device: device, Route: deviceRoute(device), Value: item.Raw, Samples: item.Sequence, At: item.ReceivedAt.UTC(),
			Projection: mapping.Projection{Profile: item.Profile, Revision: uint64(item.Revision), Values: item.Values},
		})
	}
	return out, nil
}

func eventID() (string, error) {
	var key [16]byte
	if _, err := rand.Read(key[:]); err != nil {
		return "", err
	}
	key[6] = (key[6] & 0x0f) | 0x40
	key[8] = (key[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", key[:4], key[4:6], key[6:8], key[8:10], key[10:]), nil
}
func (b *Bench) persist(row Reading) error {
	if b.pg == nil {
		return b.journal.append(row)
	}
	id, err := eventID()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	return b.pg.Append(ctx, row.Device, storage.LabReading{Raw: row.Value, Sequence: row.Samples,
		Event: storage.Event{ID: id, Profile: row.Projection.Profile, Revision: int64(row.Projection.Revision),
			ReceivedAt: row.At, Values: row.Projection.Values}})
}
