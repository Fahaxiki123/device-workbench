package lab

import (
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"strings"
	"testing"

	"github.com/Fahaxiki123/device-workbench/protocol"
	"github.com/Fahaxiki123/device-workbench/storage"
)

const wireCatalogRoute = "/api/lab/wire-templates"

func readWireCatalog(t *testing.T, b *Bench, key string) []storage.LabWireTemplate {
	t.Helper()
	var rows []storage.LabWireTemplate
	raw := simHTTP(t, b, wireCatalogRoute, "GET", key, "", nil, 200)
	if err := json.Unmarshal(raw, &rows); err != nil || rows == nil || strings.Contains(string(raw), "\"hex\"") {
		t.Fatal("invalid template catalog", err)
	}
	return rows
}

func exerciseWireCatalog(t *testing.T, b *Bench, db *sql.DB, key string) {
	t.Helper()
	const route = wireCatalogRoute
	first, second := wireFixture(), legacyWireFixture()
	post := func(d wireDraft, status int) {
		t.Helper()
		raw := simHTTP(t, b, route, "POST", key, b.URL(), d, status)
		if strings.Contains(string(raw), "\"hex\"") {
			t.Fatal("raw frame in response")
		}
	}
	simHTTP(t, b, route, "GET", "", "", nil, 401)
	simHTTP(t, b, route, "POST", "", b.URL(), first, 401)
	simHTTP(t, b, route, "POST", key, "http://invalid.example", first, 403)
	bad := wireFixture()
	bad.Address = 404
	post(bad, 422)
	post(first, 201)
	post(second, 201)
	bad = wireFixture()
	bad.Fields[0].Label = "Cannot replace original"
	post(bad, 409)
	draftAt := func(address uint16) wireDraft {
		d := wireFixture()
		d.Address = address
		codec, _, err := d.compile()
		if err != nil {
			t.Fatal(err)
		}
		bytes, err := codec.Encode(protocol.Frame{Address: address, Command: 42, Words: []uint32{0xfffffff1, 0x41cc0000, 1}})
		if err != nil {
			t.Fatal(err)
		}
		d.Hex = hex.EncodeToString(bytes)
		return d
	}
	post(draftAt(101), 422)
	for i := 0; i < storage.LabWireTemplateLimit-2; i++ {
		post(draftAt(uint16(500+i)), 201)
	}
	post(draftAt(600), 409)
	verifyWireCatalog(t, b, key)
	var raw, foreign int
	if err := db.QueryRow("SELECT count(*) FILTER (WHERE definition ? 'hex'), (SELECT count(*) FROM workbench.device) FROM workbench_lab.wire_template").Scan(&raw, &foreign); err != nil || raw != 0 || foreign != 2 {
		t.Fatal("template persisted sample data or created a device", raw, foreign, err)
	}
}

func verifyWireCatalog(t *testing.T, b *Bench, key string) {
	t.Helper()
	rows := readWireCatalog(t, b, key)
	if len(rows) != storage.LabWireTemplateLimit || rows[0].Address != 303 || rows[0].Revision != 1 ||
		rows[0].Fields[0].Label != "温差" || rows[1].Address != 404 || rows[1].Layout != "legacy" {
		t.Fatal("template absent or replaced after restart", rows)
	}
}
