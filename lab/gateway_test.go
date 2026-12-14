package lab

import (
	"context"
	"encoding/json"
	"github.com/Fahaxiki123/device-workbench/protocol"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestSimulatedDevicesViaActualLoopbackSocketsAndHTTP(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	b, err := Start(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	if err = b.SamplePair(ctx, 27); err != nil {
		t.Fatal(err)
	}
	// A valid frame spoofing the other synthetic address on this route and an
	// incomplete datagram must not change either counter.
	u, err := net.Dial("udp4", b.UDPAddress())
	if err != nil {
		t.Fatal(err)
	}
	wrong, _ := codec(protocol.Legacy).Encode(protocol.Frame{Address: 101, Command: 7, Words: []uint32{999}})
	_, _ = u.Write(wrong)
	_, _ = u.Write(wrong[:8])
	u.Close()

	client := http.Client{Timeout: time.Second}
	var rows []Reading
	for ctx.Err() == nil {
		resp, err := client.Get(b.URL() + "/api/readings")
		if err != nil {
			t.Fatal(err)
		}
		err = json.NewDecoder(resp.Body).Decode(&rows)
		resp.Body.Close()
		if err != nil {
			t.Fatal(err)
		}
		if len(rows) == 2 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if len(rows) != 2 || rows[0].Device != 101 || rows[0].Value != 27 || rows[0].Samples != 1 ||
		rows[1].Device != 202 || rows[1].Value != 87 || rows[1].Samples != 1 {
		t.Fatalf("unexpected %v", rows)
	}
	response, err := client.Get(b.URL() + "/")
	if err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(response.Body)
	response.Body.Close()
	if err != nil || !strings.Contains(string(data), "本地仿真") {
		t.Fatalf("missing page: %v", err)
	}
	if strings.Contains(string(data), `id="setup-navigation"`) || strings.Contains(string(data), `id="setup-query"`) ||
		strings.Contains(string(data), `id="free-canvas"`) {
		t.Fatal("plain demo advertised unavailable operator setup")
	}
}
