package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/Fahaxiki123/device-workbench/mapping"
)

const wireDevicePrefix = "00000000-0000-4000-9000-"

func datasetScope(device uint16) (Scope, string, error) {
	if scope, id, err := labScope(device); err == nil {
		return scope, id, nil
	}
	if device == 0 {
		return Scope{}, "", ErrBindingDefinition
	}
	return Scope{syntheticSite, fmt.Sprintf("%s%012d", wireDevicePrefix, device)}, fmt.Sprintf("wire_%d", device), nil
}

const wireBindingDefinition = `SELECT r.revision,r.definition::text
	FROM workbench_lab.wire_template w
	JOIN workbench.device d ON d.site_id=w.site_id AND d.device_id=$3
	JOIN workbench.profile_revision r ON r.site_id=w.site_id AND r.revision=w.revision AND r.profile_key=$2
	WHERE w.site_id=$1 AND w.address=$4`

type profileReader interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func bindingProfile(ctx context.Context, reader profileReader, scope Scope, id string, device uint16) (mapping.Profile, error) {
	if labProfile(id) {
		return scanProfile(reader.QueryRowContext(ctx, activeDefinition, scope.Site, id), id)
	}
	profile, err := scanProfile(reader.QueryRowContext(ctx, wireBindingDefinition, scope.Site, id, scope.Device, device), id)
	if errors.Is(err, sql.ErrNoRows) {
		return mapping.Profile{}, ErrBindingDefinition
	}
	return profile, err
}

func checkDatasetDevice(ctx context.Context, reader profileReader, device uint16) error {
	if device == 0 {
		return nil
	}
	scope, id, err := datasetScope(device)
	if err != nil {
		return ErrQueryFilter
	}
	if labProfile(id) {
		return nil
	}
	_, err = bindingProfile(ctx, reader, scope, id, device)
	if errors.Is(err, ErrBindingDefinition) {
		return ErrQueryFilter
	}
	return err
}

type LabBindingSource struct {
	Device uint16          `json:"device"`
	Label  string          `json:"label"`
	Fields []mapping.Field `json:"fields"`
}

// BindingSources returns only installed sources: saving a wire preview alone
// cannot make it a selectable producer.
func (l *LabDB) BindingSources(ctx context.Context) ([]LabBindingSource, error) {
	rows, err := l.db.QueryContext(ctx, `SELECT address FROM workbench_lab.wire_template w
		WHERE site_id=$1 AND EXISTS (
			SELECT 1 FROM workbench.device d WHERE d.site_id=w.site_id AND
			d.device_id::text=$2||lpad(w.address::text,12,'0'))
		ORDER BY address LIMIT $3`, syntheticSite, wireDevicePrefix, LabWireTemplateLimit+1)
	if err != nil {
		return nil, err
	}
	custom := make([]uint16, 0, LabWireTemplateLimit)
	for rows.Next() {
		var address uint16
		if err = rows.Scan(&address); err != nil || len(custom) >= LabWireTemplateLimit {
			rows.Close()
			return nil, ErrBindingDefinition
		}
		custom = append(custom, address)
	}
	if err = rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	if err = rows.Close(); err != nil {
		return nil, err
	}
	devices := append([]uint16{101, 202}, custom...)
	out := make([]LabBindingSource, 0, len(devices))
	for _, device := range devices {
		scope, id, err := datasetScope(device)
		if err != nil {
			return nil, err
		}
		p, err := bindingProfile(ctx, l.db, scope, id, device)
		if err != nil {
			return nil, err
		}
		label := fmt.Sprintf("%d / 自定义合成模板", device)
		switch device {
		case 101:
			label = "101 / TCP V2"
		case 202:
			label = "202 / UDP 旧版"
		}
		out = append(out, LabBindingSource{Device: device, Label: label, Fields: p.Fields})
	}
	return out, nil
}

func wireAddressFromID(id string) uint16 {
	value, ok := strings.CutPrefix(id, wireDevicePrefix)
	if !ok || len(value) != 12 {
		return 0
	}
	n, err := strconv.ParseUint(value, 10, 16)
	if err != nil || n == 0 || n == 101 || n == 202 {
		return 0
	}
	scope, _, err := datasetScope(uint16(n))
	if err != nil || scope.Device != id {
		return 0
	}
	return uint16(n)
}
