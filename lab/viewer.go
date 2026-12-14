package lab

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strings"

	"github.com/Fahaxiki123/device-workbench/storage"
)

const maxLabViewers = 8

var datasetName = regexp.MustCompile(`^[a-z][a-z0-9_]{0,23}$`)
var errLabViewers = errors.New("invalid local read-only account configuration")

type readerScope struct {
	Dataset string `json:"dataset"`
	Device  uint16 `json:"device"`
}

// Each principal has an independently randomized snapshot signing key. A
// viewer's scope is enforced both for direct filters and for every re-use.
type datasetAccess struct {
	gate  *operatorGate
	scope *readerScope
}

func (a datasetAccess) allows(q storage.LabQuery) bool {
	return a.gate != nil && (a.scope == nil || q.Dataset == a.scope.Dataset && q.Device == a.scope.Device)
}
func (a datasetAccess) decode(token string) (datasetStamp, bool) {
	if a.gate == nil {
		return datasetStamp{}, false
	}
	stamp, ok := a.gate.decodeStamp(token)
	if !ok || !a.allows(stamp.Query) {
		return datasetStamp{}, false
	}
	return stamp, true
}
func readViewerConfig(raw string, operator *operatorGate) ([]datasetAccess, error) {
	if operator == nil || len(raw) > 8192 {
		return nil, errLabViewers
	}
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.DisallowUnknownFields()
	var entries []struct {
		Key string `json:"key"`
		readerScope
	}
	if dec.Decode(&entries) != nil || dec.Decode(new(any)) != io.EOF || len(entries) == 0 || len(entries) > maxLabViewers {
		return nil, errLabViewers
	}
	seen := map[[32]byte]bool{operator.digest: true}
	out := make([]datasetAccess, 0, len(entries))
	for _, entry := range entries {
		if !datasetName.MatchString(entry.Dataset) || entry.Device == 0 {
			return nil, errLabViewers
		}
		gate, err := newOperatorGate(entry.Key)
		if err != nil || seen[gate.digest] {
			return nil, errLabViewers
		}
		seen[gate.digest] = true
		grant := entry.readerScope
		out = append(out, datasetAccess{gate: gate, scope: &grant})
	}
	return out, nil
}
func (b *Bench) readAccess(w http.ResponseWriter, r *http.Request, originRequired bool) (datasetAccess, bool) {
	if !b.checkLocalOrigin(w, r, originRequired) {
		return datasetAccess{}, false
	}
	var chosen datasetAccess
	for _, candidate := range b.viewers {
		if hasOperatorKey(r, candidate.gate) {
			chosen = candidate
		}
	}
	if chosen.gate == nil || chosen.scope == nil {
		w.Header().Set("WWW-Authenticate", `Bearer realm="DeviceWorkbench scoped lab"`)
		previewError(w, 401, "需要有效的本机只读密钥")
		return datasetAccess{}, false
	}
	return chosen, true
}
func (b *Bench) viewerScope(w http.ResponseWriter, r *http.Request) {
	if a, ok := b.readAccess(w, r, false); ok {
		jsonReply(w, 200, a.scope)
	}
}
func (b *Bench) scopedRead(read func(http.ResponseWriter, *http.Request, datasetAccess)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if a, ok := b.readAccess(w, r, true); ok {
			read(w, r, a)
		}
	}
}
func (b *Bench) demoAccess(write bool, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if len(b.viewers) == 0 || b.requireOperator(w, r, write) {
			next(w, r)
		}
	}
}

func (b *Bench) serveViewerPage(w http.ResponseWriter, r *http.Request) {
	if !b.checkLocalOrigin(w, r, false) {
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'")
	_, _ = io.WriteString(w, viewerPage)
}
