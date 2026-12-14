package lab

import (
	"bytes"
	"database/sql"
	"encoding/csv"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Fahaxiki123/device-workbench/storage"
)

type queryFixture struct {
	storage.LabDatasetPage
	Snapshot string `json:"snapshot"`
	Next     string `json:"next"`
}

func queryHTTP(t *testing.T, b *Bench, action, key string, payload any, status int) []byte {
	t.Helper()
	body, _ := json.Marshal(payload)
	r, err := http.NewRequest("POST", b.URL()+"/api/lab/datasets/"+action, bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	r.Header.Set("Origin", b.URL())
	r.Header.Set("Content-Type", "application/json")
	if key != "" {
		r.Header.Set("Authorization", "Bearer "+key)
	}
	resp, err := (&http.Client{Timeout: 3 * time.Second}).Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != status {
		t.Fatalf("%s endpoint: got %d want %d (%s)", action, resp.StatusCode, status, data)
	}
	if action == "export" && status != 200 && strings.Contains(resp.Header.Get("Content-Disposition"), "attachment") {
		t.Fatal("failed export attempted to offer a partial attachment")
	}
	return data
}

func loadPage(t *testing.T, b *Bench, key string, payload any) queryFixture {
	t.Helper()
	var page queryFixture
	if err := json.Unmarshal(queryHTTP(t, b, "query", key, payload, 200), &page); err != nil {
		t.Fatal(err)
	}
	return page
}

func bulkDatasetRows(t *testing.T, db *sql.DB, day string, start, end int) {
	t.Helper()
	_, err := db.Exec(`
	WITH fixture AS (
		SELECT gen_random_uuid() AS id, '00000000-0000-4000-8000-000000000001'::uuid AS site,
		'00000000-0000-4000-8000-000000000101'::uuid AS device,
		$1::timestamptz AS at, value
		FROM generate_series($2::int,$3::int) value
	), events AS (
		INSERT INTO workbench.telemetry_event(site_id,device_id,event_id,profile_key,revision,received_at)
		SELECT site,device,id,'tcp_v2',1,at FROM fixture RETURNING event_id
	)
	INSERT INTO workbench_lab_data.dataset_1(dw_site_id,dw_device_id,dw_event_id,dw_received_at,field_temperature,field_note)
	SELECT site,device,id,at,value, CASE WHEN value=1 THEN '=1+1' ELSE NULL END
	FROM fixture JOIN events ON events.event_id=fixture.id ORDER BY value`, day, start, end)
	if err != nil {
		t.Fatal(err)
	}
}

func verifyDatasetQuery(t *testing.T, b *Bench, db *sql.DB, key string) {
	t.Helper()
	fieldTest := map[string]any{"filter": map[string]any{"dataset": "station_logs", "device": 202}, "limit": 1}
	queryHTTP(t, b, "query", "", fieldTest, 401)
	q := loadPage(t, b, key, fieldTest)
	if q.Total != 1 || len(q.Rows) != 1 || q.Rows[0].Device != 202 || q.Rows[0].Values[0] != float64(90) || q.Rows[0].Values[2] != nil {
		t.Fatalf("bad real terminal filter: %#v", q)
	}
	filter := map[string]any{"filter": map[string]any{"dataset": "station_logs", "device": 101,
		"from": "2025-01-01T00:00:00Z", "to": "2025-01-02T00:00:00Z"}, "limit": 256}
	empty := loadPage(t, b, key, filter)
	bulkDatasetRows(t, db, "2025-01-01T00:00:00Z", 1, 10001)
	page := loadPage(t, b, key, filter)
	if page.Total != 10001 || page.Next == "" {
		t.Fatal("query truncated or missing cursor")
	}
	oldCSV := queryHTTP(t, b, "export", key, map[string]any{"snapshot": empty.Snapshot}, 200)
	if lines := strings.Count(string(oldCSV), "\n"); lines != 1 {
		t.Fatal("empty snapshot moved after insert")
	}
	bulkDatasetRows(t, db, "2025-01-01T00:00:00Z", 10002, 10002)
	res := queryHTTP(t, b, "export", key, map[string]any{"snapshot": page.Snapshot}, 200)
	if !bytes.HasPrefix(res, []byte{0xef, 0xbb, 0xbf}) {
		t.Fatal("missing UTF-8 BOM")
	}
	tab, err := csv.NewReader(bytes.NewReader(res[3:])).ReadAll()
	if err != nil || len(tab) != 10002 {
		t.Fatalf("CSV count mismatch %d %v", len(tab), err)
	}
	if tab[len(tab)-1][4] != "'=1+1" {
		t.Fatal("formula-like literal not escaped")
	}
	queryHTTP(t, b, "query", key, map[string]any{"cursor": page.Next + "x", "limit": 256}, 409)
	queryHTTP(t, b, "export", key, map[string]any{"snapshot": page.Next}, 409)
	count := 0
	for {
		if page.Total != 10001 {
			t.Fatal("snapshot total shifted")
		}
		for _, r := range page.Rows {
			count++
			if tab[count][2] != strconv.Itoa(10002-count) || r.Values[0] != float64(10002-count) || r.Device != 101 {
				t.Fatalf("page/export drift at row %d", count)
			}
		}
		if page.Next == "" {
			break
		}
		page = loadPage(t, b, key, map[string]any{"cursor": page.Next, "limit": 256})
	}
	if count != 10001 {
		t.Fatalf("lost rows: %d", count)
	}
	bulkDatasetRows(t, db, "2025-01-01T00:00:00Z", 10003, 20001)
	page = loadPage(t, b, key, filter)
	if page.Total != 20001 {
		t.Fatal("count not independent from export cap")
	}
	queryHTTP(t, b, "export", key, map[string]any{"snapshot": page.Snapshot}, 422)
}

func TestCSVPreservesTypesAndEscapesFormulaLikeText(t *testing.T) {
	if literalCSV("  =1+1") != "'  =1+1" || literalCSV("\ufeff+1") != "'\ufeff+1" || valueCSV(-2.5) != "-2.5" || valueCSV(false) != "false" || valueCSV(nil) != "" {
		t.Fatal("unexpected CSV typing or literal handling")
	}
}

func TestExpiredDatasetStampIsRejected(t *testing.T) {
	g, err := newOperatorGate(syntheticKey(t))
	if err != nil {
		t.Fatal(err)
	}
	token := g.encodeStamp(datasetStamp{Expires: time.Now().Add(-time.Second).Unix()})
	if _, ok := g.decodeStamp(token); ok {
		t.Fatal("accepted expired pagination token")
	}
}
