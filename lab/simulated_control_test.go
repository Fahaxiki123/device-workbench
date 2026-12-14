package lab

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Fahaxiki123/device-workbench/control"
)

func TestSimControlRejectsIncorrectOrOldProofAndDoesNotRetry(t *testing.T) {
	s := newSimControl()
	defer s.close()
	on := true
	in := simControlInput{Binding: simControlBinding, Device: 101, Token: s.view().Token, On: &on, Scenario: "missing"}
	pending, err := s.begin(in)
	if err != nil || pending.State != control.Pending || pending.Observed != nil {
		t.Fatal(pending, err)
	}
	if _, err = s.begin(in); !errors.Is(err, errSimState) {
		t.Fatal("duplicate stale request", err)
	}
	in.Token = pending.Token
	if _, err = s.begin(in); !errors.Is(err, control.ErrBusy) {
		t.Fatal("parallel request", err)
	}
	r := s.request
	correct := control.Receipt{Epoch: r.Epoch, Address: r.Address, Command: r.Command, Sequence: r.Sequence, Value: r.Value, AppliedByDevice: true}
	for _, mutate := range []func(*control.Receipt){
		func(v *control.Receipt) { v.Epoch++ },
		func(v *control.Receipt) { v.Address = 202 },
		func(v *control.Receipt) { v.Command++ },
		func(v *control.Receipt) { v.Sequence++ },
		func(v *control.Receipt) { v.Value = 0 },
		func(v *control.Receipt) { v.AppliedByDevice = false },
	} {
		bad := correct
		mutate(&bad)
		s.receive(bad)
		if got := s.view(); got.Token != pending.Token || got.State != control.Pending || got.Observed != nil {
			t.Fatal("bad proof changed state", got)
		}
	}
	s.mu.Lock()
	s.expireLocked(r.Deadline)
	s.mu.Unlock()
	s.receive(correct)
	if v := s.view(); v.State != control.Unknown || v.Observed != nil || v.Sequence != 1 {
		t.Fatal("late proof changed timeout", v)
	}
	in.Token = s.view().Token
	in.On = new(bool)
	if v, err := s.begin(in); err != nil || v.Sequence != 2 || v.Observed != nil {
		t.Fatal(v, err)
	}
	s.receive(correct)
	if v := s.view(); v.State != control.Pending || v.Sequence != 2 {
		t.Fatal("old proof changed newer request", v)
	}
	s.close()
	s.receive(correct)
	in.Token = s.view().Token
	if v := s.view(); v.State != control.Unknown || v.Observed != nil {
		t.Fatal(v)
	}
	if _, err = s.begin(in); !errors.Is(err, errSimClosed) {
		t.Fatal("closed device accepted request", err)
	}
	another := newSimControl()
	defer another.close()
	if _, err = another.begin(in); !errors.Is(err, errSimState) {
		t.Fatal("stale token accepted by another process episode", err)
	}
}

const simURL = "/api/lab/simulated-control"

func simHTTP(t *testing.T, b *Bench, path, method, key, origin string, input any, expected int) []byte {
	t.Helper()
	var body io.Reader
	if input != nil {
		payload, err := json.Marshal(input)
		if err != nil {
			t.Fatal(err)
		}
		body = bytes.NewReader(payload)
	}
	r, err := http.NewRequest(method, b.URL()+path, body)
	if err != nil {
		t.Fatal(err)
	}
	if key != "" {
		r.Header.Set("Authorization", "Bearer "+key)
	}
	if origin != "" {
		r.Header.Set("Origin", origin)
	}
	if input != nil {
		r.Header.Set("Content-Type", "application/json")
	}
	response, err := (&http.Client{Timeout: time.Second}).Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	data, err := io.ReadAll(io.LimitReader(response.Body, 128<<10))
	if err != nil || response.StatusCode != expected {
		t.Fatalf("%s %s got=%d want=%d (%s, %v)", method, path, response.StatusCode, expected, data, err)
	}
	if key != "" && strings.Contains(string(data), key) || response.Header.Get("Access-Control-Allow-Origin") != "" {
		t.Fatal("key leaked or cross-origin allowed")
	}
	return data
}

func TestSimControlOffByDefault(t *testing.T) {
	b, err := Start(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	simHTTP(t, b, simURL, "GET", "", "", nil, 404)
	data := simHTTP(t, b, "/", "GET", "", "", nil, 200)
	if strings.Contains(string(data), `id="sim-control"`) {
		t.Fatal("default visible")
	}
}

func exerciseSimControlHTTP(t *testing.T, b *Bench, key string) {
	t.Helper()
	decode := func(data []byte) (out simControlStatus) {
		t.Helper()
		if err := json.Unmarshal(data, &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	get := func() simControlStatus { return decode(simHTTP(t, b, simURL, "GET", key, "", nil, 200)) }
	if page := simHTTP(t, b, "/", "GET", key, "", nil, 200); !strings.Contains(string(page), `id="sim-control"`) {
		t.Fatal("missing simulator page")
	}
	simHTTP(t, b, simURL, "GET", "", "", nil, 401)
	simHTTP(t, b, simURL, "GET", key, "http://example.invalid", nil, 403)
	start := get()
	on := true
	req := simControlInput{Binding: simControlBinding, Device: 101, Token: start.Token, On: &on, Scenario: "normal"}
	simHTTP(t, b, simURL, "POST", key, "", req, 403)
	simHTTP(t, b, simURL, "POST", "", b.URL(), req, 401)
	simHTTP(t, b, simURL, "POST", key, b.URL(), map[string]any{"receipt": true}, 400)
	for _, mismatch := range []struct {
		binding string
		device  uint16
	}{{"", 101}, {"101-indicator", 202}, {"101-indicator", 303}, {"202-indicator", 101}} {
		bad := req
		bad.Binding, bad.Device = mismatch.binding, mismatch.device
		simHTTP(t, b, simURL, "POST", key, b.URL(), bad, 422)
	}
	if got := get(); got.Token != req.Token || got.Sequence != 0 {
		t.Fatal("invalid target redirected or mutated state", got)
	}
	submit := func(in simControlInput) simControlStatus {
		return decode(simHTTP(t, b, simURL, "POST", key, b.URL(), in, 202))
	}
	wait := func(expected control.State) simControlStatus {
		deadline := time.Now().Add(4 * time.Second)
		for {
			got := get()
			if got.State == expected {
				return got
			}
			if got.State != control.Pending || time.Now().After(deadline) {
				t.Fatalf("expected %s, got %+v", expected, got)
			}
			time.Sleep(35 * time.Millisecond)
		}
	}
	for i, scenario := range []string{"normal", "mismatch", "missing"} {
		want := control.Unknown
		if scenario == "normal" {
			want = control.Applied
		}
		on = i != 1
		req.Token, req.Scenario = get().Token, scenario
		v := submit(req)
		if v.State != control.Pending || v.Observed != nil || v.Sequence != uint16(i+1) || v.Requested == nil || *v.Requested != on {
			t.Fatal(v)
		}
		simHTTP(t, b, simURL, "POST", key, b.URL(), req, 409)
		final := wait(want)
		if final.Sequence != v.Sequence || final.Token == v.Token {
			t.Fatal(final)
		}
		if scenario == "normal" {
			if final.Observed == nil || !*final.Observed {
				t.Fatal("no matching proof", final)
			}
		} else if final.Observed != nil {
			t.Fatal("old or wrong readback masqueraded as execution", final)
		}
	}
}
