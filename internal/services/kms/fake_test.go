package kms_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"h3terraform/internal/acctest"
)

// A fake h3bao /api/kms/v1 (origin/main 53f8c4e7: internal/api/http/kms.go, router.go). Every request must be
// HMAC-signed; projectId is a query parameter; errors are {"code": "...", "message": "<CODE>"}; unknown JSON
// fields are refused as h3bao does (DisallowUnknownFields).

const (
	project = acctest.Project
	other   = "22222222-0000-4000-8000-000000000002"
)

type key struct {
	Name       string
	Algorithm  string
	Protected  bool
	Rotation   time.Duration
	Versions   []time.Time
	MinDecrypt int
}

type fake struct {
	t        *testing.T
	srv      *httptest.Server
	mu       sync.Mutex
	keys     map[string]map[string]*key // project -> name -> key
	disabled map[string]bool            // projects without KMS (403 KMS_NOT_ENABLED)
	calls    []string
}

func newFake(t *testing.T) *fake {
	f := &fake{t: t, keys: map[string]map[string]*key{}, disabled: map[string]bool{}}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fake) config(body string) string {
	return fmt.Sprintf(`
provider "h3" {
  api_endpoint = %q
  key_id       = %q
  secret_key   = %q
  max_retries  = 0
  project_id   = %q
}
`, f.srv.URL, acctest.KeyID, acctest.SecretKey, project) + body
}

func (f *fake) count(p string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.keys[p])
}

func (f *fake) key(p, name string) *key {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.keys[p][name]
}

// rotate adds a version out of band (automatic rotation on the platform).
func (f *fake) rotate(p, name string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	k := f.keys[p][name]
	k.Versions = append(k.Versions, time.Now().UTC())
}

func (f *fake) methodCalls(method string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.calls {
		if strings.HasPrefix(c, method+" ") {
			n++
		}
	}
	return n
}

