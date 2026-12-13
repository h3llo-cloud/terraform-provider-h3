package client

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestFederatedCredentialsRefreshAndSign(t *testing.T) {
	var exchanges atomic.Int32
	var lastKey atomic.Value
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/sts/v1/federation:exchange", func(w http.ResponseWriter, r *http.Request) {
		var b map[string]any
		_ = json.NewDecoder(r.Body).Decode(&b)
		if b["subject_token"] == "bad" {
			w.WriteHeader(403)
			_, _ = w.Write([]byte(`{"error":"rejected_claim","request_id":"r9"}`))
			return
		}
		if b["service_account"] != "sa-ci" || b["requested_ttl"] != float64(1200) {
			w.WriteHeader(400)
			return
		}
		n := exchanges.Add(1)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"key_id": "k" + string(rune('0'+n)), "secret_key": "s", "project_id": "p1",
			"expires_at": time.Now().Add(20 * time.Minute).UTC().Format(time.RFC3339),
		})
	})
	mux.HandleFunc("GET /api/vms/v1", func(w http.ResponseWriter, r *http.Request) {
		lastKey.Store(r.Header.Get("X-H3-Key-Id"))
		_, _ = w.Write([]byte(`{}`))
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	token := "jwt"
	fc := NewFederatedCredentials(FederationConfig{Endpoint: srv.URL, Token: func() (string, error) { return token, nil },
		ServiceAccount: "sa-ci", TTL: 20 * time.Minute, HTTPClient: srv.Client()})
	now := time.Now()
	fc.now = func() time.Time { return now }
	if pid, err := fc.ProjectID(context.Background()); err != nil || pid != "p1" {
		t.Fatalf("project: %s %v", pid, err)
	}
	c, err := NewClient(Config{BaseURL: srv.URL, Credentials: fc})
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Do(context.Background(), http.MethodGet, "/api/vms/v1", nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	if lastKey.Load() != "k1" || exchanges.Load() != 1 {
		t.Fatalf("first: %v %d", lastKey.Load(), exchanges.Load())
	}
	// 16 minutes later the key has less than 5 minutes left: exchanged again.
	now = now.Add(16 * time.Minute)
	_ = c.Do(context.Background(), http.MethodGet, "/api/vms/v1", nil, nil, nil)
	if lastKey.Load() != "k2" || exchanges.Load() != 2 {
		t.Fatalf("refresh: %v %d", lastKey.Load(), exchanges.Load())
	}
	token = "bad"
	fc2 := NewFederatedCredentials(FederationConfig{Endpoint: srv.URL, Token: func() (string, error) { return token, nil }, HTTPClient: srv.Client()})
	if _, _, err := fc2.Get(context.Background()); err == nil || !strings.Contains(err.Error(), "rejected_claim") {
		t.Fatalf("refusal: %v", err)
	}
	if _, err := NewClient(Config{BaseURL: srv.URL}); err == nil {
		t.Fatal("no credentials accepted")
	}
}

func TestTokenFromEnvOrFile(t *testing.T) {
	f := filepath.Join(t.TempDir(), "tok")
	_ = os.WriteFile(f, []byte("file-token\n"), 0o600)
	t.Setenv("MY_TOKEN", "")
	if v, err := TokenFromEnvOrFile("MY_TOKEN", f)(); err != nil || v != "file-token" {
		t.Fatalf("file: %s %v", v, err)
	}
	t.Setenv("MY_TOKEN", "env-token")
	if v, _ := TokenFromEnvOrFile("MY_TOKEN", f)(); v != "env-token" {
		t.Fatal("env wins")
	}
	t.Setenv("MY_TOKEN", "")
	if _, err := TokenFromEnvOrFile("MY_TOKEN", "")(); err == nil {
		t.Fatal("no token accepted")
	}
}
