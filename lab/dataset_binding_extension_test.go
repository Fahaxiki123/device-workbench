package lab

import (
	"database/sql"
	"encoding/json"
	"testing"

	"github.com/Fahaxiki123/device-workbench/storage"
)

const fixtureBindingRoute = "/api/lab/dataset-bindings"

func fetchFixtureBinding(t *testing.T, b *Bench, key, device string, code int) storage.LabBinding {
	t.Helper()
	body := simHTTP(t, b, fixtureBindingRoute+"?dataset=station_logs&device="+device, "GET", key, "", nil, code)
	var v storage.LabBinding
	if code == 200 {
		if err := json.Unmarshal(body, &v); err != nil {
			t.Fatal(err)
		}
	}
	return v
}

func verifyBindingExtension(t *testing.T, b *Bench, db *sql.DB, key string) {
	t.Helper()
	extend := func(key, origin string, in storage.LabBindingExtension, status int) []byte {
		return simHTTP(t, b, fixtureBindingRoute+"/extend", "POST", key, origin, in, status)
	}
	fetchFixtureBinding(t, b, "", "101", 401)
	fetchFixtureBinding(t, b, key, "303", 422)
	simHTTP(t, b, fixtureBindingRoute+"?dataset=unmapped&device=101", "GET", key, "", nil, 404)
	if prev := fetchFixtureBinding(t, b, key, "101", 200); prev.Revision != 1 || len(prev.Fields) != 1 {
		t.Fatal("migration did not retain original binding", prev)
	}
	newColumn := storage.LabColumnChange{Dataset: "station_logs", Expected: 3, Action: "add", Column: storage.LabColumn{Key: "scaled", Label: "换算读数", Kind: "number"}}
	simHTTP(t, b, "/api/lab/dataset-columns", "POST", key, b.URL(), newColumn, 200)
	change := storage.LabBindingExtension{Dataset: "station_logs", Device: 101, Expected: 1, Fields: []storage.LabFieldLink{{Column: "scaled", Field: "derived"}}}
	extend("", b.URL(), change, 401)
	extend(key, "https://invalid.example", change, 403)
	bad := change
	bad.Device = 202 // specific field is not defined on the legacy device
	extend(key, b.URL(), bad, 422)
	bad = change
	bad.Fields = []storage.LabFieldLink{{Column: "temperature", Field: "derived"}} // existing mapping cannot be replaced
	extend(key, b.URL(), bad, 422)
	bad = change
	bad.Fields = []storage.LabFieldLink{{Column: "aux_switch", Field: "derived"}} // bool target with numeric source
	extend(key, b.URL(), bad, 422)
	bad = change
	bad.Fields = []storage.LabFieldLink{{Column: "note", Field: "reading"}} // text remains unsupported
	extend(key, b.URL(), bad, 422)
	var out storage.LabBinding
	if err := json.Unmarshal(extend(key, b.URL(), change, 200), &out); err != nil || out.Revision != 2 ||
		len(out.Fields) != 2 || out.Fields[0].Column != "temperature" ||
		out.Fields[0].Field != "reading" || out.Fields[1] != change.Fields[0] {
		t.Fatal(out, err)
	}
	extend(key, b.URL(), change, 409)
	if other := fetchFixtureBinding(t, b, key, "202", 200); other.Revision != 1 || len(other.Fields) != 1 {
		t.Fatal("different device was changed", other)
	}
	var populated int
	if err := db.QueryRow("SELECT count(*) FROM workbench_lab_data.dataset_1 WHERE field_scaled IS NOT NULL").Scan(&populated); err != nil || populated != 0 {
		t.Fatal("existing rows were backfilled", populated, err)
	}
}
