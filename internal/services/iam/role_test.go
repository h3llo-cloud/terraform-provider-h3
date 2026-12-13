package iam_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"h3terraform/internal/acctest"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

// rolesFake is h3iam's roles API (IAM wave D): /roles, /role-bindings[/{id}],
// /custom-roles[/{name}[/versions]]. A workspace without the feature answers 404.
type rolesFake struct {
	t        *testing.T
	srv      *httptest.Server
	mu       sync.Mutex
	seq      int
	off      bool
	bindings map[string]obj
	roles    map[string]obj // name → custom role
}

func newRolesFake(t *testing.T) *rolesFake {
	f := &rolesFake{t: t, bindings: map[string]obj{}, roles: map[string]obj{}}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *rolesFake) config(body string) string {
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

func (f *rolesFake) counts() (int, int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.bindings), len(f.roles)
}

func (f *rolesFake) serve(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	if r.Header.Get("X-H3-Key-Id") != acctest.KeyID ||
		!acctest.VerifyHMAC(acctest.SecretKey, acctest.BuildCanonicalRequest(r, body), r.Header.Get("X-H3-Signature")) {
		problem(w, 401, "Unauthorized", "invalid signature")
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	prefix := "/api/iam/v1/workspaces/" + workspace + "/"
	if f.off || !strings.HasPrefix(r.URL.Path, prefix) {
		problem(w, 404, "Not Found", "no route")
		return
	}
	rest := strings.TrimPrefix(r.URL.Path, prefix)
	parts := strings.Split(rest, "/")
	now := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC).Format(time.RFC3339)
	switch {
	case rest == "roles" && r.Method == "GET":
		roles := []obj{
			{"id": "s3.viewer", "kind": "service", "title": "S3: просмотр", "service": "s3", "permissions": []string{"s3:read"},
				"scopes": []string{"workspace", "project", "resource"}, "resource_types": []string{"bucket"}, "bind_via": "role-bindings"},
			{"id": "PROJ-ADM", "kind": "project", "title": "Администратор проекта", "permissions": []string{},
				"rights": []string{"resources.write"}, "scopes": []string{"workspace", "project"}, "bind_via": "access-bindings"},
		}
		for _, c := range f.roles {
			roles = append(roles, obj{"id": "custom." + c["name"].(string), "kind": "custom", "title": c["title"],
				"permissions": c["permissions"], "scopes": []string{"workspace", "project", "resource"}})
		}
		writeJSON(w, 200, obj{"roles": roles, "permissions": []obj{{"id": "s3:read", "service": "s3", "verb": "read", "title": "Просмотр"}}})
	case rest == "role-bindings" && r.Method == "POST":
		var in obj
		_ = json.Unmarshal(body, &in)
		if in["scope_type"] == "resource" {
			srn, _ := in["srn"].(string)
			if !strings.HasPrefix(srn, "srn:h3:") {
				problem(w, 422, "Validation failed", "srn")
				return
			}
			in["scope_id"] = strings.Split(srn, ":")[3]
		}
		if role, _ := in["role"].(string); strings.HasPrefix(role, "custom.") && f.roles[strings.TrimPrefix(role, "custom.")] == nil {
			problem(w, 404, "Not Found", "custom role not found")
			return
		}
		f.seq++
		in["id"] = fmt.Sprintf("rb-%d", f.seq)
		in["workspace_id"] = workspace
		in["cedar"] = "permit (principal, action, resource);"
		in["created_by"] = user
		in["created_at"] = now
		f.bindings[in["id"].(string)] = in
		writeJSON(w, 201, in)
	case len(parts) == 2 && parts[0] == "role-bindings":
		b := f.bindings[parts[1]]
		if b == nil {
			problem(w, 404, "Not Found", "role binding not found")
			return
		}
		if r.Method == "DELETE" {
			delete(f.bindings, parts[1])
			w.WriteHeader(204)
			return
		}
		writeJSON(w, 200, b)
	case rest == "custom-roles" && r.Method == "GET":
		list := []obj{}
		for _, c := range f.roles {
			list = append(list, c)
		}
		writeJSON(w, 200, obj{"custom_roles": list})
	case rest == "custom-roles" && r.Method == "POST":
		var in obj
		_ = json.Unmarshal(body, &in)
		name := in["name"].(string)
		if f.roles[name] != nil {
			problem(w, 409, "Conflict", "exists")
			return
		}
		f.seq++
		in["id"] = fmt.Sprintf("cr-%d", f.seq)
		in["version"] = 1
		in["permissions"] = sorted(in["permissions"])
		in["created_at"], in["updated_at"] = now, now
		f.roles[name] = in
		writeJSON(w, 201, in)
	case len(parts) == 2 && parts[0] == "custom-roles":
		c := f.roles[parts[1]]
		if c == nil {
			problem(w, 404, "Not Found", "custom role not found")
			return
		}
		switch r.Method {
		case "GET":
			writeJSON(w, 200, c)
		case "PUT":
			var in obj
			_ = json.Unmarshal(body, &in)
			if v, ok := in["version"].(float64); ok && int(v) != c["version"].(int) {
				problem(w, 409, "Conflict", "stale version")
				return
			}
			c["title"], c["description"], c["permissions"] = in["title"], in["description"], sorted(in["permissions"])
			c["version"] = c["version"].(int) + 1
			writeJSON(w, 200, c)
		case "DELETE":
			for _, b := range f.bindings {
				if b["role"] == "custom."+parts[1] {
					problem(w, 409, "Conflict", "bound")
					return
				}
			}
			delete(f.roles, parts[1])
			w.WriteHeader(204)
		}
	default:
		problem(w, 404, "Not Found", "no route")
	}
}

