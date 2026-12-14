package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/Fahaxiki123/device-workbench/mapping"
	"github.com/Fahaxiki123/device-workbench/protocol"
)

// WireIngest binds a committed template to one isolated synthetic device.
// Only validated frames are converted to values. No command path exists here.
type WireIngest struct {
	lab     *LabDB
	scope   Scope
	address uint16
	codec   *protocol.Codec
	profile mapping.Profile
}

var ErrWireFrame = errors.New("synthetic frame did not match the committed template")
var errWireNotFound = errors.New("requested committed synthetic template or layout is absent")

func (l *LabDB) PrepareWireUDP(ctx context.Context, address uint16) (*WireIngest, error) {
	return l.prepareWire(ctx, address, "legacy")
}
func (l *LabDB) PrepareWireTCP(ctx context.Context, address uint16) (*WireIngest, error) {
	return l.prepareWire(ctx, address, "v2")
}
func (l *LabDB) prepareWire(ctx context.Context, address uint16, layout string) (*WireIngest, error) {
	if address == 0 || address == 101 || address == 202 {
		return nil, errWireNotFound
	}
	tx, err := l.lock.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var raw string
	var rev int64
	err = tx.QueryRowContext(ctx, `SELECT definition::text,revision FROM workbench_lab.wire_template
		WHERE site_id=$1 AND address=$2`, syntheticSite, address).Scan(&raw, &rev)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errWireNotFound
	}
	if err != nil {
		return nil, err
	}
	var draft mapping.WireTemplate
	if len(raw) > 16<<10 || rev != 1 || json.Unmarshal([]byte(raw), &draft) != nil ||
		draft.Address != address || draft.Layout != layout {
		return nil, errWireNotFound
	}
	codec, profile, err := draft.Compile(fmt.Sprintf("wire_%d", address), uint64(rev))
	if err != nil {
		return nil, err
	}
	scope, _, err := datasetScope(address)
	if err != nil {
		return nil, err
	}
	if _, err = tx.ExecContext(ctx, "INSERT INTO workbench.device(site_id,device_id,label) VALUES ($1,$2,$3) ON CONFLICT DO NOTHING",
		scope.Site, scope.Device, fmt.Sprintf("Synthetic wire %d", address)); err != nil {
		return nil, err
	}
	encoded, err := json.Marshal(profile)
	if err != nil {
		return nil, err
	}
	var same bool
	err = tx.QueryRowContext(ctx, `SELECT definition=$4::jsonb FROM workbench.profile_revision
		WHERE site_id=$1 AND profile_key=$2 AND revision=$3`, scope.Site, profile.ID, rev, string(encoded)).Scan(&same)
	if errors.Is(err, sql.ErrNoRows) {
		if err = installProfile(ctx, tx, scope.Site, profile); err != nil {
			return nil, err
		}
	} else if err != nil {
		return nil, err
	} else if !same {
		return nil, errors.New("stored synthetic wire profile does not match")
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	return &WireIngest{lab: l, scope: scope, address: address, codec: codec, profile: profile}, nil
}

// AppendDatagram reuses the validated raw codec, then atomically inserts the
// normalized observation and all of its fields. Received frames are not commands.
func (i *WireIngest) AppendDatagram(ctx context.Context, packet []byte, event Event) error {
	if len(packet) > protocol.MaxFrame {
		return ErrWireFrame
	}
	frame, err := i.codec.DecodeDatagram(packet)
	if err != nil {
		return ErrWireFrame
	}
	return i.appendFrame(ctx, frame, event)
}

// AcceptsSample checks one exact synthetic telemetry packet without reading or
// writing the database. The listener still validates it independently.
func (i *WireIngest) AcceptsSample(packet []byte) bool {
	if len(packet) > protocol.MaxFrame {
		return false
	}
	frame, err := i.codec.DecodeDatagram(packet)
	if err != nil {
		return false
	}
	_, err = i.matchProjection(frame)
	return err == nil
}

// NewStream owns both framing and persistence for an isolated TCP session.
// Only frames emitted by this committed codec can reach appendFrame.
func (i *WireIngest) NewStream(deadline time.Duration) (*WireStream, error) {
	s, err := protocol.NewStream(i.codec, deadline)
	if err != nil {
		return nil, err
	}
	return &WireStream{stream: s, target: i}, nil
}

type WireStream struct {
	stream *protocol.Stream
	target *WireIngest
}

// Step feeds newly read data and advances candidate deadlines even on an idle
// read. Return malformed/expired candidates separately from storage failures.
func (s *WireStream) Step(now time.Time, data []byte, persist func(func(context.Context, Event) error)) uint64 {
	before := s.stream.Stats()
	s.stream.Feed(now, data, func(f protocol.Frame) {
		persist(func(ctx context.Context, event Event) error { return s.target.appendFrame(ctx, f, event) })
	})
	after := s.stream.Stats()
	return after.InvalidCandidates - before.InvalidCandidates + after.ExpiredCandidates - before.ExpiredCandidates
}

func (i *WireIngest) matchProjection(frame protocol.Frame) (mapping.Projection, error) {
	if frame.Address != i.address {
		return mapping.Projection{}, ErrWireFrame
	}
	projection, err := i.profile.Map(frame)
	if err != nil {
		return mapping.Projection{}, ErrWireFrame
	}
	return projection, nil
}

func (i *WireIngest) appendFrame(ctx context.Context, frame protocol.Frame, event Event) error {
	projection, err := i.matchProjection(frame)
	if err != nil {
		return err
	}
	event.Profile = projection.Profile
	event.Revision = int64(projection.Revision)
	event.Values = projection.Values
	return record(ctx, i.lab.lock, i.scope, event, func(tx *sql.Tx) error {
		return appendDatasetRows(ctx, tx, i.scope, i.address, event)
	})
}
