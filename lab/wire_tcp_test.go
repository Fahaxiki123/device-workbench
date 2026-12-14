package lab

import (
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/Fahaxiki123/device-workbench/storage"
)

func exerciseWireTCP(t *testing.T, b *Bench, db *sql.DB, key string, prior int) {
	t.Helper()
	ctx := context.Background()
	route := "/api/lab/wire-ingress?transport=tcp"
	status := func() wireStatusFixture {
		t.Helper()
		var s wireStatusFixture
		if e := json.Unmarshal(simHTTP(t, b, route, "GET", key, "", nil, 200), &s); e != nil {
			t.Fatal(e)
		}
		return s
	}
	wait := func(want, reject uint64) {
		t.Helper()
		deadline := time.Now().Add(3 * time.Second)
		for {
			s := status()
			if s.Persisted == want && s.Rejected == reject && s.Failed == 0 {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("TCP expected %d accepted/%d rejected: %+v", want, reject, s)
			}
			time.Sleep(15 * time.Millisecond)
		}
	}
	simHTTP(t, b, route, "GET", "", "", nil, 401)
	if status().Active {
		t.Fatal("TCP automatically enabled")
	}
	for _, address := range []uint16{101, 404, 600} {
		if _, e := b.StartSyntheticTCP(ctx, address); e == nil {
			t.Fatal("unexpected TCP address", address)
		}
	}
	address, e := b.StartSyntheticTCP(ctx, 303)
	if e != nil {
		t.Fatal(e)
	}
	host, _, e := net.SplitHostPort(address)
	s := status()
	if e != nil || host != "127.0.0.1" || !s.Active || s.Transport != "tcp" || s.Address != 303 || s.Endpoint != address ||
		wireStatus(t, b, key).Transport != "udp" {
		t.Fatal(address, s, e)
	}
	if _, e := b.StartSyntheticTCP(ctx, 303); e == nil {
		t.Fatal("duplicate TCP listener")
	}
	if prior == 0 {
		d := storage.LabDataset{Key: "wire_tcp", Label: "TCP 终端记录", Columns: []storage.LabColumn{
			{Key: "delta", Label: "温差", Kind: "number"}, {Key: "temperature", Label: "温度", Kind: "number"}, {Key: "running", Label: "运行", Kind: "boolean"},
		}}
		requestDatasets(t, b, "POST", key, b.URL(), &d, 201)
		requestBinding(t, b, key, storage.LabBinding{Dataset: d.Key, Device: 303, Fields: []storage.LabFieldLink{
			{Column: "delta", Field: "delta"}, {Column: "temperature", Field: "temp"}, {Column: "running", Field: "running"},
		}}, 201)
	}
	query := map[string]any{"filter": map[string]any{"dataset": "wire_tcp", "device": 303}, "limit": 10}
	if before := loadPage(t, b, key, query); before.Total != int64(prior) {
		t.Fatal(before)
	}
	golden, e := hex.DecodeString(bigGolden)
	if e != nil {
		t.Fatal(e)
	}
	conn, e := net.Dial("tcp4", address)
	if e != nil {
		t.Fatal(e)
	}
	defer conn.Close()
	push := func(data []byte) {
		t.Helper()
		if n, e := conn.Write(data); e != nil || n != len(data) {
			t.Fatal(n, e)
		}
	}
	push(golden[:11])
	time.Sleep(25 * time.Millisecond)
	if status().Persisted != 0 {
		t.Fatal("incomplete transport chunk was counted as a frame")
	}
	push(golden[11:])
	wait(1, 0)
	if prior == 0 {
		// A peer interrupted mid-frame cannot contaminate another session's data.
		other, e := net.Dial("tcp4", address)
		if e != nil {
			t.Fatal(e)
		}
		if _, e = other.Write(golden[:11]); e != nil {
			other.Close()
			t.Fatal(e)
		}
		// The first connection can still accept multiple frames in one write.
		push(append(append([]byte(nil), golden...), golden...))
		wait(3, 1)
		if e = other.Close(); e != nil {
			t.Fatal(e)
		}
	}
	if e = conn.SetReadDeadline(time.Now().Add(60 * time.Millisecond)); e != nil {
		t.Fatal(e)
	}
	var unexpected [1]byte
	if n, e := conn.Read(unexpected[:]); n != 0 || e == nil {
		t.Fatal("read-only TCP returned data", n, e)
	}
	want := 4
	if prior == 0 {
		want = 3
	}
	page := loadPage(t, b, key, query)
	if page.Total != int64(want) || len(page.Rows) != want {
		t.Fatal(page)
	}
	for _, r := range page.Rows {
		if r.Device != 303 || len(r.Values) != 3 || r.Values[0] != -5.5 || r.Values[1] != 25.5 || r.Values[2] != true {
			t.Fatal(r)
		}
	}
	csv := string(queryHTTP(t, b, "export", key, map[string]any{"snapshot": page.Snapshot}, 200))
	if strings.Count(csv, "303,") != want || strings.Count(csv, ",-5.5,25.5,true") != want {
		t.Fatal(csv)
	}
	var good, bad int
	if e = db.QueryRow(`SELECT count(*) FILTER (WHERE (field_key='delta' AND numeric_value=-5.5)
  OR (field_key='temp' AND numeric_value=25.5) OR (field_key='running' AND boolean_value=true)),
  count(*) FILTER (WHERE device_id<>'00000000-0000-4000-9000-000000000303' OR revision<>1)
  FROM workbench.telemetry_value WHERE profile_key='wire_303'`).Scan(&good, &bad); e != nil || good != 3*want || bad != 0 {
		t.Fatal(good, bad, e)
	}
}

