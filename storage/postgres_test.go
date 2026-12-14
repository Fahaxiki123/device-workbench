package storage

import (
	"context"
	"database/sql"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/Fahaxiki123/device-workbench/mapping"
	_ "github.com/jackc/pgx/v5/stdlib"
)

func TestPostgresTransactions(t *testing.T) {
	dsn := os.Getenv("DEVICEWORKBENCH_TEST_POSTGRES")
	if dsn == "" {
		t.Skip("use a new disposable database named dw_test to exercise PostgreSQL")
	}
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	var name string
	var schemas int
	if err := db.QueryRowContext(ctx, "SELECT current_database(), count(*) FROM pg_namespace WHERE nspname IN ('workbench','workbench_deploy')").Scan(&name, &schemas); err != nil {
		t.Fatal(err)
	}
	if name != "dw_test" || schemas != 0 {
		t.Fatal("refusing to use a non-disposable or previously migrated database")
	}
	var wg sync.WaitGroup
	migration := make(chan error, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			migration <- Migrate(ctx, db)
		}()
	}
	wg.Wait()
	close(migration)
	for err := range migration {
		if err != nil {
			t.Fatal(err)
		}
	}

	a := Scope{"00000000-0000-4000-8000-000000000001", "00000000-0000-4000-8000-000000000101"}
	b := Scope{"00000000-0000-4000-8000-000000000002", a.Device}
	p := mapping.Profile{ID: "fixture", Revision: 1, Command: 7, Words: 2,
		Fields: []mapping.Field{{ID: "temperature", Label: "温度", Unit: "C", Word: 0, Kind: mapping.F32},
			{ID: "motor", Label: "电机", Word: 1, Kind: mapping.Bool}}}
	for _, scope := range []Scope{a, b} {
		if _, err = db.ExecContext(ctx, "INSERT INTO workbench.site VALUES ($1,'Synthetic Site')", scope.Site); err != nil {
			t.Fatal(err)
		}
		if _, err = db.ExecContext(ctx, "INSERT INTO workbench.device VALUES ($1,$2,'Synthetic Device')", scope.Site, scope.Device); err != nil {
			t.Fatal(err)
		}
		if err = InstallProfile(ctx, db, scope.Site, p); err != nil {
			t.Fatal(err)
		}
	}

	at := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	one := "00000000-0000-4000-8000-000000000201"
	status := "00000000-0000-4000-8000-000000000202"
	retry := "00000000-0000-4000-8000-000000000203"
	n, other, next, on := 20.0, 99.0, 30.0, true
	sampled := func(value *float64) mapping.Value {
		return mapping.Value{ID: "temperature", Kind: mapping.F32, Number: value}
	}
	e := Event{ID: one, Profile: "fixture", Revision: 1, ReceivedAt: at, Values: []mapping.Value{sampled(&n)}}
	if err = Record(ctx, db, a, e); err != nil {
		t.Fatal(err)
	}
	otherSite := e
	otherSite.Values = []mapping.Value{sampled(&other)}
	if err = Record(ctx, db, b, otherSite); err != nil {
		t.Fatal(err)
	}
	if err = Record(ctx, db, a, otherSite); err == nil {
		t.Fatal("duplicate replaced original reading")
	}
	state := Event{ID: status, Profile: "fixture", Revision: 1, ReceivedAt: at.Add(time.Second),
		Values: []mapping.Value{{ID: "motor", Kind: mapping.Bool, Boolean: &on}}}
	if err = Record(ctx, db, a, state); err != nil {
		t.Fatal(err)
	}
	newer := Event{ID: retry, Profile: "fixture", Revision: 1, ReceivedAt: at.Add(2 * time.Second),
		Values: []mapping.Value{sampled(&next), {ID: "unknown", Kind: mapping.F32, Number: &next}}}
	if err = Record(ctx, db, a, newer); err == nil {
		t.Fatal("invalid field should roll back event and previous field")
	}
	newer.Values = newer.Values[:1]
	if err = Record(ctx, db, a, newer); err != nil {
		t.Fatalf("earlier failed write left an event behind: %v", err)
	}
	rows, err := RecentField(ctx, db, a, "fixture", "temperature", 3)
	if err != nil || len(rows) != 2 || rows[0].Event != retry || *rows[0].Value.Number != 30 ||
		rows[1].Event != one || *rows[1].Value.Number != 20 || rows[1].Value.Label != "温度" {
		t.Fatalf("unexpected scoped samples %#v: %v", rows, err)
	}
	rows, err = RecentField(ctx, db, b, "fixture", "temperature", 3)
	if err != nil || len(rows) != 1 || *rows[0].Value.Number != 99 {
		t.Fatalf("unexpected other-site samples %#v: %v", rows, err)
	}
	if _, err = db.ExecContext(ctx, "UPDATE workbench_deploy.schema_migration SET sha256='changed'"); err != nil {
		t.Fatal(err)
	}
	if err = Migrate(ctx, db); err == nil {
		t.Fatal("migration accepted altered checksum")
	}
}
