package lab

import (
	"database/sql"
	"encoding/json"
	"strings"
	"testing"

	"github.com/Fahaxiki123/device-workbench/storage"
)

func verifyDatasetColumnChanges(t *testing.T, b *Bench, db *sql.DB, key string) {
	t.Helper()
	const route = "/api/lab/dataset-columns"
	initial := loadPage(t, b, key, map[string]any{"filter": map[string]any{"dataset": "station_logs"}, "limit": 1})
	if initial.Revision != 1 || initial.Next == "" || initial.Total != 2 {
		t.Fatal(initial)
	}
	if html := simHTTP(t, b, "/", "GET", "", "", nil, 200); !strings.Contains(string(html), `id="column-editor"`) {
		t.Fatal("operator field editor not rendered")
	}
	change := storage.LabColumnChange{Dataset: "station_logs", Expected: 1, Action: "add", Column: storage.LabColumn{Key: "aux_switch", Label: "辅助开关", Kind: "boolean"}}
	post := func(auth, origin string, c storage.LabColumnChange, status int) []byte {
		return simHTTP(t, b, route, "POST", auth, origin, c, status)
	}
	post("", b.URL(), change, 401)
	post(key, "https://example.invalid", change, 403)
	bad := change
	bad.Column.Key = "field!unsafe"
	post(key, b.URL(), bad, 422)
	bad = change
	bad.Action, bad.Column.Key = "drop", "temperature"
	post(key, b.URL(), bad, 422)
	bad = change
	bad.Action, bad.Column.Key = "label", "temperature"
	post(key, b.URL(), bad, 422) // must not pass a new type when changing a label
	bad = change
	bad.Dataset = "missing"
	post(key, b.URL(), bad, 404)
	// Test-only sentinel collision. DDL failure must leave catalog and data intact.
	if _, err := db.Exec("ALTER TABLE workbench_lab_data.dataset_1 ADD COLUMN field_aux_switch integer"); err != nil {
		t.Fatal(err)
	}
	post(key, b.URL(), change, 503)
	unchanged := loadPage(t, b, key, map[string]any{"cursor": initial.Next})
	if unchanged.Revision != 1 || len(unchanged.Columns) != 3 || len(unchanged.Rows) != 1 {
		t.Fatal(unchanged)
	}
	if _, err := db.Exec("ALTER TABLE workbench_lab_data.dataset_1 DROP COLUMN field_aux_switch"); err != nil {
		t.Fatal(err)
	}
	var updated storage.LabDataset
	if err := json.Unmarshal(post(key, b.URL(), change, 200), &updated); err != nil || updated.Revision != 2 ||
		len(updated.Columns) != 4 || updated.Columns[3] != change.Column {
		t.Fatal(updated, err)
	}
	post(key, b.URL(), change, 409)
	queryHTTP(t, b, "query", key, map[string]any{"cursor": initial.Next}, 409)
	queryHTTP(t, b, "export", key, map[string]any{"snapshot": initial.Snapshot}, 409)
	two := loadPage(t, b, key, map[string]any{"filter": map[string]any{"dataset": "station_logs"}, "limit": 1})
	if two.Revision != 2 || two.Total != 2 || len(two.Rows[0].Values) != 4 || two.Rows[0].Values[3] != nil {
		t.Fatal(two)
	}
	var count int
	var kind string
	if err := db.QueryRow("SELECT count(*) FROM workbench_lab_data.dataset_1 WHERE field_aux_switch IS NULL").Scan(&count); err != nil || count != 2 {
		t.Fatal(count, err)
	}
	if err := db.QueryRow(`SELECT data_type FROM information_schema.columns WHERE
		table_schema='workbench_lab_data' AND table_name='dataset_1' AND column_name='field_aux_switch'`).Scan(&kind); err != nil || kind != "boolean" {
		t.Fatal(kind, err)
	}
	rename := storage.LabColumnChange{Dataset: "station_logs", Expected: 2, Action: "label", Column: storage.LabColumn{Key: "temperature", Label: "环境温度"}}
	post(key, b.URL(), rename, 200)
	if updated := requestDatasets(t, b, "GET", key, "", nil, 200); len(updated) != 1 || updated[0].Revision != 3 ||
		updated[0].Columns[0] != (storage.LabColumn{Key: "temperature", Label: "环境温度", Kind: "number"}) {
		t.Fatal(updated)
	}
	queryHTTP(t, b, "export", key, map[string]any{"snapshot": two.Snapshot}, 409)
	fresh := loadPage(t, b, key, map[string]any{"filter": map[string]any{"dataset": "station_logs"}})
	if fresh.Revision != 3 || !matchesLatestDatasetPair(fresh.LabDatasetPage, 2, 30, 90) {
		t.Fatal(fresh)
	}
	if out := queryHTTP(t, b, "export", key, map[string]any{"snapshot": fresh.Snapshot}, 200); !strings.Contains(string(out), "环境温度 [temperature]") ||
		!strings.Contains(string(out), "辅助开关 [aux_switch]") {
		t.Fatal(string(out))
	}
}

func matchesLatestDatasetPair(p storage.LabDatasetPage, total int64, tcp, udp float64) bool {
	if p.Total != total || len(p.Rows) != 2 {
		return false
	}
	actual := make(map[uint16]float64)
	for _, row := range p.Rows {
		if len(row.Values) != 4 || row.Values[3] != nil {
			return false
		}
		v, ok := row.Values[0].(float64)
		if !ok {
			return false
		}
		actual[row.Device] = v
	}
	return len(actual) == 2 && actual[101] == tcp && actual[202] == udp
}
