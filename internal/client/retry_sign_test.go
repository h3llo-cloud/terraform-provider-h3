package client

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

// A retry after a 503 must be signed again (fresh X-H3-Date) and carry the
// full body: the body reader is consumed by the first send.
func TestRetryResignsAndResendsBody(t *testing.T) {
	var mu sync.Mutex
	var sigs, dates, bodies, nonces []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		sigs = append(sigs, r.Header.Get("X-H3-Signature"))
		dates = append(dates, r.Header.Get("X-H3-Date"))
		nonces = append(nonces, r.Header.Get("X-H3-Nonce"))
		bodies = append(bodies, string(b))
		n := len(sigs)
		mu.Unlock()
		if n == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.Write([]byte(`{}`))
	}))
	defer srv.Close()

	c := &Client{baseURL: srv.URL, keyID: "k", secretKey: "s", httpClient: &http.Client{Timeout: 5 * time.Second}, maxRetries: 1}
	var out map[string]any
	if err := c.Do(context.Background(), http.MethodPost, "/api/disks/v1", nil, map[string]string{"name": "d1"}, &out); err != nil {
		t.Fatal(err)
	}
	if len(sigs) != 2 {
		t.Fatalf("attempts = %d, want 2", len(sigs))
	}
	for i := range sigs {
		if sigs[i] == "" || dates[i] == "" {
			t.Fatalf("attempt %d is not signed: sig=%q date=%q", i, sigs[i], dates[i])
		}
		if len(nonces[i]) != 32 {
			t.Fatalf("attempt %d: nonce %q", i, nonces[i])
		}
		if want := signNonce("s", "POST", "/api/disks/v1", dates[i], "k", nonces[i], bodies[i]); sigs[i] != want {
			t.Fatalf("attempt %d: signature does not match its own date and body", i)
		}
	}
	if nonces[0] == nonces[1] {
		t.Fatal("a retry must get a new nonce")
	}
	if bodies[1] != bodies[0] || bodies[1] == "" {
		t.Fatalf("retry body = %q, first = %q", bodies[1], bodies[0])
	}
}

// sign recomputes the canonical-request signature like h3ars does (no query).
func sign(secret, method, path, date, keyID, body string) string {
	return signNonce(secret, method, path, date, keyID, "", body)
}

// signNonce: as sign, with the x-h3-nonce line after x-h3-key-id when set.
func signNonce(secret, method, path, date, keyID, nonce, body string) string {
	bh := sha256.Sum256([]byte(body))
	hdrs := "x-h3-date:" + date + "\nx-h3-key-id:" + keyID
	if nonce != "" {
		hdrs += "\nx-h3-nonce:" + nonce
	}
	canonical := method + "\n" + path + "\n\n" + hdrs + "\n" + hex.EncodeToString(bh[:])
	m := hmac.New(sha256.New, []byte(secret))
	m.Write([]byte(canonical))
	return hex.EncodeToString(m.Sum(nil))
}

// KMS3: the same POST twice in one second differs by the nonce.
func TestSameRequestDifferentNonce(t *testing.T) {
	var mu sync.Mutex
	sigs := map[string]bool{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		n := r.Header.Get("X-H3-Nonce")
		if want := signNonce("s", r.Method, r.URL.Path, r.Header.Get("X-H3-Date"), "k", n, string(b)); r.Header.Get("X-H3-Signature") != want || n == "" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		mu.Lock()
		sigs[r.Header.Get("X-H3-Signature")] = true
		mu.Unlock()
		w.Write([]byte(`{}`))
	}))
	defer srv.Close()
	c := &Client{baseURL: srv.URL, keyID: "k", secretKey: "s", httpClient: &http.Client{Timeout: 5 * time.Second}}
	for i := 0; i < 3; i++ {
		if err := c.Do(context.Background(), http.MethodPost, "/api/kms/v1/keys/k/encrypt", nil, map[string]string{"plaintext": "aGk="}, nil); err != nil {
			t.Fatal(err)
		}
	}
	if len(sigs) != 3 {
		t.Fatalf("signatures must differ: %d", len(sigs))
	}
}

func TestNonceOff(t *testing.T) {
	t.Setenv("H3_SIGN_NONCE", "off")
	got := "unset"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Get("X-H3-Nonce")
		b, _ := io.ReadAll(r.Body)
		if r.Header.Get("X-H3-Signature") != sign("s", r.Method, r.URL.Path, r.Header.Get("X-H3-Date"), "k", string(b)) {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Write([]byte(`{}`))
	}))
	defer srv.Close()
	c := &Client{baseURL: srv.URL, keyID: "k", secretKey: "s", httpClient: &http.Client{Timeout: 5 * time.Second}}
	if err := c.Do(context.Background(), http.MethodPost, "/api/x", nil, map[string]string{}, nil); err != nil || got != "" {
		t.Fatalf("err=%v nonce=%q", err, got)
	}
}
