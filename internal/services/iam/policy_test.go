package iam_test

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"testing"

	"h3terraform/internal/acctest"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

const saSubject = "sa-abcdefghijklmnopqrstuvwxyz"

// policyJSONEncode is the policy as jsonencode() in HCL.
func policyJSONEncode(desc, action string) string {
	return fmt.Sprintf(`
resource "h3_iam_policy" "logs" {
  workspace_id = %q
  name         = "read-logs"
  description  = %q
  policy = jsonencode({
    version = "2026-12-06"
    statements = [
      {
        sid       = "ReadLogs"
        effect    = "allow"
        actions   = [%q, "s3:list"]
        resources = ["srn:h3:s3:%s:bucket/logs-*"]
        conditions = { ip_in = ["203.0.113.0/24"], mfa = true }
      },
      { effect = "deny", actions = ["db:delete"], resources = ["*"] }
    ]
  })
}
`, workspace, desc, action, project)
}

// policyHeredoc is the same document as policyJSONEncode(…, "s3:read"), other key order and spacing.
func policyHeredoc(desc string) string {
	return fmt.Sprintf(`
resource "h3_iam_policy" "logs" {
  workspace_id = %q
  name         = "read-logs"
  description  = %q
  policy       = <<-EOT
    {
      "statements": [
        {"resources": ["srn:h3:s3:%s:bucket/logs-*"], "actions": ["s3:read", "s3:list"],
         "conditions": {"mfa": true, "ip_in": ["203.0.113.0/24"]}, "effect": "allow", "sid": "ReadLogs"},
        {"resources": ["*"], "effect": "deny", "actions": ["db:delete"]}
      ],
      "version": "2026-12-06"
    }
  EOT
}
`, workspace, desc, project)
}

func attachments(subject string) string {
	return fmt.Sprintf(`
resource "h3_iam_policy_attachment" "ws" {
  workspace_id = %[1]q
  policy_id    = h3_iam_policy.logs.id
  subject_type = "service_account"
  subject_id   = %[2]q
  scope_type   = "workspace"
}

resource "h3_iam_policy_attachment" "proj" {
  workspace_id = %[1]q
  policy_id    = h3_iam_policy.logs.id
  subject_type = "user"
  subject_id   = %[3]q
  scope_type   = "project"
}
`, workspace, subject, user)
}

func TestIAMPolicy_LifecycleImport(t *testing.T) {
	t.Parallel()
	f := newPolicyFake(t)
	var attWS string
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.Providers(),
		CheckDestroy: func(*terraform.State) error {
			if p, a := f.counts(); p+a != 0 {
				return fmt.Errorf("%d policies and %d attachments left", p, a)
			}
			return nil
		},
		Steps: []resource.TestStep{
			{
				Config: f.config(policyJSONEncode("logs", "s3:read") + attachments(saSubject)),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestMatchResourceAttr("h3_iam_policy.logs", "id", regexp.MustCompile(`^pol-`)),
					resource.TestCheckResourceAttr("h3_iam_policy.logs", "version", "1"),
					resource.TestCheckResourceAttr("h3_iam_policy.logs", "created_by", user),
					resource.TestCheckResourceAttrPair("h3_iam_policy_attachment.ws", "policy_id", "h3_iam_policy.logs", "id"),
					resource.TestCheckResourceAttr("h3_iam_policy_attachment.ws", "scope_id", workspace),
					resource.TestCheckResourceAttr("h3_iam_policy_attachment.proj", "scope_id", project),
					resource.TestCheckResourceAttr("h3_iam_policy_attachment.proj", "subject_type", "user"),
					func(s *terraform.State) error {
						attWS = s.RootModule().Resources["h3_iam_policy_attachment.ws"].Primary.ID
						// The server keeps the document pretty-printed; the provider sends it compact.
						if doc := string(f.onlyPolicy()["document"].(json.RawMessage)); !strings.Contains(doc, "\n") {
							return fmt.Errorf("fake did not re-encode the document: %s", doc)
						}
						return nil
					},
				),
			},
			// The server's spelling of the document is not a diff.
			{Config: f.config(policyJSONEncode("logs", "s3:read") + attachments(saSubject)), PlanOnly: true},
			{
				// The same document as a heredoc with other key order: Terraform shows a whitespace-only
				// update (config spelling is kept in state), the provider sends nothing and the version stays.
				Config: f.config(policyHeredoc("logs") + attachments(saSubject)),
				Check:  resource.TestCheckResourceAttr("h3_iam_policy.logs", "version", "1"),
			},
			{Config: f.config(policyHeredoc("logs") + attachments(saSubject)), PlanOnly: true},
			{
				Config: f.config(policyJSONEncode("logs bucket", "s3:read") + attachments(saSubject)),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction("h3_iam_policy.logs", plancheck.ResourceActionUpdate),
					plancheck.ExpectResourceAction("h3_iam_policy_attachment.ws", plancheck.ResourceActionNoop),
				}},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("h3_iam_policy.logs", "description", "logs bucket"),
					resource.TestCheckResourceAttr("h3_iam_policy.logs", "version", "2"),
				),
			},
			{
				Config: f.config(policyJSONEncode("logs bucket", "s3:write") + attachments(saSubject)),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction("h3_iam_policy.logs", plancheck.ResourceActionUpdate),
				}},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("h3_iam_policy.logs", "version", "3"),
					resource.TestCheckResourceAttrWith("h3_iam_policy.logs", "policy", func(v string) error {
						if !strings.Contains(v, "s3:write") {
							return fmt.Errorf("policy not updated: %s", v)
						}
						return nil
					}),
				),
			},
			{
				ResourceName: "h3_iam_policy.logs",
				ImportState:  true,
				ImportStateIdFunc: func(s *terraform.State) (string, error) {
					return workspace + "/" + s.RootModule().Resources["h3_iam_policy.logs"].Primary.ID, nil
				},
				ImportStateVerify: true,
				// jsonencode() and the normalized API document are the same JSON with other spelling.
				ImportStateVerifyIgnore: []string{"policy"},
			},
			{
				ResourceName: "h3_iam_policy_attachment.ws",
				ImportState:  true,
				ImportStateIdFunc: func(s *terraform.State) (string, error) {
					return workspace + "/" + s.RootModule().Resources["h3_iam_policy.logs"].Primary.ID + "/" + attWS, nil
				},
				ImportStateVerify: true,
			},
			{
				// Another subject is a new attachment.
				Config: f.config(policyJSONEncode("logs bucket", "s3:write") + attachments("sa-bbbbbbbbbbbbbbbbbbbbbbbbbb")),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction("h3_iam_policy_attachment.ws", plancheck.ResourceActionDestroyBeforeCreate),
					plancheck.ExpectResourceAction("h3_iam_policy_attachment.proj", plancheck.ResourceActionNoop),
				}},
				Check: resource.TestCheckResourceAttr("h3_iam_policy_attachment.ws", "subject_id", "sa-bbbbbbbbbbbbbbbbbbbbbbbbbb"),
			},
		},
	})
}

