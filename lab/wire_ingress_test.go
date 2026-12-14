package lab

import (
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/Fahaxiki123/device-workbench/protocol"
	"github.com/Fahaxiki123/device-workbench/storage"
)

type wireStatusFixture struct {
	Active                      bool
	Transport                   string
	Endpoint                    string
	Address                     uint16
	Persisted, Rejected, Failed uint64
}

func wireStatus(t *testing.T, b *Bench, key string) wireStatusFixture {
	t.Helper()
	raw := simHTTP(t, b, "/api/lab/wire-ingress", "GET", key, "", nil, 200)
	var out wireStatusFixture
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func exerciseWireUDP(t *testing.T, b *Bench, db *sql.DB, key string, prior int, edgeCases bool) {
	t.Helper()
	ctx := context.Background()
	if wireStatus(t, b, key).Active {
		t.Fatal("listener started without explicit selection")
	}
	simHTTP(t, b, "/api/lab/wire-ingress", "GET", "", "", nil, 401)
	if edgeCases {
		for _, wrong := range []uint16{101, 303, 600} {
			if _, err := b.StartSyntheticUDP(ctx, wrong); err == nil {
				t.Fatal("unsupported synthetic address accepted", wrong)
			}
		}
	}
	addr, err := b.StartSyntheticUDP(ctx, 404)
	if err != nil {
		t.Fatal(err)
	}
	h, _, err := net.SplitHostPort(addr)
	if err != nil || h != "127.0.0.1" {
		t.Fatal("nonloopback listener", addr, err)
	}
	if _, err = b.StartSyntheticUDP(ctx, 404); err == nil {
		t.Fatal("enabled a second listener")
	}
	initial := wireStatus(t, b, key)
	if !initial.Active || initial.Transport != "udp" || initial.Endpoint != addr || initial.Address != 404 {
		t.Fatal("incorrect route status", initial)
	}
	route := "/api/lab/binding-sources"
	simHTTP(t, b, route, "GET", "", "", nil, 401)
	var sources []storage.LabBindingSource
	if err = json.Unmarshal(simHTTP(t, b, route, "GET", key, "", nil, 200), &sources); err != nil ||
		len(sources) != 3+prior || sources[len(sources)-1].Device != 404 || len(sources[len(sources)-1].Fields) != 2 {
		t.Fatalf("selector exposed an uninstalled source or missed wire source: %v (%v)", sources, err)
	}
	query := map[string]any{"filter": map[string]any{"dataset": "wire_logs", "device": 404}, "limit": 2}
	if edgeCases {
		f := storage.LabDataset{Key: "wire_logs", Label: "自定义终端记录", Columns: []storage.LabColumn{
			{Key: "count_value", Label: "计数", Kind: "number"},
			{Key: "is_on", Label: "开关", Kind: "boolean"},
			{Key: "note", Label: "备注", Kind: "text"},
		}}
		requestDatasets(t, b, "POST", key, b.URL(), &f, 201)
		link := storage.LabBinding{Dataset: f.Key, Device: 404, Fields: []storage.LabFieldLink{
			{Column: "count_value", Field: "count"}, {Column: "is_on", Field: "on"},
		}}
		wrong := link
		wrong.Fields = []storage.LabFieldLink{{Column: "count_value", Field: "on"}}
		requestBinding(t, b, key, wrong, 422)
		wrong = link
		wrong.Device = 500
		requestBinding(t, b, key, wrong, 422)
		requestBinding(t, b, key, link, 201)
	}
	queryHTTP(t, b, "query", key, map[string]any{"filter": map[string]any{"dataset": "wire_logs", "device": 500}, "limit": 2}, 422)
	before := loadPage(t, b, key, query)
	if before.Total != int64(prior) {
		t.Fatal("unexpected rows before receiving", before)
	}
	send, err := net.Dial("udp4", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer send.Close()
	push := func(p []byte) {
		t.Helper()
		if n, e := send.Write(p); e != nil || n != len(p) {
			t.Fatal(n, e)
		}
	}
	legacy, err := hex.DecodeString(legacyGolden)
	if err != nil {
		t.Fatal(err)
	}
	invalid := uint64(0)
	if edgeCases {
		d := legacyWireFixture()
		c, _, err := d.compile()
		if err != nil {
			t.Fatal(err)
		}
		other, err := c.Encode(protocol.Frame{Address: 405, Command: 91, Words: []uint32{17, 0}})
		if err != nil {
			t.Fatal(err)
		}
		badCRC := append([]byte(nil), legacy...)
		badCRC[len(badCRC)-4] ^= 1
		for _, p := range [][]byte{other, badCRC, legacy[:len(legacy)-1], append(append([]byte(nil), legacy...), legacy...), make([]byte, protocol.MaxFrame+35)} {
			push(p)
			invalid++
		}
	}
	failed := uint64(0)
	if edgeCases {
		// Normal storage failure regression: a typed destination constraint
		// aborts projection and must roll back the normalized event as well.
		var number int64
		if err = db.QueryRow("SELECT dataset_number FROM workbench_lab.dataset WHERE dataset_key='wire_logs'").Scan(&number); err != nil || number < 1 {
			t.Fatal(number, err)
		}
		table := fmt.Sprintf("workbench_lab_data.dataset_%d", number)
		if _, err = db.Exec("ALTER TABLE " + table + " ADD CONSTRAINT fixture_project_rejection CHECK(field_count_value < 0)"); err != nil {
			t.Fatal(err)
		}
		push(legacy)
		deadline := time.Now().Add(3 * time.Second)
		for {
			state := wireStatus(t, b, key)
			if state.Failed == 1 && state.Rejected == invalid && state.Persisted == 0 {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("transaction failure was not observable", state)
			}
			time.Sleep(15 * time.Millisecond)
		}
		var total int
		if err = db.QueryRow("SELECT count(*) FROM workbench.telemetry_event WHERE profile_key='wire_404'").Scan(&total); err != nil || total != 0 {
			t.Fatal("partial normalized row remained after projection failure", total, err)
		}
		if _, err = db.Exec("ALTER TABLE " + table + " DROP CONSTRAINT fixture_project_rejection"); err != nil {
			t.Fatal(err)
		}
		failed = 1
	}
	push(legacy)
	deadline := time.Now().Add(3 * time.Second)
	for {
		view := wireStatus(t, b, key)
		if view.Persisted == 1 && view.Rejected == invalid && view.Failed == failed {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("did not persist only the accepted datagram", view)
		}
		time.Sleep(15 * time.Millisecond)
	}
	if err = send.SetReadDeadline(time.Now().Add(80 * time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	var received [8]byte
	if _, err = send.Read(received[:]); err == nil {
		t.Fatal("read-only listener unexpectedly returned data")
	}
	var count, valid, bad int
	if err = db.QueryRow(`SELECT
		(SELECT count(*) FROM workbench.telemetry_event WHERE profile_key='wire_404' AND revision=1),
		count(*) FILTER (WHERE (field_key='count' AND numeric_value=17 AND boolean_value IS NULL)
		                  OR (field_key='on' AND boolean_value=false AND numeric_value IS NULL)),
		count(*) FILTER (WHERE device_id<>'00000000-0000-4000-9000-000000000404' OR revision<>1)
		FROM workbench.telemetry_value WHERE profile_key='wire_404'`).Scan(&count, &valid, &bad); err != nil ||
		count != prior+1 || valid != 2*(prior+1) || bad != 0 {
		t.Fatalf("incorrect normalized persistence %d/%d/%d: %v", count, valid, bad, err)
	}
	page := loadPage(t, b, key, query)
	if page.Total != int64(prior+1) || len(page.Rows) == 0 || page.Rows[0].Device != 404 {
		t.Fatal("custom field filter did not project", page)
	}
	values := page.Rows[0].Values
	if len(values) != 3 || values[0] != float64(17) || values[1] != false || values[2] != nil {
		t.Fatalf("projection lost typed false or fabricated data: %v", values)
	}
	csv := string(queryHTTP(t, b, "export", key, map[string]any{"snapshot": page.Snapshot}, 200))
	if strings.Count(csv, "404,") != prior+1 || !strings.Contains(csv, ",17,false,") {
		t.Fatalf("projection export does not match the query: %q", csv)
	}
	stale := string(queryHTTP(t, b, "export", key, map[string]any{"snapshot": before.Snapshot}, 200))
	if strings.Count(stale, "404,") != prior {
		t.Fatal("old snapshot changed after receive")
	}

}
