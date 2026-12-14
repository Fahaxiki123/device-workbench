package lab

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Fahaxiki123/device-workbench/mapping"
	"github.com/Fahaxiki123/device-workbench/protocol"
)

// Golden frames originate from independent byte construction, not the codec
// under test. They vary both address and command from the built-in lab.
const bigGolden = "81F1001A012F002A0000FFFFFFF141CC000000000001142FE181"
const legacyGolden = "42A094015B001100000000000000ED34C05A"

func wireFixture() wireDraft {
	command, scale := uint16(42), 0.5
	return wireDraft{Hex: bigGolden, WireTemplate: mapping.WireTemplate{Layout: "v2", Order: "big", Head: "81F1", Tail: "E181", Address: 303,
		Command: &command, Words: 3,
		Fields: []mapping.Field{
			{ID: "delta", Label: "温差", Unit: "°C", Word: 0, Kind: mapping.I32, Scale: &scale, Offset: 2},
			{ID: "temp", Label: "温度", Word: 1, Kind: mapping.F32, Unit: "°C"},
			{ID: "running", Label: "运行", Word: 2, Kind: mapping.Bool},
		}}}
}

func legacyWireFixture() wireDraft {
	command := uint16(91)
	return wireDraft{Hex: legacyGolden, WireTemplate: mapping.WireTemplate{Layout: "legacy", Order: "little", Head: "42A0", Tail: "C05A", Address: 404,
		Command: &command, Words: 2,
		Fields: []mapping.Field{
			{ID: "count", Label: "计数", Word: 0, Kind: mapping.U32},
			{ID: "on", Label: "开关", Word: 1, Kind: mapping.Bool},
		}}}
}

func TestConfigurableWirePreviewHTTP(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	b, err := Start(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	client := &http.Client{Timeout: 3 * time.Second}
	send := func(t *testing.T, value any, origin string, status int) []byte {
		t.Helper()
		raw, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		req, err := http.NewRequest("POST", b.URL()+"/api/mapping/wire-preview", bytes.NewReader(raw))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Origin", origin)
		req.Header.Set("Content-Type", "application/json")
		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		var body json.RawMessage
		if err = json.NewDecoder(res.Body).Decode(&body); err != nil || res.StatusCode != status ||
			res.Header.Get("Access-Control-Allow-Origin") != "" {
			t.Fatalf("got %d: %s: %v, expected %d", res.StatusCode, body, err, status)
		}
		return body
	}
	type result struct {
		mapping.Projection
		Address uint16 `json:"address"`
		Mode    string `json:"mode"`
	}
	first, second := wireFixture(), legacyWireFixture()
	for _, d := range []wireDraft{first, second} {
		var v result
		if err := json.Unmarshal(send(t, d, b.URL(), 200), &v); err != nil || v.Address != d.Address ||
			v.Mode != "preview-only" || len(v.Values) != len(d.Fields) {
			t.Fatal(v, err)
		}
		if d.Layout == "v2" {
			if n := v.Values[0].Number; n == nil || *n != -5.5 || v.Values[1].Number == nil ||
				*v.Values[1].Number != 25.5 || v.Values[2].Boolean == nil || !*v.Values[2].Boolean {
				t.Fatal("incorrect big-endian projection", v)
			}
		} else if v.Values[0].Number == nil || *v.Values[0].Number != 17 || v.Values[1].Boolean == nil || *v.Values[1].Boolean {
			t.Fatal("incorrect legacy projection", v)
		}
	}
	for _, tc := range []struct {
		name string
		bad  func(*wireDraft)
	}{
		{"wrong byte order", func(d *wireDraft) { d.Order = "little" }},
		{"unknown byte order", func(d *wireDraft) { d.Order = "host" }},
		{"unknown layout", func(d *wireDraft) { d.Layout = "custom" }},
		{"bad header", func(d *wireDraft) { d.Head = "F100" }},
		{"same markers", func(d *wireDraft) { d.Tail = d.Head }},
		{"wrong address", func(d *wireDraft) { d.Address++ }},
		{"CRC mismatched", func(d *wireDraft) { d.Hex = strings.Replace(d.Hex, "142F", "142E", 1) }},
		{"correct CRC but not telemetry", func(d *wireDraft) { d.Hex = "81F1001A012F002A0003FFFFFFF141CC000000000001D72AE181" }},
		{"correct CRC but not boolean", func(d *wireDraft) { d.Hex = "81F1001A012F002A0000FFFFFFF141CC000000000002156FE181" }},
		{"wrong command", func(d *wireDraft) { *d.Command = 43 }},
		{"missing command", func(d *wireDraft) { d.Command = nil }},
		{"wrong payload length", func(d *wireDraft) { d.Words++ }},
		{"duplicate field id", func(d *wireDraft) { d.Fields[1].ID = d.Fields[0].ID }},
		{"slot out of bounds", func(d *wireDraft) { d.Fields[1].Word = d.Words }},
		{"two frames in preview", func(d *wireDraft) { d.Hex += d.Hex }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := wireFixture()
			tc.bad(&d)
			send(t, d, b.URL(), 422)
		})
	}
	send(t, first, "https://unrelated.invalid", 403)
	send(t, first, "", 403)
	send(t, map[string]any{"extra": true}, b.URL(), 400)
	first.Hex = strings.Repeat("ab", 4*protocol.MaxFrame+1)
	send(t, first, b.URL(), 400)
	res, err := client.Get(b.URL() + "/api/readings")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var rows []Reading
	if err = json.NewDecoder(res.Body).Decode(&rows); err != nil || len(rows) != 0 {
		t.Fatal("preview touched live readings", rows, err)
	}
	pageResponse, err := client.Get(b.URL())
	if err != nil {
		t.Fatal(err)
	}
	defer pageResponse.Body.Close()
	var buf bytes.Buffer
	_, _ = buf.ReadFrom(pageResponse.Body)
	if !strings.Contains(buf.String(), `id="wire-preview-form"`) ||
		!strings.Contains(buf.String(), "/api/mapping/wire-preview") {
		t.Fatal("preview form is not available")
	}
}

func TestConfiguredWireCodecSharedAcrossStreams(t *testing.T) {
	d := wireFixture()
	c, p, err := d.compile()
	if err != nil {
		t.Fatal(err)
	}
	wire, err := hex.DecodeString(bigGolden)
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := c.Encode(protocol.Frame{Address: 303, Command: 42, Words: []uint32{0xfffffff1, 0x41cc0000, 1}})
	if err != nil || !bytes.Equal(wire, encoded) {
		t.Fatal("big-endian encoder disagrees with golden frame", err)
	}
	// The editable draft must never share mutable fields with the compiled preview.
	d.Fields[0].Word = 31
	*d.Fields[0].Scale = 8
	*d.Command = 91
	if p.Fields[0].Word != 0 || *p.Fields[0].Scale != 0.5 || p.Command != 42 {
		t.Fatal("compiled profile aliases editable draft")
	}
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Go(func() {
			stream, err := protocol.NewStream(c, time.Second)
			if err != nil {
				t.Error(err)
				return
			}
			now := time.Now()
			delivered := 0
			emit := func(f protocol.Frame) {
				got, err := p.Map(f)
				if err != nil || f.Address != 303 || len(got.Values) != 3 {
					t.Errorf("stream projection mismatch: %v, %v", got, err)
				}
				delivered++
			}
			for range 20 {
				stream.Feed(now, wire[:11], emit)
				stream.Feed(now, wire[11:], emit)
			}
			if delivered != 20 {
				t.Errorf("stream parsed %d/20", delivered)
			}
		})
	}
	wg.Wait()
}