func sorted(v any) []string {
	var out []string
	for _, x := range v.([]any) {
		out = append(out, x.(string))
	}
	sort.Strings(out)
	return out
}

func rolesConfig(perms, title string) string {
	return fmt.Sprintf(`
resource "h3_iam_custom_role" "ci" {
  workspace_id = %[1]q
  name         = "ci"
  title        = %[3]q
  permissions  = [%[2]s]
}

resource "h3_iam_role_binding" "bucket" {
  workspace_id = %[1]q
  role         = "s3.viewer"
  subject_type = "user"
  subject_id   = "u-1"
  scope_type   = "resource"
  srn          = "srn:h3:s3:%[4]s:bucket/logs"
}

resource "h3_iam_role_binding" "custom" {
  workspace_id = %[1]q
  role         = h3_iam_custom_role.ci.role_id
  subject_type = "group"
  subject_id   = "g-1"
  scope_type   = "project"
}

data "h3_iam_role_catalog" "service" {
  workspace_id = %[1]q
  kind         = "service"
  depends_on   = [h3_iam_custom_role.ci]
}
`, workspace, perms, title, project)
}

func TestIAMRoles_Lifecycle(t *testing.T) {
	t.Parallel()
	f := newRolesFake(t)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.Providers(),
		CheckDestroy: func(*terraform.State) error {
			if b, c := f.counts(); b+c != 0 {
				return fmt.Errorf("%d bindings and %d custom roles left", b, c)
			}
			return nil
		},
		Steps: []resource.TestStep{
			{
				Config: f.config(rolesConfig(`"s3:read", "k8s:write"`, "CI")),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("h3_iam_custom_role.ci", "role_id", "custom.ci"),
					resource.TestCheckResourceAttr("h3_iam_custom_role.ci", "version", "1"),
					resource.TestCheckResourceAttr("h3_iam_role_binding.bucket", "scope_id", project),
					resource.TestCheckResourceAttr("h3_iam_role_binding.custom", "scope_id", project),
					resource.TestCheckResourceAttr("h3_iam_role_binding.custom", "role", "custom.ci"),
					resource.TestMatchResourceAttr("h3_iam_role_binding.bucket", "cedar", regexp.MustCompile(`^permit`)),
					resource.TestCheckResourceAttr("data.h3_iam_role_catalog.service", "roles.#", "1"),
					resource.TestCheckResourceAttr("data.h3_iam_role_catalog.service", "roles.0.id", "s3.viewer"),
					resource.TestCheckResourceAttr("data.h3_iam_role_catalog.service", "permissions.0.id", "s3:read"),
				),
			},
			{Config: f.config(rolesConfig(`"k8s:write", "s3:read"`, "CI")), PlanOnly: true},
			{
				Config: f.config(rolesConfig(`"s3:read", "k8s:write", "k8s:delete"`, "CI 2")),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction("h3_iam_custom_role.ci", plancheck.ResourceActionUpdate),
					plancheck.ExpectResourceAction("h3_iam_role_binding.custom", plancheck.ResourceActionNoop),
				}},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("h3_iam_custom_role.ci", "version", "2"),
					resource.TestCheckResourceAttr("h3_iam_custom_role.ci", "permissions.#", "3"),
				),
			},
			{
				ResourceName:                         "h3_iam_custom_role.ci",
				ImportState:                          true,
				ImportStateId:                        workspace + "/custom.ci",
				ImportStateVerify:                    true,
				ImportStateVerifyIdentifierAttribute: "name",
			},
			{
				ResourceName: "h3_iam_role_binding.bucket",
				ImportState:  true,
				ImportStateIdFunc: func(s *terraform.State) (string, error) {
					return workspace + "/" + s.RootModule().Resources["h3_iam_role_binding.bucket"].Primary.ID, nil
				},
				ImportStateVerify: true,
			},
		},
	})
}

func TestIAMRoles_Validation(t *testing.T) {
	t.Parallel()
	f := newRolesFake(t)
	for _, c := range []struct {
		cfg, want string
	}{
		{`resource "h3_iam_role_binding" "x" {
  workspace_id = "` + workspace + `"
  role = "viewer"
  subject_type = "user"
  subject_id = "u"
  scope_type = "resource"
}`, "задайте srn"},
		{`resource "h3_iam_role_binding" "x" {
  workspace_id = "` + workspace + `"
  role = "viewer"
  subject_type = "robot"
  subject_id = "u"
  scope_type = "folder"
}`, "Недопустимая область"},
		{`resource "h3_iam_role_binding" "x" {
  workspace_id = "` + workspace + `"
  role = "viewer"
  subject_type = "user"
  subject_id = "u"
  scope_type = "project"
  srn = "srn:h3:s3:x:bucket/y"
}`, "Лишний srn"},
		{`resource "h3_iam_custom_role" "x" {
  workspace_id = "` + workspace + `"
  name = "Bad_Name"
  title = ""
  permissions = []
}`, "Неверное имя роли"},
	} {
		resource.UnitTest(t, resource.TestCase{
			ProtoV6ProviderFactories: acctest.Providers(),
			Steps:                    []resource.TestStep{{Config: f.config(c.cfg), ExpectError: regexp.MustCompile(c.want)}},
		})
	}
}

func TestIAMRoles_FeatureOff(t *testing.T) {
	t.Parallel()
	f := newRolesFake(t)
	f.off = true
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.Providers(),
		Steps: []resource.TestStep{{
			Config:      f.config(`data "h3_iam_role_catalog" "all" { workspace_id = "` + workspace + `" }`),
			ExpectError: regexp.MustCompile(`недоступны для workspace`),
		}},
	})
}
