package mapping

import (
	"errors"
	"github.com/Fahaxiki123/device-workbench/protocol"
	"math"
	"sync"
	"sync/atomic"
	"testing"
)

func ptr(v float64) *float64 { return &v }
func schema() Profile {
	return Profile{ID: "fixture", Revision: 1, Command: 7, Words: 4, Fields: []Field{
		{ID: "signed", Label: "温度", Unit: "°C", Word: 0, Kind: I32, Scale: ptr(0.1), Offset: 2},
		{ID: "floating", Label: "压力", Word: 1, Kind: F32},
		{ID: "running", Label: "状态", Word: 2, Kind: Bool},
		{ID: "unsigned", Label: "序数", Word: 3, Kind: U32},
	}}
}
func TestProjectionTypesAndStrictSource(t *testing.T) {
	p := schema()
	frame := protocol.Frame{Command: 7, Words: []uint32{0xffffffec, math.Float32bits(5.25), 1, 0xffffffff}}
	got, err := p.Map(frame)
	if err != nil || got.Revision != 1 || len(got.Values) != 4 || *got.Values[0].Number != 0 ||
		*got.Values[1].Number != 5.25 || !*got.Values[2].Boolean ||
		*got.Values[3].Number != 4294967295 {
		t.Fatalf("%+v, %v", got, err)
	}
	for _, f := range []protocol.Frame{
		{Command: 8, Words: frame.Words},
		{Command: 7, Sequence: 1, Words: frame.Words},
		{Command: 7, Words: frame.Words[:3]},
		{Command: 7, Words: []uint32{0, 0, 2, 0}},
		{Command: 7, Words: []uint32{0, math.Float32bits(float32(math.NaN())), 1, 0}},
	} {
		got, err := p.Map(f)
		if !errors.Is(err, ErrPayload) || got.Values != nil {
			t.Fatalf("accepted invalid %+v: %+v, %v", f, got, err)
		}
	}
}
func TestProfileRejectsInvalidSchemas(t *testing.T) {
	for _, mutate := range []func(*Profile){
		func(p *Profile) { p.Fields[0].ID = "x;drop" },
		func(p *Profile) { p.Fields[0].ID = p.Fields[1].ID },
		func(p *Profile) { p.Fields[0].Word = -1 },
		func(p *Profile) { p.Fields[0].Word = 4 },
		func(p *Profile) { p.Fields[0].Kind = "html" },
		func(p *Profile) { p.Fields[1].Label = "\u202e" },
		func(p *Profile) { p.Fields[2].Scale = ptr(1) },
		func(p *Profile) { p.Fields[0].Scale = ptr(math.Inf(1)) },
	} {
		p := schema()
		mutate(&p)
		if !errors.Is(p.Check(), ErrProfile) {
			t.Fatalf("invalid schema accepted: %+v", p)
		}
	}
}
func TestRevisionCompareAndSwapAndStableMeaning(t *testing.T) {
	r := NewRegistry()
	p := schema()
	if err := r.Put(p, 0); err != nil {
		t.Fatal(err)
	}
	*p.Fields[0].Scale = 9
	saved, _ := r.Get(p.ID)
	if *saved.Fields[0].Scale != 0.1 {
		t.Fatal("input mutated active profile")
	}
	*saved.Fields[0].Scale = 6
	changed, _ := r.Get(p.ID)
	changed.Revision = 2
	changed.Fields[0].Word = 1
	if !errors.Is(r.Put(changed, 1), ErrProfile) {
		t.Fatal("stable field meaning overwritten")
	}
	changed, _ = r.Get(p.ID)
	changed.Revision = 2
	changed.Fields = changed.Fields[1:]
	if !errors.Is(r.Put(changed, 1), ErrProfile) {
		t.Fatal("stable field identity removed")
	}
	var wins atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			next := schema()
			next.Revision = 2
			next.Fields[0].Label = "更名"
			if err := r.Put(next, 1); err == nil {
				wins.Add(1)
			} else if !errors.Is(err, ErrConflict) {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	versions := r.List()
	if wins.Load() != 1 || len(versions) != 1 || versions[0].Revision != 2 || versions[0].Fields[0].Label != "更名" {
		t.Fatal(versions, wins.Load())
	}
}
