# PostgreSQL 16 storage groundwork

`migrations/001_telemetry.sql` creates a standalone schema. Events are scoped by
site, terminal, and a stable ingestion ID. Actual sampled fields are stored
separately and linked to the exact schema revision and type. There is no
forward-fill: a motor-only frame must not add another temperature observation.

Test on a new, disposable PostgreSQL 16 database as its schema owner. Use a
local server and a dedicated test database; do not supply a production URL.
With the connection already pointing to that database:

```sh
psql -X --single-transaction -v ON_ERROR_STOP=1 -f storage/migrations/001_telemetry.sql
psql -X -v ON_ERROR_STOP=1 -f storage/testdata/001_assertions.sql
```

The assertions run in a transaction and roll back inserted fixtures. Migration
001 deliberately fails on a second application; the migration runner does
record and verify applied versions. The opted-in loopback simulator uses this
schema and separate lab-only tables for versioned user-defined schemas and
synthetic bindings. Foreign keys enforce data consistency, not production
permissions. Do not expose this local lab database or gateway externally.

The Go data path adds a versioned migration ledger and transactional writes.
To exercise the adapter against a **separate, empty database named
`dw_test`**, supply its local connection string in
`DEVICEWORKBENCH_TEST_POSTGRES` and run `go test -race ./storage -count=1`.
Do not preapply the migration in that database: the test controls it itself
and deliberately modifies its test-only migration ledger at the end.
Regular unit tests skip database integration when that variable is unset.
