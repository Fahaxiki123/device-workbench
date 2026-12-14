// Package mapping interprets already-validated telemetry frames against a
// declarative, versioned field schema. It never decodes control receipts.
package mapping

import (
	"errors"
	"fmt"
	"math"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/Fahaxiki123/device-workbench/protocol"
)

const MaxFields = 64
const MaxWords = (protocol.MaxFrame - 14) / 4

type Kind string

const (
	U32  Kind = "u32"
	I32  Kind = "i32"
	F32  Kind = "f32"
	Bool Kind = "bool"
)

type Field struct {
	ID     string   `json:"id"`
	Label  string   `json:"label"`
	Unit   string   `json:"unit,omitempty"`
	Word   int      `json:"word"` // Zero-based slot in the payload, not a whole-frame byte offset.
	Kind   Kind     `json:"kind"`
	Scale  *float64 `json:"scale,omitempty"` // Nil is identity; zero is forbidden.
	Offset float64  `json:"offset,omitempty"`
}

type Profile struct {
	ID       string  `json:"id"`
	Revision uint64  `json:"revision"`
	Command  uint16  `json:"command"`
	Words    int     `json:"words"`
	Fields   []Field `json:"fields"`
}

type Value struct {
	ID      string   `json:"id"`
	Label   string   `json:"label"`
	Unit    string   `json:"unit,omitempty"`
	Kind    Kind     `json:"kind"`
	Number  *float64 `json:"number,omitempty"`
	Boolean *bool    `json:"boolean,omitempty"`
}

type Projection struct {
	Profile  string  `json:"profile"`
	Revision uint64  `json:"revision"`
	Values   []Value `json:"values"`
}

var idPattern = regexp.MustCompile(`^[a-z][a-z0-9_]{0,31}$`)
var ErrProfile = errors.New("invalid mapping profile")
var ErrPayload = errors.New("telemetry frame does not match profile")
var ErrConflict = errors.New("mapping revision changed")
var ErrStorageLimit = errors.New("profile registry is full")

func finite(x float64) bool { return !math.IsNaN(x) && !math.IsInf(x, 0) }
func cleanText(s string, lim int) bool {
	return utf8.ValidString(s) && utf8.RuneCountInString(s) <= lim &&
		!strings.ContainsFunc(s, func(r rune) bool { return unicode.IsControl(r) || unicode.In(r, unicode.Cf) })
}
func (p Profile) Check() error {
	if !idPattern.MatchString(p.ID) || p.Revision == 0 || p.Words < 1 || p.Words > MaxWords ||
		len(p.Fields) == 0 || len(p.Fields) > MaxFields {
		return ErrProfile
	}
	ids := map[string]bool{}
	for _, f := range p.Fields {
		if !idPattern.MatchString(f.ID) || ids[f.ID] || f.Word < 0 || f.Word >= p.Words ||
			strings.TrimSpace(f.Label) == "" || !cleanText(f.Label, 80) || !cleanText(f.Unit, 24) ||
			!finite(f.Offset) || (f.Scale != nil && (!finite(*f.Scale) || *f.Scale == 0)) {
			return fmt.Errorf("%w: field %q", ErrProfile, f.ID)
		}
		ids[f.ID] = true
		switch f.Kind {
		case U32, I32, F32:
		case Bool:
			if f.Scale != nil || f.Offset != 0 || f.Unit != "" {
				return fmt.Errorf("%w: boolean cannot be scaled", ErrProfile)
			}
		default:
			return fmt.Errorf("%w: bad type", ErrProfile)
		}
	}
	return nil
}

func (p Profile) Map(frame protocol.Frame) (Projection, error) {
	if err := p.Check(); err != nil {
		return Projection{}, err
	}
	if frame.Command != p.Command || frame.Sequence != 0 || len(frame.Words) != p.Words {
		return Projection{}, ErrPayload
	}
	result := Projection{Profile: p.ID, Revision: p.Revision, Values: make([]Value, 0, len(p.Fields))}
	for _, f := range p.Fields {
		raw := frame.Words[f.Word]
		v := Value{ID: f.ID, Label: f.Label, Unit: f.Unit, Kind: f.Kind}
		if f.Kind == Bool {
			if raw > 1 {
				return Projection{}, fmt.Errorf("%w: nonbinary field %s", ErrPayload, f.ID)
			}
			value := raw == 1
			v.Boolean = &value
		} else {
			var n float64
			switch f.Kind {
			case U32:
				n = float64(raw)
			case I32:
				n = float64(int32(raw))
			case F32:
				n = float64(math.Float32frombits(raw))
			}
			if f.Scale != nil {
				n *= *f.Scale
			}
			n += f.Offset
			if !finite(n) {
				return Projection{}, fmt.Errorf("%w: nonfinite field %s", ErrPayload, f.ID)
			}
			v.Number = &n
		}
		result.Values = append(result.Values, v)
	}
	return result, nil
}

// Clone copies the field list and scaling values for an independent snapshot.
func (p Profile) Clone() Profile {
	p.Fields = append([]Field(nil), p.Fields...)
	for i := range p.Fields {
		if p.Fields[i].Scale != nil {
			x := *p.Fields[i].Scale
			p.Fields[i].Scale = &x
		}
	}
	return p
}
