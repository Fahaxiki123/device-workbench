package lab

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

func syntheticKey(t *testing.T) string {
	t.Helper()
	var key [32]byte
	if _, err := rand.Read(key[:]); err != nil {
		t.Fatal(err)
	}
	return hex.EncodeToString(key[:])
}

func postProfile(t *testing.T, b *Bench, key, origin, host, contentType string, body profileWrite) int {
	t.Helper()
	jsonBody, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	r, err := http.NewRequest("POST", b.URL()+"/api/mapping/activate", bytes.NewReader(jsonBody))
	if err != nil {
		t.Fatal(err)
	}
	if key != "" {
		r.Header.Set("Authorization", "Bearer "+key)
	}
	if origin != "" {
		r.Header.Set("Origin", origin)
	}
	if host != "" {
		r.Host = host
	}
	r.Header.Set("Content-Type", contentType)
	resp, err := (&http.Client{Timeout: 3 * time.Second}).Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	payload, err := io.ReadAll(io.LimitReader(resp.Body, 2<<10))
	if err != nil {
		t.Fatal(err)
	}
	if resp.Header.Get("Access-Control-Allow-Origin") != "" || key != "" && strings.Contains(string(payload), key) {
		t.Fatal("editor leaked its key or enabled cross-origin access")
	}
	return resp.StatusCode
}

func assertEditorPage(t *testing.T, b *Bench, visible bool, key string) {
	t.Helper()
	resp, err := (&http.Client{Timeout: time.Second}).Get(b.URL())
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if err != nil {
		t.Fatal(err)
	}
	html := string(body)
	if strings.Contains(html, `id="profile-editor-form"`) != visible || strings.Contains(html, key) {
		t.Fatal("incorrect profile form exposure or key disclosure")
	}
	if resp.Header.Get("X-Frame-Options") != "DENY" {
		t.Fatal("framing not disabled")
	}
}

func TestOperatorKeysRequireAnExplicitKeyAndNeverDefault(t *testing.T) {
	if _, err := newOperatorGate(""); err == nil {
		t.Fatal("accepted missing key")
	}
	if _, err := newOperatorGate(strings.Repeat("0", 64)); err == nil {
		t.Fatal("accepted zero key")
	}
	key := syntheticKey(t)
	g, err := newOperatorGate(key)
	if err != nil {
		t.Fatal(err)
	}
	r, _ := http.NewRequest("POST", "http://127.0.0.1", nil)
	r.Header.Set("X-Role", "admin")
	if hasOperatorKey(r, g) {
		t.Fatal("client asserted its own role")
	}
	r.Header.Add("Authorization", "Bearer "+key)
	if !hasOperatorKey(r, g) {
		t.Fatal("rejected valid key")
	}
	r.Header.Add("Authorization", "Bearer "+syntheticKey(t))
	if hasOperatorKey(r, g) {
		t.Fatal("accepted ambiguous credential headers")
	}
}
