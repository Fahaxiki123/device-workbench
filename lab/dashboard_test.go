package lab

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/Fahaxiki123/device-workbench/storage"
)

const dashboardRoute = "/api/lab/dashboard"

func dashboardHTTP(t *testing.T, b *Bench, key string) map[string]storage.LabDashboardValue {
	t.Helper()
	raw := simHTTP(t, b, dashboardRoute, "GET", key, "", nil, 200)
	var view struct {
		AsOf   time.Time                   `json:"asOf"`
		Values []storage.LabDashboardValue `json:"values"`
	}
	if err := json.Unmarshal(raw, &view); err != nil || view.AsOf.IsZero() || view.Values == nil {
		t.Fatal(string(raw), err)
	}
	byKey := make(map[string]storage.LabDashboardValue)
	for _, v := range view.Values {
		byKey[v.Card.Key] = v
	}
	if len(byKey) != len(view.Values) {
		t.Fatal("duplicate dashboard card")
	}
	return byKey
}

func verifyDashboardSave(t *testing.T, b *Bench, key string) {
	t.Helper()
	base := storage.LabDashboardCard{Key: "tcp_mean", Label: "一号设备均值", Dataset: "station_logs", Column: "scaled", Device: 101, Minutes: 15, Metric: "mean"}
	post := func(auth, origin string, card storage.LabDashboardCard, code int) []byte {
		return simHTTP(t, b, dashboardRoute, "POST", auth, origin, card, code)
	}
	simHTTP(t, b, dashboardRoute, "GET", "", "", nil, 401)
	post("", b.URL(), base, 401)
	post(key, "http://invalid.example", base, 403)
	if empty := dashboardHTTP(t, b, key); len(empty) != 0 {
		t.Fatal("expected blank initial board", empty)
	}
	bad := base
	bad.Dataset = "not_a_table"
	post(key, b.URL(), bad, 422)
	bad = base
	bad.Column = "note"
	post(key, b.URL(), bad, 422)
	bad = base
	bad.Minutes = 7
	post(key, b.URL(), bad, 422)
	var result storage.LabDashboardCard
	if err := json.Unmarshal(post(key, b.URL(), base, 200), &result); err != nil || result.Revision != 1 || result.Key != base.Key {
		t.Fatal(result, err)
	}
	post(key, b.URL(), base, 409)
	edit := base
	edit.Revision = 1
	edit.Label = "新命名的看板卡片"
	post(key, b.URL(), edit, 200)
	post(key, b.URL(), edit, 409)
	noSample := base
	noSample.Key, noSample.Label, noSample.Device = "udp_no_sample", "二号设备空值", 202
	post(key, b.URL(), noSample, 200)
	tooMany := base
	tooMany.Key, tooMany.Label, tooMany.Minutes = "full_window", "全部历史超限", 0
	post(key, b.URL(), tooMany, 200)
	for _, name := range []string{"filler_a", "filler_b", "filler_c"} {
		extra := base
		extra.Key = name
		post(key, b.URL(), extra, 200)
	}
	base.Key = "over_limit"
	post(key, b.URL(), base, 409)
	validateDashboard(t, b, key, 4.5, 2)
}

func validateDashboard(t *testing.T, b *Bench, key string, mean float64, samples int64) {
	t.Helper()
	data := dashboardHTTP(t, b, key)
	a, empty, limit := data["tcp_mean"], data["udp_no_sample"], data["full_window"]
	if len(data) != storage.LabDashboardLimit || a.Card.Revision != 2 || a.Card.Label != "新命名的看板卡片" || a.State != "ready" ||
		a.Value == nil || *a.Value != mean || a.Samples == nil || *a.Samples != samples {
		t.Fatal(data)
	}
	if empty.State != "empty" || empty.Value != nil || empty.Samples == nil || *empty.Samples != 0 {
		t.Fatal(empty)
	}
	if limit.State != "limit" || limit.Value != nil || limit.Samples != nil {
		t.Fatal(limit)
	}
}
