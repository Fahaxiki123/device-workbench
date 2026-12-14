package lab

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Fahaxiki123/device-workbench/protocol"
)

func readHistory(t *testing.T, b *Bench, query string, status int) historyResult {
	t.Helper()
	resp, err := (&http.Client{Timeout: time.Second}).Get(b.URL() + "/api/history?" + query)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != status {
		t.Fatalf("unexpected status %d, expected %d", resp.StatusCode, status)
	}
	var result historyResult
	if status == 200 {
		if err = json.NewDecoder(resp.Body).Decode(&result); err != nil {
			t.Fatal(err)
		}
	}
	return result
}

func awaitSamples(t *testing.T, b *Bench, device string, latest, firstValue uint64) historyResult {
	t.Helper()
	until := time.Now().Add(2 * time.Second)
	for time.Now().Before(until) {
		h := readHistory(t, b, "device="+device+"&limit=2", 200)
		if len(h.Rows) > 0 && h.Rows[0].Samples == latest && uint64(h.Rows[0].Value) == firstValue {
			return h
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("sample %d for device %s never appeared", latest, device)
	return historyResult{}
}

func TestJournalPreservesSeparateDeviceSamplesAcrossRestart(t *testing.T) {
	ctx := context.Background()
	file := filepath.Join(t.TempDir(), "demo.journal")
	b, err := StartWithJournal(ctx, file)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	if second, err := StartWithJournal(ctx, file); err == nil {
		second.Close()
		t.Fatal("two live writers locked the same path")
	}
	if err := b.SamplePair(ctx, 25); err != nil {
		t.Fatal(err)
	}
	awaitSamples(t, b, "101", 1, 25)
	awaitSamples(t, b, "202", 1, 85)
	if err := b.SamplePair(ctx, 28); err != nil {
		t.Fatal(err)
	}
	awaitSamples(t, b, "101", 2, 28)
	awaitSamples(t, b, "202", 2, 88)
	b.Close()

	b2, err := StartWithJournal(ctx, file)
	if err != nil {
		t.Fatal(err)
	}
	defer b2.Close()
	v := readHistory(t, b2, "device=101&limit=2", 200)
	if !v.Healthy || v.Storage != "lab-file" || len(v.Rows) != 2 || v.Rows[0].Value != 28 ||
		v.Rows[1].Value != 25 || v.Rows[1].Projection.Revision != 1 ||
		*v.Rows[1].Projection.Values[0].Number != 25 {
		t.Fatalf("bad persisted samples %#v", v)
	}
	u := readHistory(t, b2, "device=202&limit=1", 200)
	if len(u.Rows) != 1 || u.Rows[0].Device != 202 || u.Rows[0].Value != 88 {
		t.Fatalf("bad device filter %#v", u)
	}
	readHistory(t, b2, "device=999", 400)
	readHistory(t, b2, "device=101&limit=257", 400)
	if err := b2.SamplePair(ctx, 30); err != nil {
		t.Fatal(err)
	}
	awaitSamples(t, b2, "101", 3, 30)
	awaitSamples(t, b2, "202", 3, 90)
}

func TestJournalDamageIsNotSilentlyDiscarded(t *testing.T) {
	file := filepath.Join(t.TempDir(), "demo.journal")
	b, err := StartWithJournal(context.Background(), file)
	if err != nil {
		t.Fatal(err)
	}
	b.accept("tcp-v2", protocol.Frame{Address: 101, Command: 7, Words: []uint32{25}})
	b.Close()
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	bad := bytes.Replace(raw, []byte(`"value":25`), []byte(`"value":29`), 1)
	if bytes.Equal(bad, raw) {
		t.Fatal("fixture never modified")
	}
	for _, damage := range [][]byte{nil, bad, raw[:len(raw)-3], append(append([]byte(nil), raw...), raw[len(journalMagic):]...)} {
		if err = os.WriteFile(file, damage, 0600); err != nil {
			t.Fatal(err)
		}
		if other, err := StartWithJournal(context.Background(), file); err == nil {
			other.Close()
			t.Fatal("accepted damaged synthetic journal")
		}
		left, err := os.ReadFile(file)
		if err != nil || !bytes.Equal(left, damage) {
			t.Fatal("journal was modified on read failure", err)
		}
		if _, err := os.Stat(file + ".lock"); !os.IsNotExist(err) {
			t.Fatalf("failed open leaked a lock: %v", err)
		}
	}
}

func TestFailedAppendNeverUpdatesLatestOrHistory(t *testing.T) {
	b, err := StartWithJournal(context.Background(), filepath.Join(t.TempDir(), "full.journal"))
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	b.accept("tcp-v2", protocol.Frame{Address: 101, Command: 7, Words: []uint32{25}})
	b.mu.Lock()
	b.journal.size = journalMaxBytes
	b.mu.Unlock()
	for i := 0; i < 2; i++ {
		b.accept("tcp-v2", protocol.Frame{Address: 101, Command: 7, Words: []uint32{26}})
	}
	h := readHistory(t, b, "device=101", 200)
	if h.Healthy || len(h.Rows) != 1 || h.Rows[0].Samples != 1 || h.Rows[0].Value != 25 {
		t.Fatalf("write failure leaked a new value: %#v", h)
	}
}
