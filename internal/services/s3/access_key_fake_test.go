package s3_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"h3terraform/internal/acctest"
)

// A fake of the h3s3 S3 access keys v2 public API (API-CONTRACT 12.12.2026, h3s3 feat/s3-access-keys-v2):
// /api/s3/v1/projects/{project}/keys…, HMAC-signed requests, problem+json errors, unknown JSON fields refused,
// Idempotency-Key on create (a repeat answers 409 CONFLICT with key_id).

const project = acctest.Project

type fakeKey struct {
	KeyID, Name, Description, Access, Status, AccessKeyID, Secret string
	Permissions                                                   []string
	Scope                                                         map[string]any
	ExpiresAt                                                     *string
	IgnorePublicACLs                                              bool
}

type fake struct {
	t      *testing.T
	srv    *httptest.Server
	mu     sync.Mutex
	seq    int
	keys   map[string]*fakeKey // key_id -> key (one project)
	idem   map[string]string   // Idempotency-Key -> key_id
	calls  []string
	denied bool // every request answers 403 SCOPE_DENIED
	// lose502 answers the next create with 502 after the key was made (a gateway timeout).
	lose502 bool
}

func newFake(t *testing.T) *fake {
	f := &fake{t: t, keys: map[string]*fakeKey{}, idem: map[string]string{}}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fake) config(body string) string { return f.configRetries(0, body) }

func (f *fake) configRetries(retries int, body string) string {
	return fmt.Sprintf(`
provider "h3" {
  api_endpoint = %q
  key_id       = %q
  secret_key   = %q
  max_retries  = %d
  project_id   = %q
}
`, f.srv.URL, acctest.KeyID, acctest.SecretKey, retries, project) + body
}

func (f *fake) live() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, k := range f.keys {
		if k.Status != "revoked" {
			n++
		}
	}
	return n
}

func (f *fake) get(id string) fakeKey {
	f.mu.Lock()
	defer f.mu.Unlock()
	return *f.keys[id]
}

func (f *fake) set(id string, fn func(*fakeKey)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn(f.keys[id])
}

func (f *fake) count(prefix string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.calls {
		if strings.HasPrefix(c, prefix) {
			n++
		}
	}
	return n
}

func problem(w http.ResponseWriter, status int, code, detail string, extra map[string]any) {
	b := map[string]any{"type": "about:blank", "title": http.StatusText(status), "status": status, "code": code, "detail": detail}
	for k, v := range extra {
		b[k] = v
	}
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(b)
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func decode(body []byte, v any) bool {
	dec := json.NewDecoder(strings.NewReader(string(body)))
	dec.DisallowUnknownFields()
	return dec.Decode(v) == nil
}

var accessPerms = map[string][]string{
	"full": {"list", "read", "write", "delete"}, "read_only": {"list", "read"},
	"write_only": {"write"}, "read_write": {"list", "read", "write"},
}

func view(k *fakeKey, secret bool) map[string]any {
	out := map[string]any{"key_id": k.KeyID, "project_id": project, "name": k.Name, "description": k.Description,
		"access": k.Access, "permissions": k.Permissions, "scope": k.Scope, "access_key_id": k.AccessKeyID,
		"status": k.Status, "created_at": "2026-12-12T10:00:00Z", "created_by": "u1", "updated_at": "2026-12-12T10:00:00Z",
		"expires_at": k.ExpiresAt, "disabled_at": nil, "revoked_at": nil, "revoked_by": nil, "last_used_at": nil,
		"replaces_key_id": nil, "ignore_public_acls": k.IgnorePublicACLs}
	if secret {
		out["secret_access_key"] = k.Secret
		out["endpoint_url"] = "https://storage.h3llo.cloud"
	}
	return out
}

// checkScope validates a scope as h3s3 does; "" means fine.
func checkScope(s map[string]any) string {
	var buckets []string
	if raw, ok := s["buckets"].([]any); ok {
		for _, b := range raw {
			buckets = append(buckets, fmt.Sprint(b))
		}
	}
	prefix, _ := s["prefix"].(string)
	switch s["type"] {
	case "all":
		if len(buckets) > 0 || prefix != "" {
			return "scope.buckets"
		}
	case "buckets":
		if len(buckets) < 1 || len(buckets) > 20 || prefix != "" {
			return "scope.buckets"
		}
	case "prefix":
		if len(buckets) != 1 || prefix == "" {
			return "scope.prefix"
		}
	default:
		return "scope.type"
	}
	slices.Sort(buckets)
	s["buckets"] = buckets
	if buckets == nil {
		s["buckets"] = []string{}
	}
	s["prefix"] = prefix
	return ""
}

func normTime(s string) (string, bool) {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return "", false
	}
	return t.UTC().Format(time.RFC3339), true
}

