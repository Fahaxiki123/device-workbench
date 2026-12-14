package lab

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/Fahaxiki123/device-workbench/storage"
)

func TestViewerSettingsAndSnapshotScope(t *testing.T) {
	opKey := strings.Repeat("10", 32)
	keyA, keyB := strings.Repeat("20", 32), strings.Repeat("30", 32)
	op, err := newOperatorGate(opKey)
	if err != nil {
		t.Fatal(err)
	}
	settings := func(a, b string) string {
		raw, _ := json.Marshal([]map[string]any{
			{"key": a, "dataset": "measure", "device": 303},
			{"key": b, "dataset": "measure", "device": 303},
		})
		return string(raw)
	}
	for _, bad := range []string{
		"[]", settings(keyA, keyA), settings(opKey, keyA), settings(keyA, keyB) + " []",
		`[{"key":"` + keyA + `","dataset":"measure","device":0}]`,
		`[{"key":"` + keyA + `","dataset":"measure","device":303,"role":"admin"}]`,
		`[{"key":"` + keyA + `","dataset":"in valid","device":303}]`,
	} {
		if _, e := readViewerConfig(bad, op); e == nil || strings.Contains(e.Error(), keyA) {
			t.Fatal("invalid fixture accepted or key disclosed")
		}
	}
	v, err := readViewerConfig(settings(keyA, keyB), op)
	if err != nil || len(v) != 2 {
		t.Fatal(err)
	}
	sample := datasetStamp{Query: storage.LabQuery{Dataset: "measure", Device: 303}, Revision: 1, Expires: time.Now().Add(time.Minute).Unix()}
	token := v[0].gate.encodeStamp(sample)
	if _, ok := v[0].decode(token); !ok {
		t.Fatal("own valid scope rejected")
	}
	if _, ok := v[1].decode(token); ok {
		t.Fatal("another account accepted a snapshot even with the same grant")
	}
	if _, ok := op.decodeStamp(token); ok {
		t.Fatal("operator accepted a viewer snapshot")
	}
	sample.Query.Device = 304
	if _, ok := v[0].decode(v[0].gate.encodeStamp(sample)); ok {
		t.Fatal("scope not rechecked after validating signature")
	}
	if (datasetAccess{}).allows(sample.Query) {
		t.Fatal("missing principal unexpectedly has access")
	}
}
