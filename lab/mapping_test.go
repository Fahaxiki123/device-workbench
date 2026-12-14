package lab

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"github.com/Fahaxiki123/device-workbench/mapping"
	"github.com/Fahaxiki123/device-workbench/protocol"
	"io"
	"net/http"
	"testing"
	"time"
)

func TestMappingPreviewActualHTTPDoesNotWrite(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	b, err := Start(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	packet, err := codec(protocol.LengthAndSequence).Encode(protocol.Frame{Address: 101, Command: 7, Words: []uint32{25}})
	if err != nil {
		t.Fatal(err)
	}
	remote := http.Client{Timeout: time.Second}
	preview := func(q any, status int) mapping.Projection {
		t.Helper()
		raw, _ := json.Marshal(q)
		resp, err := remote.Post(b.URL()+"/api/mapping/preview", "application/json", bytes.NewReader(raw))
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		data, err := io.ReadAll(resp.Body)
		if err != nil || resp.StatusCode != status {
			t.Fatalf("%d %s %v", resp.StatusCode, data, err)
		}
		var projection mapping.Projection
		if status == 200 {
			if err := json.Unmarshal(data, &projection); err != nil {
				t.Fatal(err)
			}
		}
		return projection
	}
	hexFrame := hex.EncodeToString(packet)
	first := preview(draftPreview{Route: "tcp-v2", Hex: hexFrame}, 200)
	if first.Revision != 1 || len(first.Values) != 1 || *first.Values[0].Number != 25 {
		t.Fatalf("%+v", first)
	}
	factor := 0.1
	draft := mapping.Profile{ID: "scratch", Revision: 3, Command: 7, Words: 1, Fields: []mapping.Field{
		{ID: "measured", Label: "样值", Word: 0, Kind: mapping.I32, Scale: &factor, Unit: "°C"},
	}}
	projected := preview(draftPreview{Route: "tcp-v2", Hex: hexFrame, Draft: &draft}, 200)
	if projected.Profile != "scratch" || *projected.Values[0].Number != 2.5 {
		t.Fatalf("%+v", projected)
	}
	preview(draftPreview{Route: "udp-legacy", Hex: hexFrame}, 422)
	preview(draftPreview{Route: "tcp-v2", Hex: hexFrame[:len(hexFrame)-2]}, 422)
	preview(map[string]string{"route": "tcp-v2", "hex": hexFrame, "apply": "true"}, 400)
	if len(b.profiles.List()) != 2 {
		t.Fatal("preview changed active profiles")
	}
	resp, err := remote.Get(b.URL() + "/api/readings")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var readings []Reading
	if err = json.NewDecoder(resp.Body).Decode(&readings); err != nil || len(readings) != 0 {
		t.Fatal(readings, err)
	}
}