func TestIAMPolicy_VersionAsString(t *testing.T) {
	t.Parallel()
	f := newPolicyFake(t)
	f.versionAsString = true
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.Providers(),
		Steps: []resource.TestStep{{
			Config: f.config(policyJSONEncode("logs", "s3:read")),
			Check:  resource.TestCheckResourceAttr("h3_iam_policy.logs", "version", "1"),
		}},
	})
}

func TestIAMPolicy_FeatureOffKeepsState(t *testing.T) {
	t.Parallel()
	f := newPolicyFake(t)
	cfg := f.config(policyJSONEncode("logs", "s3:read") + attachments(saSubject))
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.Providers(),
		Steps: []resource.TestStep{
			{Config: cfg},
			{
				PreConfig:   func() { f.setOff(true) },
				Config:      cfg,
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`недоступны для workspace`),
			},
			{
				PreConfig: func() { f.setOff(false) },
				Config:    cfg,
				PlanOnly:  true,
				Check: func(*terraform.State) error {
					if p, a := f.counts(); p != 1 || a != 2 {
						return fmt.Errorf("want 1 policy and 2 attachments, got %d and %d", p, a)
					}
					return nil
				},
			},
		},
	})
}

func TestIAMPolicy_FeatureOffOnCreate(t *testing.T) {
	t.Parallel()
	f := newPolicyFake(t)
	f.setOff(true)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.Providers(),
		Steps: []resource.TestStep{{
			Config:      f.config(policyJSONEncode("logs", "s3:read")),
			ExpectError: regexp.MustCompile(`недоступны для workspace`),
		}},
	})
}

func TestIAMPolicy_DeletedOutside(t *testing.T) {
	t.Parallel()
	f := newPolicyFake(t)
	cfg := f.config(policyJSONEncode("logs", "s3:read") + attachments(saSubject))
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.Providers(),
		Steps: []resource.TestStep{
			{Config: cfg},
			{
				// The policy (and with it its attachments) is deleted in the console.
				PreConfig: func() {
					f.mu.Lock()
					f.pols, f.atts = map[string]obj{}, map[string]obj{}
					f.mu.Unlock()
				},
				Config:             cfg,
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
			{Config: cfg, Check: resource.TestCheckResourceAttr("h3_iam_policy.logs", "version", "1")},
		},
	})
}

