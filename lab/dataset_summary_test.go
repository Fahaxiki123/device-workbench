package lab

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/Fahaxiki123/device-workbench/storage"
)

func verifyDatasetSummary(t *testing.T, b *Bench, db *sql.DB, key string) {
	t.Helper()
	insert := func(set string) {
		t.Helper()
		// set is one of two developer-owned synthetic fixture constants.
		_, err := db.Exec(`
		WITH f (did, profile, at, temperature, active) AS (VALUES ` + set + `), fixture AS (
			SELECT '00000000-0000-4000-8000-000000000001'::uuid AS site,did::uuid AS device,profile,
			at::timestamptz AS received_at,temperature::double precision AS temperature,active::boolean AS active,
			gen_random_uuid() AS id FROM f
		), events AS (
			INSERT INTO workbench.telemetry_event(site_id,device_id,event_id,profile_key,revision,received_at)
			SELECT site,device,id,profile,1,received_at FROM fixture RETURNING event_id
		)
		INSERT INTO workbench_lab_data.dataset_1 (dw_site_id,dw_device_id,dw_event_id,dw_received_at,field_temperature,field_active)
		SELECT site,device,id,received_at,temperature,active FROM fixture JOIN events ON events.event_id=fixture.id`)
		if err != nil {
			t.Fatal(err)
		}
	}
	insert(`
	('00000000-0000-4000-8000-000000000101','tcp_v2','2025-02-01 00:00:00Z',20, NULL),
	('00000000-0000-4000-8000-000000000101','tcp_v2','2025-02-01 00:01:00Z',NULL, true),
	('00000000-0000-4000-8000-000000000101','tcp_v2','2025-02-01 00:02:00Z',NULL, false),
	('00000000-0000-4000-8000-000000000101','tcp_v2','2025-02-01 00:03:00Z',30, NULL),
	('00000000-0000-4000-8000-000000000202','udp_legacy','2025-02-01 00:03:00Z',0, true),
	('00000000-0000-4000-8000-000000000101','tcp_v2','2025-02-02 00:00:00Z',999, NULL)`)
	const route = "/api/lab/datasets/summary"
	req := func(snap, col string) map[string]string { return map[string]string{"snapshot": snap, "column": col} }
	summary := func(p queryFixture, col string, status int) (out storage.LabSummary) {
		t.Helper()
		body := queryHTTP(t, b, "summary", key, req(p.Snapshot, col), status)
		if status == 200 {
			if err := json.Unmarshal(body, &out); err != nil {
				t.Fatal(err)
			}
		}
		return out
	}
	filter := map[string]any{"dataset": "station_logs", "device": 101, "from": "2025-02-01T00:00:00Z", "to": "2025-02-02T00:00:00Z"}
	query := func() queryFixture { return loadPage(t, b, key, map[string]any{"filter": filter, "limit": 1}) }
	page := query()
	if page.Total != 4 || len(page.Rows) != 1 || page.Next == "" {
		t.Fatal(page)
	}
	simHTTP(t, b, route, "POST", "", b.URL(), req(page.Snapshot, "temperature"), http.StatusUnauthorized)
	simHTTP(t, b, route, "POST", key, "http://invalid.example", req(page.Snapshot, "temperature"), http.StatusForbidden)
	summary(page, "active", 422)
	summary(page, "missing", 422)
	summary(page, "other!bad", 422)
	summary(queryFixture{Snapshot: page.Next}, "temperature", 409)
	summary(queryFixture{Snapshot: page.Snapshot + "x"}, "temperature", 409)
	if csv := queryHTTP(t, b, "export", key, map[string]string{"snapshot": page.Snapshot}, 200); strings.Count(string(csv), "\n") != 5 {
		t.Fatal(string(csv))
	}
	measure := func(expectedRows, expectedSamples int64, wantMin, wantMean, wantMax float64) {
		t.Helper()
		out := summary(page, "temperature", 200)
		if len(out.Devices) != 1 || out.Devices[0].Device != 101 {
			t.Fatal(out)
		}
		for _, got := range []storage.LabMetric{out.Total, out.Devices[0].LabMetric} {
			if got.Rows != expectedRows || got.Samples != expectedSamples || got.Minimum == nil || *got.Minimum != wantMin ||
				got.Mean == nil || *got.Mean != wantMean || got.Maximum == nil || *got.Maximum != wantMax {
				t.Fatal(got)
			}
		}
	}
	measure(4, 2, 20, 25, 30)
	out := summary(page, "scaled", 200)
	if out.Total.Rows != 4 || out.Total.Samples != 0 || out.Total.Mean != nil || out.Total.Minimum != nil || out.Total.Maximum != nil {
		t.Fatal(out)
	}
	delete(filter, "device")
	grouped := summary(query(), "temperature", 200)
	if grouped.Total.Rows != 5 || grouped.Total.Samples != 3 || len(grouped.Devices) != 2 || grouped.Devices[1].Device != 202 ||
		grouped.Devices[1].Mean == nil || *grouped.Devices[1].Mean != 0 || grouped.Devices[1].Samples != 1 {
		t.Fatal(grouped)
	}
	trendFilter := map[string]any{"dataset": "station_logs", "device": 101, "from": "2025-02-01T00:00:00Z", "to": "2025-02-01T00:04:30Z"}
	trendPage := func() queryFixture {
		return loadPage(t, b, key, map[string]any{"filter": trendFilter, "limit": 1})
	}
	pinned := trendPage()
	trend := func(p queryFixture, col string, code int) (result storage.LabTrend) {
		t.Helper()
		raw := queryHTTP(t, b, "trend", key, req(p.Snapshot, col), code)
		if code == 200 {
			if err := json.Unmarshal(raw, &result); err != nil {
				t.Fatal(err)
			}
		}
		return
	}
	const trendRoute = "/api/lab/datasets/trend"
	simHTTP(t, b, trendRoute, "POST", "", b.URL(), req(pinned.Snapshot, "temperature"), 401)
	simHTTP(t, b, trendRoute, "POST", key, "http://invalid.example", req(pinned.Snapshot, "temperature"), 403)
	trend(queryFixture{Snapshot: pinned.Next}, "temperature", 409)
	trend(pinned, "active", 422)
	assertTrend := func(out storage.LabTrend, lastPresent bool) {
		t.Helper()
		if out.StepMinutes != 1 || len(out.Points) != 5 || out.Points[4].To.Format("15:04:05") != "00:04:30" {
			t.Fatal(out)
		}
		for i, p := range out.Points {
			wantRows, wantSamples := int64(1), int64(0)
			var want *float64
			switch i {
			case 0, 3:
				v := 20.0
				if i == 3 {
					v = 30
				}
				want, wantSamples = &v, 1
			case 4:
				wantRows = 0
				if lastPresent {
					v := 100.0
					want, wantRows, wantSamples = &v, 1, 1
				}
			}
			if p.Rows != wantRows || p.Samples != wantSamples ||
				(p.Mean == nil) != (want == nil) || p.Mean != nil && *p.Mean != *want {
				t.Fatal(i, p)
			}
		}
	}
	assertTrend(trend(pinned, "temperature", 200), false)
	trendFilter["device"] = 202
	zero := trend(trendPage(), "temperature", 200)
	if zero.Points[3].Samples != 1 || zero.Points[3].Mean == nil || *zero.Points[3].Mean != 0 {
		t.Fatal("a measured zero was treated as missing", zero)
	}
	trendFilter["device"] = 101
	insert(`('00000000-0000-4000-8000-000000000101','tcp_v2','2025-02-01 00:04:00Z',100, NULL)`)
	assertTrend(trend(pinned, "temperature", 200), false)
	assertTrend(trend(trendPage(), "temperature", 200), true)
	measure(4, 2, 20, 25, 30)
	filter["device"] = 101
	fresh := summary(query(), "temperature", 200)
	if fresh.Total.Rows != 5 || fresh.Total.Samples != 3 || fresh.Total.Mean == nil || *fresh.Total.Mean != 50 {
		t.Fatal(fresh)
	}
	oldFieldFilter := map[string]any{"dataset": "station_logs", "from": "2025-01-01T00:00:00Z", "to": "2025-01-02T00:00:00Z"}
	over := loadPage(t, b, key, map[string]any{"filter": oldFieldFilter})
	summary(over, "temperature", 422)
	trend(over, "temperature", 422)
	missingDates := loadPage(t, b, key, map[string]any{"filter": map[string]any{"dataset": "station_logs", "device": 101}})
	trend(missingDates, "temperature", 422)
	tooLong := loadPage(t, b, key, map[string]any{"filter": map[string]any{"dataset": "station_logs", "from": "2025-02-01T00:00:00Z", "to": "2025-02-09T00:00:00Z"}})
	trend(tooLong, "temperature", 422)
	empty := loadPage(t, b, key, map[string]any{"filter": map[string]any{"dataset": "station_logs", "from": "2025-03-01T00:00:00Z", "to": "2025-03-02T00:00:00Z"}})
	if missing := summary(empty, "temperature", 200); missing.Total.Rows != 0 || missing.Total.Samples != 0 || missing.Total.Mean != nil || len(missing.Devices) != 0 {
		t.Fatal(missing)
	}
	change := storage.LabColumnChange{Dataset: "station_logs", Expected: 4, Action: "label", Column: storage.LabColumn{Key: "temperature", Label: "温度统计"}}
	simHTTP(t, b, "/api/lab/dataset-columns", "POST", key, b.URL(), change, 200)
	summary(page, "temperature", 409)
	trend(pinned, "temperature", 409)
}
