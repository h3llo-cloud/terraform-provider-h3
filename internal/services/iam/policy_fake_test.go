package iam_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"h3terraform/internal/acctest"
)

// policyFake is h3iam's policy API as agreed for the parallel implementation
// (06.12.2026): /api/iam/v1/workspaces/{ws}/policies[:validate], /{id},
// /{id}/attachments[/{aid}]. Errors are RFC 9457 problems; a workspace without
// the feature answers 404 on every route. Requests must be HMAC-signed.
type policyFake struct {
	t     *testing.T
	srv   *httptest.Server
	mu    sync.Mutex
	seq   int
	off   bool
	pols  map[string]obj // id → policy (document kept as raw JSON)
	atts  map[string]obj // id → attachment
	calls []string
	// versionAsString answers version as "3" instead of 3.
	versionAsString bool
}

const workspace = "00000000-0000-4000-8000-0000000000cc"

func newPolicyFake(t *testing.T) *policyFake {
	f := &policyFake{t: t, pols: map[string]obj{}, atts: map[string]obj{}}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *policyFake) config(body string) string {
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

func (f *policyFake) setOff(off bool) { f.mu.Lock(); f.off = off; f.mu.Unlock() }

func (f *policyFake) counts() (int, int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.pols), len(f.atts)
}

func (f *policyFake) onlyPolicy() obj {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, p := range f.pols {
		return p
	}
	return nil
}

func problem(w http.ResponseWriter, code int, title, detail string) {
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(obj{"type": "about:blank", "title": title, "status": code, "detail": detail})
}

func (f *policyFake) serve(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	if r.Header.Get("X-H3-Key-Id") != acctest.KeyID ||
		!acctest.VerifyHMAC(acctest.SecretKey, acctest.BuildCanonicalRequest(r, body), r.Header.Get("X-H3-Signature")) {
		problem(w, 401, "Unauthorized", "invalid signature")
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, r.Method+" "+r.URL.Path)
	prefix := "/api/iam/v1/workspaces/" + workspace + "/"
	if f.off || !strings.HasPrefix(r.URL.Path, prefix) {
		problem(w, 404, "Not Found", "no route")
		return
	}
	rest := strings.TrimPrefix(r.URL.Path, prefix)
	parts := strings.Split(rest, "/")
	switch {
	case rest == "policies:validate" && r.Method == "POST":
		f.validate(w, body)
	case rest == "policies" && r.Method == "GET":
		list := []obj{}
		for _, p := range f.pols {
			list = append(list, f.out(p))
		}
		writeJSON(w, 200, obj{"policies": list})
	case rest == "policies" && r.Method == "POST":
		f.write(w, body, nil)
	case len(parts) == 2 && parts[0] == "policies":
		p := f.pols[parts[1]]
		if p == nil {
			problem(w, 404, "Not Found", "policy not found")
			return
		}
		switch r.Method {
		case "GET":
			writeJSON(w, 200, f.out(p))
		case "PUT":
			f.write(w, body, p)
		case "DELETE":
			for id, a := range f.atts {
				if a["policy_id"] == p["id"] {
					delete(f.atts, id)
				}
			}
			delete(f.pols, parts[1])
			w.WriteHeader(204)
		default:
			problem(w, 405, "Method Not Allowed", r.Method)
		}
	case len(parts) >= 3 && parts[0] == "policies" && parts[2] == "attachments":
		p := f.pols[parts[1]]
		if p == nil {
			problem(w, 404, "Not Found", "policy not found")
			return
		}
		f.attachments(w, r, body, p, parts[3:])
	default:
		problem(w, 404, "Not Found", "no route")
	}
}

func (f *policyFake) out(p obj) obj {
	o := obj{}
	for k, v := range p {
		o[k] = v
	}
	if f.versionAsString {
		o["version"] = fmt.Sprint(p["version"])
	}
	return o
}

