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

// groupFake is h3iam's groups / access bindings API (access.go of h3iam,
// IAM wave 1/B) plus GET /api/iam/v1/roles and /whoami. Errors are
// {"error": "..."}; a workspace without the feature answers 404 everywhere.
type groupFake struct {
	t        *testing.T
	srv      *httptest.Server
	mu       sync.Mutex
	seq      int
	off      bool
	groups   map[string]obj
	members  map[string]map[string]obj // group → user → member
	bindings map[string]obj
	calls    []string
}

const (
	member2 = "00000000-0000-4000-8000-0000000000b2"
	saPrinc = "00000000-0000-4000-8000-0000000000b3"
)

func newGroupFake(t *testing.T) *groupFake {
	f := &groupFake{t: t, groups: map[string]obj{}, members: map[string]map[string]obj{}, bindings: map[string]obj{}}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *groupFake) config(body string) string {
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

func (f *groupFake) setOff(off bool) { f.mu.Lock(); f.off = off; f.mu.Unlock() }

func (f *groupFake) counts() (g, m, b int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, ms := range f.members {
		m += len(ms)
	}
	return len(f.groups), m, len(f.bindings)
}

func gErr(w http.ResponseWriter, code int, msg string) { writeJSON(w, code, obj{"error": msg}) }

func (f *groupFake) id() string {
	f.seq++
	return fmt.Sprintf("00000000-0000-4000-9000-%012d", f.seq)
}

func (f *groupFake) serve(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	if r.Header.Get("X-H3-Key-Id") != acctest.KeyID ||
		!acctest.VerifyHMAC(acctest.SecretKey, acctest.BuildCanonicalRequest(r, body), r.Header.Get("X-H3-Signature")) {
		gErr(w, 401, "invalid signature")
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, r.Method+" "+r.URL.Path)
	var in obj
	_ = json.Unmarshal(body, &in)
	now := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC).Format(time.RFC3339)
	switch r.URL.Path {
	case "/api/iam/v1/roles":
		writeJSON(w, 200, obj{"roles": []obj{
			{"code": "COMP-ADM", "scope": "workspace", "title": "Администратор", "description": "d", "permissions": []string{"members.manage"},
				"bindable": true, "service_account_bindable": false, "business_only": false},
			{"code": "PROJ-VIEWER", "scope": "project", "title": "Наблюдатель", "description": "d", "permissions": []string{"resources.list"},
				"bindable": true, "service_account_bindable": true, "business_only": false},
		}, "permissions": []obj{{"code": "members.manage", "description": "участники"}, {"code": "resources.list", "description": "список"}}})
		return
	case "/api/iam/v1/whoami":
		writeJSON(w, 200, obj{"principal_type": "user", "user_id": user, "auth": "api_key",
			"key":        obj{"key_id": acctest.KeyID, "project_ids": []string{project}, "scopes": []string{"iam:read"}, "unscoped": false},
			"workspaces": []obj{{"id": workspace, "type": "individual", "roles": []string{"OWNER"}}}})
		return
	}
	prefix := "/api/iam/v1/workspaces/" + workspace + "/"
	if f.off || !strings.HasPrefix(r.URL.Path, prefix) {
		gErr(w, 404, "not found")
		return
	}
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, prefix), "/")
	switch {
	case parts[0] == "groups" && len(parts) == 1 && r.Method == "GET":
		l := []obj{}
		for _, g := range f.groups {
			l = append(l, f.groupOut(g))
		}
		writeJSON(w, 200, obj{"groups": l})
	case parts[0] == "groups" && len(parts) == 1 && r.Method == "POST":
		for _, g := range f.groups {
			if g["name"] == in["name"] {
				gErr(w, 409, "group exists")
				return
			}
		}
		g := obj{"id": f.id(), "workspace_id": workspace, "name": in["name"], "description": in["description"],
			"created_by": user, "created_at": now, "updated_at": now}
		f.groups[g["id"].(string)] = g
		f.members[g["id"].(string)] = map[string]obj{}
		writeJSON(w, 201, f.groupOut(g))
	case parts[0] == "groups" && len(parts) >= 2:
		g := f.groups[parts[1]]
		if g == nil {
			gErr(w, 404, "group not found")
			return
		}
		gid := parts[1]
		switch {
		case len(parts) == 2 && r.Method == "GET":
			ms := []obj{}
			for _, m := range f.members[gid] {
				ms = append(ms, m)
			}
			writeJSON(w, 200, obj{"group": f.groupOut(g), "members": ms})
		case len(parts) == 2 && r.Method == "PATCH":
			g["description"] = in["description"]
			writeJSON(w, 200, f.groupOut(g))
		case len(parts) == 2 && r.Method == "DELETE":
			delete(f.groups, gid)
			delete(f.members, gid)
			for id, b := range f.bindings {
				if b["subject_id"] == gid {
					delete(f.bindings, id)
				}
			}
			w.WriteHeader(204)
		case len(parts) == 3 && parts[2] == "members" && r.Method == "POST":
			u, _ := in["user_id"].(string)
			if u != user && u != member2 {
				gErr(w, 400, "user "+u+" is not a member of the workspace")
				return
			}
			f.members[gid][u] = obj{"user_id": u, "added_by": user, "added_at": now}
			w.WriteHeader(204)
		case len(parts) == 4 && parts[2] == "members" && r.Method == "DELETE":
			delete(f.members[gid], parts[3])
			w.WriteHeader(204)
		default:
			gErr(w, 405, "method")
		}
	case parts[0] == "access-bindings" && len(parts) == 1 && r.Method == "GET":
		l := []obj{}
		for _, b := range f.bindings {
			l = append(l, b)
		}
		writeJSON(w, 200, obj{"access_bindings": l})
	case parts[0] == "access-bindings" && len(parts) == 1 && r.Method == "POST":
		sub, _ := in["subject"].(map[string]any)
		res, _ := in["resource"].(map[string]any)
		if in["role"] != strings.ToUpper(fmt.Sprint(in["role"])) {
			gErr(w, 400, "role must be upper case on the wire")
			return
		}
		if sub["type"] == "group" && f.groups[fmt.Sprint(sub["id"])] == nil {
			gErr(w, 404, "group not found")
			return
		}
		if in["role"] == "AUDITOR" && res["type"] != "workspace" {
			gErr(w, 400, "role AUDITOR is a workspace role")
			return
		}
		b := obj{"id": f.id(), "workspace_id": workspace, "role": in["role"], "subject_type": sub["type"], "subject_id": sub["id"],
			"resource_type": res["type"], "resource_id": res["id"], "created_by": user, "created_at": now}
		f.bindings[b["id"].(string)] = b
		writeJSON(w, 201, b)
	case parts[0] == "access-bindings" && len(parts) == 2 && r.Method == "DELETE":
		if f.bindings[parts[1]] == nil {
			gErr(w, 404, "access binding not found")
			return
		}
		delete(f.bindings, parts[1])
		w.WriteHeader(204)
	default:
		gErr(w, 404, "not found")
	}
}

func (f *groupFake) groupOut(g obj) obj {
	o := obj{}
	for k, v := range g {
		o[k] = v
	}
	o["member_count"] = len(f.members[g["id"].(string)])
	return o
}