func TestIAMPolicy_Validation(t *testing.T) {
	t.Parallel()
	f := newPolicyFake(t)
	many := make([]string, 21)
	for i := range many {
		many[i] = `{effect = "allow", actions = ["vm:read"], resources = ["*"]}`
	}
	policy := func(doc string) string {
		return fmt.Sprintf("resource \"h3_iam_policy\" \"p\" {\n  workspace_id = %q\n  name = \"p\"\n  policy = %s\n}\n", workspace, doc)
	}
	att := func(subject, scope, scopeID string) string {
		s := fmt.Sprintf("resource \"h3_iam_policy_attachment\" \"a\" {\n  workspace_id = %q\n  policy_id = \"pol-1\"\n"+
			"  subject_type = %q\n  subject_id = \"x\"\n  scope_type = %q\n", workspace, subject, scope)
		if scopeID != "" {
			s += fmt.Sprintf("  scope_id = %q\n", scopeID)
		}
		return s + "}\n"
	}
	for _, tc := range []struct{ name, body, err string }{
		{"not json", policy(`"{not json"`), `нужен JSON-объект`},
		{"array", policy(`jsonencode([1])`), `нужен JSON-объект`},
		{"no statements", policy(`jsonencode({version = "2026-12-06"})`), `нет поля statements`},
		{"empty statements", policy(`jsonencode({statements = []})`), `хотя бы один`},
		{"statements not list", policy(`jsonencode({statements = "x"})`), `нужен массив`},
		{"too many", policy(`jsonencode({statements = [` + strings.Join(many, ",") + `]})`), `не больше 20`},
		{"too big", policy(`jsonencode({statements = [{sid = "` + strings.Repeat("a", 11000) + `"}]})`), `допустимо не больше 10240`},
		{"bad name", `resource "h3_iam_policy" "p" {
  workspace_id = "` + workspace + `"
  name = "-bad"
  policy = jsonencode({statements = [{effect = "allow"}]})
}`, `Недопустимое имя`},
		{"bad workspace", `resource "h3_iam_policy" "p" {
  workspace_id = "ws-1"
  name = "p"
  policy = jsonencode({statements = [{effect = "allow"}]})
}`, `UUID`},
		{"long description", `resource "h3_iam_policy" "p" {
  workspace_id = "` + workspace + `"
  name = "p"
  description = "` + strings.Repeat("я", 257) + `"
  policy = jsonencode({statements = [{effect = "allow"}]})
}`, `256`},
		{"subject type", att("robot", "workspace", ""), `Недопустимый тип субъекта`},
		{"scope type", att("user", "folder", ""), `Недопустимая область`},
		{"other workspace", att("user", "workspace", project), `Другой workspace`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: acctest.Providers(),
				Steps: []resource.TestStep{{
					Config: f.config(tc.body), PlanOnly: true, ExpectError: regexp.MustCompile(tc.err),
				}},
			})
		})
	}
}

// The platform validator's errors stop the apply with the JSON path.
func TestIAMPolicy_ServerValidator(t *testing.T) {
	t.Parallel()
	f := newPolicyFake(t)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.Providers(),
		Steps: []resource.TestStep{
			{
				Config: f.config(fmt.Sprintf(`
resource "h3_iam_policy" "p" {
  workspace_id = %q
  name         = "p"
  policy       = jsonencode({statements = [{effect = "maybe", actions = ["*"], resources = ["*"]}]})
}`, workspace)),
				ExpectError: regexp.MustCompile(`(?s)statements\[0\]\.effect: effect must be allow or deny \(INVALID_EFFECT\)`),
			},
			{
				// A warning does not stop the apply.
				Config: f.config(fmt.Sprintf(`
resource "h3_iam_policy" "p" {
  workspace_id = %q
  name         = "p"
  policy       = jsonencode({statements = [{effect = "allow", actions = ["*"], resources = ["*"]}]})
}`, workspace)),
				Check: resource.TestCheckResourceAttr("h3_iam_policy.p", "version", "1"),
			},
		},
	})
}

// scope_type = "project" without scope_id needs the provider project.
func TestIAMPolicyAttachment_ProjectScopeNeedsProject(t *testing.T) {
	t.Parallel()
	f := newPolicyFake(t)
	cfg := fmt.Sprintf(`
provider "h3" {
  api_endpoint = %q
  key_id       = %q
  secret_key   = %q
  max_retries  = 0
}

resource "h3_iam_policy_attachment" "a" {
  workspace_id = %q
  policy_id    = "pol-1"
  subject_type = "group"
  subject_id   = "grp-1"
  scope_type   = "project"
}
`, f.srv.URL, acctest.KeyID, acctest.SecretKey, workspace)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.Providers(),
		Steps: []resource.TestStep{{
			Config:      cfg,
			PlanOnly:    true,
			ExpectError: regexp.MustCompile(`Не задан проект`),
		}},
	})
}

func TestIAMPolicy_ImportBadID(t *testing.T) {
	t.Parallel()
	f := newPolicyFake(t)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.Providers(),
		Steps: []resource.TestStep{
			{
				Config:        f.config(policyJSONEncode("logs", "s3:read")),
				ResourceName:  "h3_iam_policy.logs",
				ImportState:   true,
				ImportStateId: "only-one-part",
				ExpectError:   regexp.MustCompile(`<workspace_id>/<policy_id>`),
			},
			{
				Config: f.config(policyJSONEncode("logs", "s3:read") + `
resource "h3_iam_policy_attachment" "a" {
  workspace_id = "` + workspace + `"
  policy_id    = "pol-1"
  subject_type = "user"
  subject_id   = "u"
  scope_type   = "workspace"
}`),
				ResourceName:  "h3_iam_policy_attachment.a",
				ImportState:   true,
				ImportStateId: "a/b",
				ExpectError:   regexp.MustCompile(`<attachment_id>`),
			},
		},
	})
}
