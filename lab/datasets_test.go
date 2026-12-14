package lab

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/Fahaxiki123/device-workbench/storage"
)

func requestDatasets(t *testing.T, b *Bench, method, key, origin string, def *storage.LabDataset, status int) []storage.LabDataset {
	t.Helper()
	var data []byte
	if def != nil {
		data, _ = json.Marshal(def)
	}
	r, err := http.NewRequest(method, b.URL()+"/api/lab/datasets", bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if key != "" {
		r.Header.Set("Authorization", "Bearer "+key)
	}
	if origin != "" {
		r.Header.Set("Origin", origin)
	}
	if method == "POST" {
		r.Header.Set("Content-Type", "application/json")
	}
	resp, err := (&http.Client{Timeout: 3 * time.Second}).Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != status {
		t.Fatalf("%s datasets: got %d, want %d", method, resp.StatusCode, status)
	}
	if resp.Header.Get("Access-Control-Allow-Origin") != "" {
		t.Fatal("CORS permitted")
	}
	if method != "GET" || status != 200 {
		return nil
	}
	var out []storage.LabDataset
	if err = json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	return out
}

func fixtureDataset() storage.LabDataset {
	return storage.LabDataset{Key: "station_logs", Label: "站点记录", Columns: []storage.LabColumn{
		{Key: "temperature", Label: "温度", Kind: "number"},
		{Key: "active", Label: "运行", Kind: "boolean"},
		{Key: "note", Label: "说明", Kind: "text"},
	}}
}

func verifyDatasetCreation(t *testing.T, b *Bench, db *sql.DB, key string) {
	t.Helper()
	def := fixtureDataset()
	requestDatasets(t, b, "POST", "", b.URL(), &def, 401)
	requestDatasets(t, b, "POST", key, "http://invalid.example", &def, 403)
	requestDatasets(t, b, "GET", "", "", nil, 401)
	bad := fixtureDataset()
	bad.Columns[0].Kind = "unknown"
	requestDatasets(t, b, "POST", key, b.URL(), &bad, 422)
	bad = fixtureDataset()
	bad.Columns[1].Key = bad.Columns[0].Key
	requestDatasets(t, b, "POST", key, b.URL(), &bad, 422)
	bad = fixtureDataset()
	bad.Columns[0].Key = "not_an_identifier!"
	requestDatasets(t, b, "POST", key, b.URL(), &bad, 422)
	if rows := requestDatasets(t, b, "GET", key, "", nil, 200); len(rows) != 0 {
		t.Fatal("invalid attempts created a table")
	}
	requestDatasets(t, b, "POST", key, b.URL(), &def, 201)
	requestDatasets(t, b, "POST", key, b.URL(), &def, 409)
	rows := requestDatasets(t, b, "GET", key, "", nil, 200)
	if len(rows) != 1 || rows[0].Key != def.Key || len(rows[0].Columns) != 3 {
		t.Fatal("created table missing from catalog")
	}
	var types string
	if err := db.QueryRow(`SELECT string_agg(column_name||':'||data_type,',' ORDER BY column_name)
		FROM information_schema.columns WHERE table_schema='workbench_lab_data' AND table_name='dataset_1'
		AND column_name IN ('field_temperature','field_active','field_note')`).Scan(&types); err != nil || types != "field_active:boolean,field_note:character varying,field_temperature:double precision" {
		t.Fatalf("incorrect physical schema %q: %v", types, err)
	}
	// An existing unexpected physical relation must not be overwritten or
	// cause a catalog entry to commit without a newly created table.
	if _, err := db.Exec(`CREATE TABLE workbench_lab_data.dataset_2 (sentinel boolean NOT NULL);
		INSERT INTO workbench_lab_data.dataset_2 VALUES (true)`); err != nil {
		t.Fatal(err)
	}
	conflict := fixtureDataset()
	conflict.Key = "collision_fixture"
	requestDatasets(t, b, "POST", key, b.URL(), &conflict, 503)
	if rows = requestDatasets(t, b, "GET", key, "", nil, 200); len(rows) != 1 {
		t.Fatal("failed DDL left a catalog entry")
	}
	var intact bool
	if err := db.QueryRow("SELECT sentinel FROM workbench_lab_data.dataset_2").Scan(&intact); err != nil || !intact {
		t.Fatal("existing table modified", err)
	}
}

func requestBinding(t *testing.T, b *Bench, key string, def storage.LabBinding, status int) {
	t.Helper()
	data, _ := json.Marshal(def)
	r, err := http.NewRequest("POST", b.URL()+"/api/lab/dataset-bindings", bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if key != "" {
		r.Header.Set("Authorization", "Bearer "+key)
	}
	r.Header.Set("Origin", b.URL())
	r.Header.Set("Content-Type", "application/json")
	resp, err := (&http.Client{Timeout: 3 * time.Second}).Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != status {
		t.Fatalf("dataset binding: got %d, want %d", resp.StatusCode, status)
	}
}

func verifyBoundRows(t *testing.T, db *sql.DB) {
	t.Helper()
	rows, err := db.Query(`SELECT dw_device_id::text,field_temperature,field_note IS NULL
		FROM workbench_lab_data.dataset_1 ORDER BY dw_device_id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for i, expected := range []struct {
		id  string
		raw float64
	}{
		{"00000000-0000-4000-8000-000000000101", 30},
		{"00000000-0000-4000-8000-000000000202", 90},
	} {
		if !rows.Next() {
			t.Fatalf("missing projected row %d: %v", i, rows.Err())
		}
		var id string
		var number float64
		var null bool
		err = rows.Scan(&id, &number, &null)
		if err != nil || id != expected.id || number != expected.raw || !null {
			t.Fatalf("incorrect projected row: %v %s %g %v", err, id, number, null)
		}
	}
	if rows.Next() || rows.Err() != nil {
		t.Fatal("unexpected projection rows")
	}
}