func apiErr(w http.ResponseWriter, code int, word, msg string) {
	writeJSON(w, code, map[string]string{"code": word, "message": msg})
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func view(k *key) map[string]any {
	vs := []map[string]any{}
	for i, t := range k.Versions {
		vs = append(vs, map[string]any{"version": i + 1, "createdAt": t.Format(time.RFC3339Nano)})
	}
	out := map[string]any{"name": k.Name, "algorithm": k.Algorithm, "primaryVersion": len(k.Versions),
		"minDecryptionVersion": k.MinDecrypt, "deletionProtection": k.Protected, "versions": vs}
	if k.Rotation > 0 {
		out["rotationPeriod"] = k.Rotation.String()
	}
	return out
}

func decode(body []byte, v any) bool {
	dec := json.NewDecoder(strings.NewReader(string(body)))
	dec.DisallowUnknownFields()
	return dec.Decode(v) == nil
}

func period(s string) (time.Duration, bool) {
	if s == "" || s == "0" {
		return 0, true
	}
	d, err := time.ParseDuration(s)
	if err != nil || (d != 0 && d < 24*time.Hour) {
		return 0, false
	}
	return d, true
}

func (f *fake) serve(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	if r.Header.Get("X-H3-Key-Id") != acctest.KeyID ||
		!acctest.VerifyHMAC(acctest.SecretKey, acctest.BuildCanonicalRequest(r, body), r.Header.Get("X-H3-Signature")) {
		apiErr(w, 401, "UNAUTHORIZED", "INVALID_SIGNATURE")
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, r.Method+" "+r.URL.Path)
	const prefix = "/api/kms/v1/keys"
	if !strings.HasPrefix(r.URL.Path, prefix) {
		apiErr(w, 404, "NOT_FOUND", "NOT_FOUND")
		return
	}
	p := r.URL.Query().Get("projectId")
	if p == "" {
		apiErr(w, 403, "FORBIDDEN", "PROJECT_ID_MISSING")
		return
	}
	if f.disabled[p] {
		apiErr(w, 403, "FORBIDDEN", "KMS_NOT_ENABLED")
		return
	}
	if f.keys[p] == nil {
		f.keys[p] = map[string]*key{}
	}
	keys := f.keys[p]
	rest := strings.Trim(strings.TrimPrefix(r.URL.Path, prefix), "/")
	if rest == "" {
		switch r.Method {
		case "GET":
			names := make([]string, 0, len(keys))
			for n := range keys {
				names = append(names, n)
			}
			sort.Strings(names)
			out := []map[string]any{}
			for _, n := range names {
				out = append(out, view(keys[n]))
			}
			writeJSON(w, 200, out)
		case "POST":
			var req struct {
				Name               string `json:"name"`
				Algorithm          string `json:"algorithm"`
				RotationPeriod     string `json:"rotationPeriod"`
				DeletionProtection *bool  `json:"deletionProtection"`
			}
			if !decode(body, &req) {
				apiErr(w, 400, "BAD_REQUEST", "BAD_REQUEST")
				return
			}
			if req.Algorithm == "" {
				req.Algorithm = "aes256-gcm"
			}
			if req.Algorithm != "aes256-gcm" && req.Algorithm != "rsa-3072" && req.Algorithm != "ecdsa-p256" {
				apiErr(w, 400, "BAD_REQUEST", "KMS_ALGORITHM_INVALID")
				return
			}
			d, ok := period(req.RotationPeriod)
			if !ok {
				apiErr(w, 400, "BAD_REQUEST", "ROTATION_PERIOD_INVALID")
				return
			}
			if keys[req.Name] != nil {
				apiErr(w, 409, "CONFLICT", "NAME_TAKEN")
				return
			}
			k := &key{Name: req.Name, Algorithm: req.Algorithm, Protected: true, Rotation: d,
				Versions: []time.Time{time.Now().UTC()}, MinDecrypt: 1}
			if req.DeletionProtection != nil {
				k.Protected = *req.DeletionProtection
			}
			keys[req.Name] = k
			writeJSON(w, 201, view(k))
		default:
			apiErr(w, 405, "METHOD_NOT_ALLOWED", "METHOD_NOT_ALLOWED")
		}
		return
	}
	parts := strings.SplitN(rest, "/", 2)
	name, _ := url.PathUnescape(parts[0])
	k := keys[name]
	if k == nil {
		apiErr(w, 404, "NOT_FOUND", "NOT_FOUND")
		return
	}
	action := ""
	if len(parts) == 2 {
		action = parts[1]
	}
	switch {
	case action == "" && r.Method == "GET":
		writeJSON(w, 200, view(k))
	case action == "" && r.Method == "PATCH":
		var req struct {
			RotationPeriod     *string `json:"rotationPeriod"`
			DeletionProtection *bool   `json:"deletionProtection"`
		}
		if !decode(body, &req) {
			apiErr(w, 400, "BAD_REQUEST", "BAD_REQUEST")
			return
		}
		if req.RotationPeriod != nil {
			d, ok := period(*req.RotationPeriod)
			if !ok {
				apiErr(w, 400, "BAD_REQUEST", "ROTATION_PERIOD_INVALID")
				return
			}
			k.Rotation = d
		}
		if req.DeletionProtection != nil {
			k.Protected = *req.DeletionProtection
		}
		writeJSON(w, 200, view(k))
	case action == "" && r.Method == "DELETE":
		if k.Protected {
			apiErr(w, 409, "CONFLICT", "KEY_DELETION_PROTECTED")
			return
		}
		delete(keys, name)
		w.WriteHeader(204)
	case action == "public-key" && r.Method == "GET":
		if k.Algorithm == "aes256-gcm" {
			apiErr(w, 400, "BAD_REQUEST", "KMS_OPERATION_UNSUPPORTED")
			return
		}
		v := len(k.Versions)
		if s := r.URL.Query().Get("version"); s != "" {
			n, err := strconv.Atoi(s)
			if err != nil || n < 1 || n > len(k.Versions) {
				apiErr(w, 400, "BAD_REQUEST", "VERSION_INVALID")
				return
			}
			v = n
		}
		writeJSON(w, 200, map[string]any{"keyVersion": v,
			"publicKey": fmt.Sprintf("-----BEGIN PUBLIC KEY-----\n%s-v%d\n-----END PUBLIC KEY-----\n", name, v)})
	default:
		apiErr(w, 404, "NOT_FOUND", "NOT_FOUND")
	}
}
