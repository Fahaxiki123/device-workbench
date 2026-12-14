package lab

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"strings"

	"github.com/Fahaxiki123/device-workbench/mapping"
)

// operatorGate is single-operator authentication for a deliberately opted-in
// loopback lab. Anonymous viewing still serves only the public synthetic demo.
type operatorGate struct {
	digest     [sha256.Size]byte
	signingKey [32]byte
}

func newOperatorGate(key string) (*operatorGate, error) {
	raw, err := hex.DecodeString(key)
	if err != nil || len(raw) != 32 {
		return nil, errors.New("operator key must contain exactly 64 hexadecimal characters")
	}
	var nonzero byte
	for _, b := range raw {
		nonzero |= b
	}
	if nonzero == 0 {
		return nil, errors.New("operator key must be generated randomly")
	}
	gate := &operatorGate{digest: sha256.Sum256(raw)}
	if _, err := rand.Read(gate.signingKey[:]); err != nil {
		return nil, errors.New("could not generate local operator signing key")
	}
	return gate, nil
}

func hasOperatorKey(r *http.Request, gate *operatorGate) bool {
	fields := r.Header.Values("Authorization")
	if gate == nil || len(fields) != 1 {
		return false
	}
	key, ok := strings.CutPrefix(fields[0], "Bearer ")
	if !ok || len(key) != 64 {
		return false
	}
	raw, err := hex.DecodeString(key)
	if err != nil {
		return false
	}
	got := sha256.Sum256(raw)
	return subtle.ConstantTimeCompare(got[:], gate.digest[:]) == 1
}

type profileWrite struct {
	Route            string          `json:"route"`
	ExpectedRevision uint64          `json:"expectedRevision"`
	Profile          mapping.Profile `json:"profile"`
}

func (b *Bench) checkLocalOrigin(w http.ResponseWriter, r *http.Request, originRequired bool) bool {
	// Check the exact listener authority; never trust forwarded headers.
	// Browsers send same-origin POST Origin, but it can be absent on a GET.
	origins := r.Header.Values("Origin")
	originOK := len(origins) == 1 && origins[0] == b.URL()
	if r.Host != b.http.Addr().String() || (!originOK && (originRequired || len(origins) != 0)) {
		previewError(w, http.StatusForbidden, "只接受本机页面请求")
		return false
	}
	return true
}

func (b *Bench) requireOperator(w http.ResponseWriter, r *http.Request, write bool) bool {
	if !b.checkLocalOrigin(w, r, write) {
		return false
	}
	if !hasOperatorKey(r, b.operator) {
		w.Header().Set("WWW-Authenticate", `Bearer realm="DeviceWorkbench local lab"`)
		previewError(w, http.StatusUnauthorized, "需要有效的本机操作密钥")
		return false
	}
	return true
}

func (b *Bench) activateMapping(w http.ResponseWriter, r *http.Request) {
	if !b.requireOperator(w, r, true) {
		return
	}
	ct, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || ct != "application/json" {
		previewError(w, http.StatusUnsupportedMediaType, "只接受 JSON 配置")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	defer r.Body.Close()
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	var change profileWrite
	if err := decoder.Decode(&change); err != nil || decoder.Decode(new(any)) != io.EOF {
		previewError(w, http.StatusBadRequest, "配置格式错误或超过大小限制")
		return
	}
	id, _, ok := routeInfo(change.Route)
	if !ok || change.Profile.ID != id || change.ExpectedRevision == 0 {
		previewError(w, http.StatusUnprocessableEntity, "设备通道与配置不匹配")
		return
	}
	err = b.saveActiveProfile(r.Context(), change.Profile, change.ExpectedRevision)
	switch {
	case errors.Is(err, mapping.ErrConflict):
		previewError(w, http.StatusConflict, "配置版本已变更，请重新载入")
	case errors.Is(err, mapping.ErrProfile):
		previewError(w, http.StatusUnprocessableEntity, "配置无效或改变了已有字段含义")
	case err != nil:
		previewError(w, http.StatusServiceUnavailable, "未确认保存结果，请核对生效版本后再操作")
	default:
		jsonReply(w, http.StatusOK, change.Profile)
	}
}