func (f *fake) serve(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	if r.Header.Get("X-H3-Key-Id") != acctest.KeyID ||
		!acctest.VerifyHMAC(acctest.SecretKey, acctest.BuildCanonicalRequest(r, body), r.Header.Get("X-H3-Signature")) {
		problem(w, 401, "UNAUTHENTICATED", "invalid signature", nil)
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, r.Method+" "+r.URL.Path)
	base := "/api/s3/v1/projects/" + project + "/keys"
	if !strings.HasPrefix(r.URL.Path, base) {
		problem(w, 404, "NOT_FOUND", "no route", nil)
		return
	}
	if f.denied {
		need := map[string]string{"GET": "s3-keys:read", "DELETE": "s3-keys:delete"}[r.Method]
		if need == "" {
			need = "s3-keys:write"
		}
		problem(w, 403, "SCOPE_DENIED", "the API key has no scope "+need, map[string]any{"required_scope": need})
		return
	}
	rest := strings.Trim(strings.TrimPrefix(r.URL.Path, base), "/")
	if rest == "" {
		switch r.Method {
		case "GET":
			items := []map[string]any{}
			for _, k := range f.keys {
				items = append(items, view(k, false))
			}
			writeJSON(w, 200, map[string]any{"items": items})
		case "POST":
			if id, ok := f.idem[r.Header.Get("Idempotency-Key")]; ok && r.Header.Get("Idempotency-Key") != "" {
				problem(w, 409, "CONFLICT", "repeated Idempotency-Key", map[string]any{"key_id": id})
				return
			}
			var req struct {
				Name             string         `json:"name"`
				Description      string         `json:"description"`
				Access           string         `json:"access"`
				Scope            map[string]any `json:"scope"`
				ExpiresAt        *string        `json:"expires_at"`
				IgnorePublicACLs bool           `json:"ignore_public_acls"`
			}
			if !decode(body, &req) {
				problem(w, 400, "BAD_REQUEST", "bad JSON", nil)
				return
			}
			perms, ok := accessPerms[req.Access]
			if !ok {
				problem(w, 422, "VALIDATION_FAILED", "access", nil)
				return
			}
			if fld := checkScope(req.Scope); fld != "" {
				problem(w, 422, "VALIDATION_FAILED", "invalid scope", map[string]any{"errors": []map[string]string{{"field": fld, "reason": "invalid"}}})
				return
			}
			for _, k := range f.keys {
				if k.Name == req.Name && k.Status != "revoked" {
					problem(w, 409, "ALREADY_EXISTS", "a key named "+req.Name+" exists", nil)
					return
				}
			}
			if req.ExpiresAt != nil {
				n, ok := normTime(*req.ExpiresAt)
				if !ok {
					problem(w, 422, "VALIDATION_FAILED", "expires_at", nil)
					return
				}
				req.ExpiresAt = &n
			}
			f.seq++
			k := &fakeKey{KeyID: fmt.Sprintf("k%011d", f.seq), Name: req.Name, Description: req.Description, Access: req.Access,
				Permissions: perms, Scope: req.Scope, ExpiresAt: req.ExpiresAt, IgnorePublicACLs: req.IgnorePublicACLs,
				Status: "active", AccessKeyID: fmt.Sprintf("AK%d", f.seq), Secret: fmt.Sprintf("SECRET%d", f.seq)}
			f.keys[k.KeyID] = k
			if ik := r.Header.Get("Idempotency-Key"); ik != "" {
				f.idem[ik] = k.KeyID
			}
			if f.lose502 {
				f.lose502 = false
				problem(w, 502, "BAD_GATEWAY", "upstream timeout", nil)
				return
			}
			writeJSON(w, 201, view(k, true))
		default:
			problem(w, 405, "METHOD_NOT_ALLOWED", "", nil)
		}
		return
	}
	parts := strings.SplitN(rest, "/", 2)
	k := f.keys[parts[0]]
	if k == nil {
		problem(w, 404, "NOT_FOUND", "key not found", nil)
		return
	}
	action := ""
	if len(parts) == 2 {
		action = parts[1]
	}
	frozen := k.Status == "revoked" || k.Status == "expired"
	switch {
	case action == "" && r.Method == "GET":
		writeJSON(w, 200, view(k, false))
	case action == "" && r.Method == "PATCH":
		if frozen {
			problem(w, 409, "CONFLICT", "the key is "+k.Status, nil)
			return
		}
		var req struct {
			Name        *string         `json:"name"`
			Description *string         `json:"description"`
			Access      *string         `json:"access"`
			Scope       map[string]any  `json:"scope"`
			ExpiresAt   json.RawMessage `json:"expires_at"`
		}
		if !decode(body, &req) {
			problem(w, 400, "BAD_REQUEST", "bad JSON", nil)
			return
		}
		if req.Name != nil {
			k.Name = *req.Name
		}
		if req.Description != nil {
			k.Description = *req.Description
		}
		if req.Access != nil {
			perms, ok := accessPerms[*req.Access]
			if !ok {
				problem(w, 422, "VALIDATION_FAILED", "access", nil)
				return
			}
			k.Access, k.Permissions = *req.Access, perms
		}
		if req.Scope != nil {
			if fld := checkScope(req.Scope); fld != "" {
				problem(w, 422, "VALIDATION_FAILED", "invalid scope", nil)
				return
			}
			k.Scope = req.Scope
		}
		if len(req.ExpiresAt) > 0 {
			if string(req.ExpiresAt) == "null" {
				k.ExpiresAt = nil
			} else {
				var s string
				_ = json.Unmarshal(req.ExpiresAt, &s)
				n, ok := normTime(s)
				if !ok {
					problem(w, 422, "VALIDATION_FAILED", "expires_at", nil)
					return
				}
				k.ExpiresAt = &n
			}
		}
		writeJSON(w, 200, view(k, false))
	case action == "" && r.Method == "DELETE":
		k.Status = "revoked"
		w.WriteHeader(204)
	case (action == "disable" || action == "enable") && r.Method == "POST":
		if frozen {
			problem(w, 409, "CONFLICT", "the key is "+k.Status, nil)
			return
		}
		k.Status = map[string]string{"disable": "disabled", "enable": "active"}[action]
		writeJSON(w, 200, view(k, false))
	default:
		problem(w, 404, "NOT_FOUND", "no route", nil)
	}
}