// check is the server validator: statements with effect allow/deny and
// actions; "*:*" is a warning, an unknown effect an error with a JSON path.
func check(doc json.RawMessage) (errs, warns []obj) {
	var d struct {
		Statements []struct {
			Effect  string   `json:"effect"`
			Actions []string `json:"actions"`
		} `json:"statements"`
	}
	if err := json.Unmarshal(doc, &d); err != nil {
		return []obj{{"path": "$", "code": "INVALID_JSON", "message": err.Error()}}, nil
	}
	for i, s := range d.Statements {
		if s.Effect != "allow" && s.Effect != "deny" {
			errs = append(errs, obj{"path": fmt.Sprintf("$.statements[%d].effect", i), "code": "INVALID_EFFECT",
				"message": "effect must be allow or deny"})
		}
		for j, a := range s.Actions {
			if a == "*" {
				warns = append(warns, obj{"path": fmt.Sprintf("$.statements[%d].actions[%d]", i, j),
					"code": "WILDCARD_ACTION", "message": "grants every action"})
			}
		}
	}
	return errs, warns
}

func (f *policyFake) validate(w http.ResponseWriter, body []byte) {
	var in struct {
		Document json.RawMessage `json:"document"`
	}
	_ = json.Unmarshal(body, &in)
	errs, warns := check(in.Document)
	writeJSON(w, 200, obj{"valid": len(errs) == 0, "errors": orEmpty(errs), "warnings": orEmpty(warns),
		"cedar": "permit (principal, action, resource);"})
}

func orEmpty(l []obj) []obj {
	if l == nil {
		return []obj{}
	}
	return l
}

func (f *policyFake) write(w http.ResponseWriter, body []byte, cur obj) {
	var in struct {
		Name        string          `json:"name"`
		Description string          `json:"description"`
		Document    json.RawMessage `json:"document"`
	}
	if err := json.Unmarshal(body, &in); err != nil || in.Name == "" || len(in.Document) == 0 {
		problem(w, 400, "Bad Request", "name and document are required")
		return
	}
	if errs, _ := check(in.Document); len(errs) > 0 {
		problem(w, 422, "Invalid policy", fmt.Sprint(errs))
		return
	}
	for _, p := range f.pols {
		if p["name"] == in.Name && (cur == nil || p["id"] != cur["id"]) {
			problem(w, 409, "Conflict", "policy name exists")
			return
		}
	}
	// Re-encode the document the way a server would (key order and spacing differ from the request).
	var doc any
	_ = json.Unmarshal(in.Document, &doc)
	pretty, _ := json.MarshalIndent(doc, "", "    ")
	now := time.Now().UTC().Format(time.RFC3339)
	if cur == nil {
		f.seq++
		cur = obj{"id": fmt.Sprintf("pol-%04d", f.seq), "workspace_id": workspace, "version": 0,
			"created_by": user, "created_at": now}
		f.pols[cur["id"].(string)] = cur
	}
	cur["name"], cur["description"], cur["document"] = in.Name, in.Description, json.RawMessage(pretty)
	cur["version"] = cur["version"].(int) + 1
	cur["updated_at"] = now
	code := 200
	if cur["version"].(int) == 1 {
		code = 201
	}
	writeJSON(w, code, f.out(cur))
}

func (f *policyFake) attachments(w http.ResponseWriter, r *http.Request, body []byte, p obj, rest []string) {
	switch {
	case len(rest) == 0 && r.Method == "GET":
		list := []obj{}
		for _, a := range f.atts {
			if a["policy_id"] == p["id"] {
				list = append(list, a)
			}
		}
		writeJSON(w, 200, obj{"attachments": list})
	case len(rest) == 0 && r.Method == "POST":
		var in map[string]string
		_ = json.Unmarshal(body, &in)
		if in["subject_id"] == "" || in["scope_id"] == "" {
			problem(w, 400, "Bad Request", "subject_id and scope_id are required")
			return
		}
		f.seq++
		a := obj{"id": fmt.Sprintf("att-%04d", f.seq), "policy_id": p["id"], "subject_type": in["subject_type"],
			"subject_id": in["subject_id"], "scope_type": in["scope_type"], "scope_id": in["scope_id"],
			"created_by": user, "created_at": time.Now().UTC().Format(time.RFC3339)}
		f.atts[a["id"].(string)] = a
		writeJSON(w, 201, a)
	case len(rest) == 1 && r.Method == "DELETE":
		if a := f.atts[rest[0]]; a == nil || a["policy_id"] != p["id"] {
			problem(w, 404, "Not Found", "attachment not found")
			return
		}
		delete(f.atts, rest[0])
		w.WriteHeader(204)
	default:
		problem(w, 405, "Method Not Allowed", r.Method)
	}
}