// This lifecycle regression runs with the PostgreSQL and race test fixture.
func verifyWireLifecycle(t *testing.T, b *Bench, key string) {
	t.Helper()
	const route = "/api/lab/wire-ingress"
	type state struct {
		Active             bool
		Instance, Endpoint string
	}
	status := func(transport string) (out state) {
		t.Helper()
		bts := simHTTP(t, b, route+"?transport="+transport, "GET", key, "", nil, 200)
		if err := json.Unmarshal(bts, &out); err != nil {
			t.Fatal(err)
		}
		return
	}
	before, udp := status("tcp"), status("udp")
	if !before.Active || !udp.Active {
		t.Fatal(before, udp)
	}
	conn, err := net.Dial("tcp4", before.Endpoint)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err = conn.SetReadDeadline(time.Now().Add(2 * time.Second)); err != nil {
		t.Fatal(err)
	}
	stop := map[string]any{"address": 303, "instance": before.Instance}
	simHTTP(t, b, route+"/stop", "POST", key, b.URL(), stop, 200)
	var marker [1]byte
	if n, e := conn.Read(marker[:]); n != 0 || e == nil {
		t.Fatal(n, e)
	}
	if status("tcp").Active || status("udp").Instance != udp.Instance {
		t.Fatal("incorrect stopped listener")
	}
	simHTTP(t, b, route+"/start", "POST", key, b.URL(), map[string]any{"address": 303}, 201)
	replacement := status("tcp")
	if !replacement.Active || replacement.Instance == before.Instance {
		t.Fatal(replacement)
	}
	simHTTP(t, b, route+"/stop", "POST", key, b.URL(), stop, 409)
	if status("tcp").Instance != replacement.Instance {
		t.Fatal("old stop changed the replacement")
	}
	sample := map[string]any{"address": 303, "instance": replacement.Instance, "hex": bigGolden}
	simHTTP(t, b, route+"/sample", "POST", key, b.URL(), sample, 202)
	b.mu.Lock()
	if b.wireTCP.nextSample.IsZero() {
		b.mu.Unlock()
		t.Fatal("sample sent with no rate limit registered")
	}
	// Control the lab clock boundary deterministically for the 429 check.
	b.wireTCP.nextSample = time.Now().Add(10 * time.Second)
	b.mu.Unlock()
	simHTTP(t, b, route+"/sample", "POST", key, b.URL(), sample, 429)
	deadline := time.Now().Add(2 * time.Second)
	for {
		out := simHTTP(t, b, route+"?transport=tcp", "GET", key, "", nil, 200)
		var got wireStatusFixture
		err := json.Unmarshal(out, &got)
		if err != nil || got.Failed != 0 || got.Rejected != 0 || got.Persisted > 1 {
			t.Fatal(got, err)
		}
		if got.Persisted == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("synthetic TCP sample did not reach storage")
		}
		time.Sleep(15 * time.Millisecond)
	}
}
