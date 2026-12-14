package lab

import (
	"context"
	"database/sql"
	"os"
	"testing"
	"time"

	"github.com/Fahaxiki123/device-workbench/mapping"
	"github.com/Fahaxiki123/device-workbench/protocol"
	"github.com/Fahaxiki123/device-workbench/storage"
)

func TestActualPostgresSimulatorToHistoryAndRestart(t *testing.T) {
	dsn := os.Getenv("DEVICEWORKBENCH_TEST_PG_LAB")
	if dsn == "" {
		t.Skip("use an empty local dw_lab database")
	}
	ctx := context.Background()
	conn, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()

	// Open the normal product entry point, not a fixture repository.
	key := syntheticKey(t)
	b, err := StartWithPostgresOperator(ctx, dsn, key)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	if t1 := readHistory(t, b, "device=101", 200); len(t1.Rows) != 0 || t1.Storage != "postgres-lab" {
		t.Fatal("the PostgreSQL lab fixture requires a fresh database")
	}
	if second, err := StartWithPostgres(ctx, dsn); err == nil {
		second.Close()
		t.Fatal("same lab database allowed two live writers")
	}
	exerciseWireCatalog(t, b, conn, key)
	exerciseSimControlHTTP(t, b, key)
	if after := readHistory(t, b, "device=101", 200); len(after.Rows) != 0 {
		t.Fatal("simulated control created TCP telemetry")
	}
	if after := readHistory(t, b, "device=202", 200); len(after.Rows) != 0 {
		t.Fatal("simulated control created UDP telemetry")
	}
	if err = b.SamplePair(ctx, 25); err != nil {
		t.Fatal(err)
	}
	x := awaitSamples(t, b, "101", 1, 25)
	y := awaitSamples(t, b, "202", 1, 85)
	if x.Storage != "postgres-lab" || y.Storage != "postgres-lab" || !x.Healthy || !y.Healthy {
		t.Fatal("the app did not read healthy database-backed values")
	}
	var persisted int
	if err = conn.QueryRow("SELECT count(*) FROM workbench.telemetry_value").Scan(&persisted); err != nil || persisted != 2 {
		t.Fatalf("expected both routes persisted in PostgreSQL, got %d (%v)", persisted, err)
	}
	next, _ := b.profiles.Get("tcp_v2")
	next.Revision = 2
	next.Fields[0].Label = "Renamed fixture reading"
	scale := 0.1
	next.Fields = append(next.Fields, mapping.Field{ID: "derived", Label: "Scaled", Word: 0, Kind: mapping.U32, Scale: &scale})
	assertEditorPage(t, b, true, key)
	verifyDatasetCreation(t, b, conn, key)
	bind := storage.LabBinding{Dataset: "station_logs", Device: 101, Fields: []storage.LabFieldLink{{Column: "temperature", Field: "reading"}}}
	requestBinding(t, b, "", bind, 401)
	wrong := bind
	wrong.Fields = []storage.LabFieldLink{{Column: "active", Field: "reading"}}
	requestBinding(t, b, key, wrong, 422)
	requestBinding(t, b, key, bind, 201)
	requestBinding(t, b, key, bind, 409)
	bind.Device = 202
	requestBinding(t, b, key, bind, 201)
	body := profileWrite{Route: "tcp-v2", ExpectedRevision: 1, Profile: next}
	if code := postProfile(t, b, "", b.URL(), "", "application/json", body); code != 401 {
		t.Fatalf("missing key gave %d", code)
	}
	if code := postProfile(t, b, syntheticKey(t), b.URL(), "", "application/json", body); code != 401 {
		t.Fatalf("wrong key gave %d", code)
	}
	if code := postProfile(t, b, key, "http://invalid.example", "", "application/json", body); code != 403 {
		t.Fatalf("wrong origin gave %d", code)
	}
	if code := postProfile(t, b, key, "", "", "application/json", body); code != 403 {
		t.Fatalf("missing origin gave %d", code)
	}
	if code := postProfile(t, b, key, b.URL(), "invalid.example", "application/json", body); code != 403 {
		t.Fatalf("wrong host gave %d", code)
	}
	if code := postProfile(t, b, key, b.URL(), "", "text/plain", body); code != 415 {
		t.Fatalf("wrong content type gave %d", code)
	}
	if p, _ := b.profiles.Get("tcp_v2"); p.Revision != 1 {
		t.Fatal("rejected request changed the configuration")
	}
	mismatch := body
	mismatch.Route = "udp-legacy"
	if code := postProfile(t, b, key, b.URL(), "", "application/json", mismatch); code != 422 {
		t.Fatalf("wrong route gave %d", code)
	}
	if code := postProfile(t, b, key, b.URL(), "", "application/json", body); code != 200 {
		t.Fatalf("valid save gave %d", code)
	}
	if code := postProfile(t, b, key, b.URL(), "", "application/json", body); code != 409 {
		t.Fatalf("stale save gave %d", code)
	}
	forbidden, _ := b.profiles.Get("tcp_v2")
	forbidden.Revision = 3
	forbidden.Fields[0].Unit = "different_measure"
	if code := postProfile(t, b, key, b.URL(), "", "application/json", profileWrite{"tcp-v2", 2, forbidden}); code != 422 {
		t.Fatalf("changed semantics gave %d", code)
	}
	b.Close()
	// Recreate the shape used by the previous checkpoint, before pagination.
	if _, err = conn.Exec("ALTER TABLE workbench_lab_data.dataset_1 DROP COLUMN dw_row_no; ALTER TABLE workbench_lab.dataset DROP COLUMN schema_revision; ALTER TABLE workbench_lab.dataset_binding DROP COLUMN binding_revision"); err != nil {
		t.Fatal(err)
	}
	reopened, err := StartWithPostgres(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	assertEditorPage(t, reopened, false, key)
	requestDatasets(t, reopened, "GET", key, "", nil, 404)
	if rows, err := reopened.pg.Datasets(ctx); err != nil || len(rows) != 1 || rows[0].Key != "station_logs" {
		t.Fatalf("dataset definition was not restored: %#v %v", rows, err)
	}
	if code := postProfile(t, reopened, key, reopened.URL(), "", "application/json", body); code != 404 {
		t.Fatalf("operator endpoint present without opt-in: %d", code)
	}
	if r := readHistory(t, reopened, "device=202", 200); len(r.Rows) != 1 || r.Rows[0].Value != 85 {
		t.Fatalf("missing persisted terminal record: %#v", r)
	}
	active, _ := reopened.profiles.Get("tcp_v2")
	if active.Revision != 2 || active.Fields[0].Label != "Renamed fixture reading" {
		t.Fatalf("profile not restored: %#v", active)
	}
	if other, _ := reopened.profiles.Get("udp_legacy"); other.Revision != 1 {
		t.Fatal("unrelated route profile changed")
	}
	if err = reopened.SamplePair(ctx, 30); err != nil {
		t.Fatal(err)
	}
	tcp := awaitSamples(t, reopened, "101", 2, 30)
	udp := awaitSamples(t, reopened, "202", 2, 90)
	if len(tcp.Rows) != 2 || len(udp.Rows) != 2 || tcp.Rows[1].Value != 25 || udp.Rows[1].Value != 85 {
		t.Fatal("restart lost history or mixed devices")
	}

	if tcp.Rows[0].Projection.Revision != 2 || len(tcp.Rows[0].Projection.Values) != 2 ||
		tcp.Rows[1].Projection.Revision != 1 || len(tcp.Rows[1].Projection.Values) != 1 ||
		udp.Rows[0].Projection.Revision != 1 {
		t.Fatal("incorrect revision attached to persisted samples")
	}
	if got := tcp.Rows[0].Projection.Values[0]; got.ID != "derived" || got.Number == nil || *got.Number != 3 {
		t.Fatalf("newly configured field missing: %#v", got)
	}
	verifyBoundRows(t, conn)
	// Use a test-only constraint to force DB write failure; a new event
	// and its values must not leak through or appear as accepted UI data.
	if _, err = conn.Exec(`ALTER TABLE workbench_lab_data.dataset_1 ADD CONSTRAINT fixture_no_hot_value CHECK (field_temperature <> 31)`); err != nil {
		t.Fatal(err)
	}
	reopened.accept("tcp-v2", protocol.Frame{Address: 101, Command: 7, Words: []uint32{31}})
	h := readHistory(t, reopened, "device=101", 200)
	if h.Healthy || len(h.Rows) != 2 || h.Rows[0].Value != 30 {
		t.Fatalf("failed sample was shown: %#v", h)
	}
	if err = conn.QueryRow("SELECT count(*) FROM workbench.telemetry_event").Scan(&persisted); err != nil || persisted != 4 {
		t.Fatalf("partial transaction survived: %d (%v)", persisted, err)
	}
	verifyBoundRows(t, conn)
	// A sparse status-like event can be stored normally without inventing a
	// new observation in a table that only maps the absent reading field.
	derived := 3.2
	sparse := storage.LabReading{Raw: 32, Sequence: 3, Event: storage.Event{
		ID: "00000000-0000-4000-8000-000000000405", Profile: "tcp_v2", Revision: 2, ReceivedAt: time.Now().UTC(),
		Values: []mapping.Value{{ID: "derived", Kind: mapping.U32, Number: &derived}},
	}}
	if err = reopened.pg.Append(ctx, 101, sparse); err != nil {
		t.Fatal(err)
	}
	verifyBoundRows(t, conn)
	if _, err = conn.Exec("ALTER TABLE workbench_lab_data.dataset_1 DROP CONSTRAINT fixture_no_hot_value"); err != nil {
		t.Fatal(err)
	}
	reopened.Close()
	queryBench, err := StartWithPostgresOperator(ctx, dsn, key)
	if err != nil {
		t.Fatal(err)
	}
	defer queryBench.Close()
	verifyWireCatalog(t, queryBench, key)
	verifyDatasetColumnChanges(t, queryBench, conn, key)
	verifyDatasetQuery(t, queryBench, conn, key)
	queryBench.Close()
	final, err := StartWithPostgresOperator(ctx, dsn, key)
	if err != nil {
		t.Fatal(err)
	}
	defer final.Close()
	if tables := requestDatasets(t, final, "GET", key, "", nil, 200); len(tables) != 1 || tables[0].Revision != 3 || len(tables[0].Columns) != 4 {
		t.Fatal("schema did not persist", tables)
	}
	if err := final.SamplePair(ctx, 38); err != nil {
		t.Fatal(err)
	}
	awaitSamples(t, final, "101", 4, 38)
	awaitSamples(t, final, "202", 3, 98)
	newRows := loadPage(t, final, key, map[string]any{"filter": map[string]any{"dataset": "station_logs", "from": time.Now().UTC().Add(-time.Hour)}, "limit": 2})
	if !matchesLatestDatasetPair(newRows.LabDatasetPage, 4, 38, 98) {
		t.Fatal("mapping was not preserved", newRows)
	}
	verifyBindingExtension(t, final, conn, key)
	if err = final.SamplePair(ctx, 40); err != nil {
		t.Fatal(err)
	}
	awaitSamples(t, final, "101", 5, 40)
	awaitSamples(t, final, "202", 4, 100)
	final.Close()
	advanced, err := StartWithPostgresOperator(ctx, dsn, key)
	if err != nil {
		t.Fatal(err)
	}
	defer advanced.Close()
	if restored := fetchFixtureBinding(t, advanced, key, "101", 200); restored.Revision != 2 || len(restored.Fields) != 2 {
		t.Fatal(restored)
	}
	if err = advanced.SamplePair(ctx, 50); err != nil {
		t.Fatal(err)
	}
	awaitSamples(t, advanced, "101", 6, 50)
	awaitSamples(t, advanced, "202", 5, 110)
	var scaled []float64
	rows, err := conn.Query("SELECT field_scaled FROM workbench_lab_data.dataset_1 WHERE field_scaled IS NOT NULL ORDER BY field_temperature")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var v float64
		if err = rows.Scan(&v); err != nil {
			t.Fatal(err)
		}
		scaled = append(scaled, v)
	}
	if rows.Err() != nil || len(scaled) != 2 || scaled[0] != 4 || scaled[1] != 5 {
		t.Fatal("new mapping should affect only future TCP rows", scaled, rows.Err())
	}
	if err := rows.Close(); err != nil {
		t.Fatal(err)
	}
	verifyDatasetSummary(t, advanced, conn, key)
	verifyDashboardSave(t, advanced, key)
	advanced.Close()
	restoredBoard, err := StartWithPostgresOperator(ctx, dsn, key)
	if err != nil {
		t.Fatal(err)
	}
	defer restoredBoard.Close()
	validateDashboard(t, restoredBoard, key, 4.5, 2)
	if err = restoredBoard.SamplePair(ctx, 60); err != nil {
		t.Fatal(err)
	}
	awaitSamples(t, restoredBoard, "101", 7, 60)
	awaitSamples(t, restoredBoard, "202", 6, 120)
	validateDashboard(t, restoredBoard, key, 5, 3)
	exerciseWireUDP(t, restoredBoard, conn, key, 0, true)
	exerciseWireTCP(t, restoredBoard, conn, key, 0)
	restoredBoard.Close()
	resumed, err := StartWithPostgresOperator(ctx, dsn, key)
	if err != nil {
		t.Fatal(err)
	}
	defer resumed.Close()
	exerciseWireUDP(t, resumed, conn, key, 1, false)
	exerciseWireTCP(t, resumed, conn, key, 3)
	verifyWireLifecycle(t, resumed, key)
}

func TestPostgresLabConfigMustBeExplicitAndLocalOnly(t *testing.T) {
	for _, dsn := range []string{"", "host=127.0.0.2 dbname=dw_lab sslmode=disable password=synthetic",
		"host=127.0.0.1 dbname=existing sslmode=disable password=synthetic",
		"host=127.0.0.1,127.0.0.1 dbname=dw_lab sslmode=disable password=synthetic",
		"host=127.0.0.1 dbname=dw_lab sslmode=prefer password=synthetic"} {
		if b, err := StartWithPostgres(context.Background(), dsn); err == nil {
			b.Close()
			t.Fatal("accepted a configuration outside the isolated lab policy")
		}
	}
}
