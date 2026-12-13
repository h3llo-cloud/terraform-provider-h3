package acctest_test

import (
	"fmt"
	"net/http"
	"regexp"
	"sync/atomic"
	"testing"

	"h3terraform/internal/acctest"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

const albW1 = `
  waf {
    mode            = "blocking"
    ruleset_version = "4.25"
    managed_group {
      group  = "sqli"
      action = "count"
    }
  }
  list {
    name   = "office"
    type   = "ip"
    values = ["203.0.113.7", "198.51.100.0/24"]
  }
  custom_rule {
    name   = "geo-admin"
    action = "block"
    condition_json = jsonencode({
      and = [
        { field = "path", values = ["/admin"] },
        { field = "country", values = ["ru", "by"] },
        { not = { field = "ip", list = "office" } },
      ]
    })
  }
  custom_rule {
    name           = "teapot"
    action         = "block"
    condition_json = jsonencode({ field = "method", op = "in", values = ["BREW"] })
    response {
      status       = 418
      content_type = "application/json"
      body         = "{\"error\":\"teapot\"}"
    }
  }
  custom_rule {
    name           = "tag-bots"
    action         = "count"
    labels         = ["bot"]
    condition_json = jsonencode({ field = "header", name = "User-Agent", op = "contains", values = ["bot"], ignoreCase = true })
    add_header {
      name  = "X-Bot"
      value = "1"
    }
  }
  rate_limit {
    name           = "api"
    requests       = 100
    period_seconds = 60
    status         = 403
    ban_seconds    = 600
    condition_json = jsonencode({ field = "path", values = ["/api"] })
    key {
      type = "ip"
    }
    key {
      type = "header"
      name = "X-Api-Key"
    }
  }
`

// the same conditions spelled as heredoc JSON: no diff (semantic equality)
const albW1Heredoc = `
  waf {
    mode            = "blocking"
    ruleset_version = "4.25"
    managed_group {
      group  = "sqli"
      action = "count"
    }
  }
  list {
    name   = "office"
    type   = "ip"
    values = ["203.0.113.7", "198.51.100.0/24"]
  }
  custom_rule {
    name   = "geo-admin"
    action = "block"
    condition_json = <<-JSON
      {"and": [
        {"field": "path", "values": ["/admin"]},
        {"field": "country", "values": ["ru", "by"]},
        {"not": {"list": "office", "field": "ip"}}
      ]}
    JSON
  }
  custom_rule {
    name           = "teapot"
    action         = "block"
    condition_json = "{\"values\": [\"BREW\"], \"op\": \"in\", \"field\": \"method\"}"
    response {
      status       = 418
      content_type = "application/json"
      body         = "{\"error\":\"teapot\"}"
    }
  }
  custom_rule {
    name           = "tag-bots"
    action         = "count"
    labels         = ["bot"]
    condition_json = jsonencode({ field = "header", name = "User-Agent", op = "contains", values = ["bot"], ignoreCase = true })
    add_header {
      name  = "X-Bot"
      value = "1"
    }
  }
  rate_limit {
    name           = "api"
    requests       = 100
    period_seconds = 60
    status         = 403
    ban_seconds    = 600
    condition_json = "{ \"field\": \"path\", \"values\": [\"/api\"] }"
    key {
      type = "ip"
    }
    key {
      type = "header"
      name = "X-Api-Key"
    }
  }
`

func TestALB_W1InlineProtection(t *testing.T) {
	t.Parallel()
	f := acctest.NewFake(t)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.Providers(),
		Steps: []resource.TestStep{
			{
				Config: albConfig(f, albW1),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("h3_alb.web", "custom_rule.#", "3"),
					resource.TestCheckResourceAttr("h3_alb.web", "custom_rule.0.response.#", "0"),
					resource.TestCheckResourceAttr("h3_alb.web", "custom_rule.1.response.0.status", "418"),
					resource.TestCheckResourceAttr("h3_alb.web", "custom_rule.2.add_header.0.name", "X-Bot"),
					resource.TestCheckResourceAttr("h3_alb.web", "rate_limit.0.action", "block"),
					resource.TestCheckResourceAttr("h3_alb.web", "rate_limit.0.key.1.name", "X-Api-Key"),
					resource.TestCheckResourceAttr("h3_alb.web", "waf.0.managed_group.0.group", "sqli"),
					resource.TestCheckResourceAttr("h3_alb.web", "list.0.values.0", "203.0.113.7"),
					func(*terraform.State) error {
						o := f.Get("albs", f.Only("albs"))
						rules, _ := o["customRules"].([]any)
						if len(rules) != 3 {
							return fmt.Errorf("API customRules = %v", o["customRules"])
						}
						r0 := rules[0].(map[string]any)
						if r0["response"] == nil {
							return fmt.Errorf("fake must add the default response: %v", r0)
						}
						return nil
					},
				),
			},
			{Config: albConfig(f, albW1), PlanOnly: true},
			{Config: albConfig(f, albW1Heredoc), PlanOnly: true},
			{
				// W1 removed: custom rules and lists cleared with []
				Config: albConfig(f, ""),
				Check: func(*terraform.State) error {
					put := f.Get("alb-put", f.Only("albs"))
					for _, k := range []string{"customRules", "lists", "rateLimits"} {
						if l, ok := put[k].([]any); !ok || len(l) != 0 {
							return fmt.Errorf("PUT %s = %v, want []", k, put[k])
						}
					}
					return nil
				},
			},
			{Config: albConfig(f, ""), PlanOnly: true},
		},
	})
}

func profileConfig(f *acctest.Fake, name, profile, albExtra string) string {
	return albConfig(f, albExtra) + fmt.Sprintf(`
resource "h3_waf_profile" "prod" {
  project_id  = %[1]q
  name        = %[2]q
  description = "общий профиль"
%[3]s
}

data "h3_waf_catalog" "c" {
  project_id = %[1]q
}
`, acctest.Project, name, profile)
}

const profileBody = `
  waf {
    mode = "detection"
  }
  list {
    name   = "bad-asn"
    type   = "asn"
    values = ["AS64500"]
  }
  custom_rule {
    name           = "asn"
    action         = "block"
    condition_json = jsonencode({ field = "asn", list = "bad-asn" })
  }
`

func TestWAFProfile_AttachUpdateImportDetach(t *testing.T) {
	t.Parallel()
	f := acctest.NewFake(t)
	attach := "  waf_profile_id = h3_waf_profile.prod.id\n"
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.Providers(),
		CheckDestroy: func(*terraform.State) error {
			if n := f.Count("waf-profiles"); n != 0 {
				return fmt.Errorf("%d profiles left", n)
			}
			return nil
		},
		Steps: []resource.TestStep{
			{
				Config: profileConfig(f, "prod", profileBody, attach),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrPair("h3_alb.web", "waf_profile_id", "h3_waf_profile.prod", "id"),
					resource.TestCheckResourceAttr("h3_waf_profile.prod", "custom_rule.0.response.#", "0"),
					resource.TestCheckResourceAttr("h3_waf_profile.prod", "waf.0.ruleset_version", "default"),
					resource.TestCheckResourceAttr("h3_waf_profile.prod", "description", "общий профиль"),
					resource.TestCheckResourceAttr("data.h3_waf_catalog.c", "default_version", "4.25"),
					resource.TestCheckResourceAttr("data.h3_waf_catalog.c", "groups.0.id", "sqli"),
					resource.TestCheckResourceAttr("data.h3_waf_catalog.c", "actions.#", "3"),
				),
			},
			{
				// refresh: used_by now lists the ALB
				Config: profileConfig(f, "prod", profileBody, attach),
				Check: func(s *terraform.State) error {
					rs := s.RootModule().Resources["h3_waf_profile.prod"]
					if rs.Primary.Attributes["used_by.0"] != f.Only("albs") {
						return fmt.Errorf("used_by = %v", rs.Primary.Attributes)
					}
					return nil
				},
			},
			{Config: profileConfig(f, "prod", profileBody, attach), PlanOnly: true},
			{
				// in-place change; the profile answers 202 (some ALB not re-rendered): a warning, not an error
				Config: profileConfig(f, "partial", profileBody+`
  rate_limit {
    name           = "all"
    requests       = 1000
    period_seconds = 60
    action         = "count"
  }
`, attach),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("h3_waf_profile.prod", "name", "partial"),
					resource.TestCheckResourceAttr("h3_waf_profile.prod", "rate_limit.0.action", "count"),
				),
			},
			{
				ResourceName:            "h3_waf_profile.prod",
				ImportState:             true,
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"used_by", "custom_rule.0.condition_json"},
			},
			{
				ResourceName:            "h3_waf_profile.prod",
				ImportState:             true,
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"used_by", "custom_rule.0.condition_json"},
				ImportStateIdFunc: func(s *terraform.State) (string, error) {
					return acctest.Project + "/" + s.RootModule().Resources["h3_waf_profile.prod"].Primary.ID, nil
				},
			},
			{
				// detached: "" is sent
				Config: profileConfig(f, "prod", profileBody, ""),
				Check: func(*terraform.State) error {
					put := f.Get("alb-put", f.Only("albs"))
					if put["wafProfileId"] != "" {
						return fmt.Errorf("PUT wafProfileId = %v, want \"\"", put["wafProfileId"])
					}
					if o := f.Get("albs", f.Only("albs")); o["wafProfileId"] != nil {
						return fmt.Errorf("profile still attached: %v", o["wafProfileId"])
					}
					return nil
				},
			},
		},
	})
}

func TestWAFProfile_DeleteUsedIsRefused(t *testing.T) {
	t.Parallel()
	f := acctest.NewFake(t)
	var used atomic.Bool
	used.Store(true)
	f.Hook("DELETE /api/loadbalancers/v1/waf-profiles/", func(w http.ResponseWriter, _ *acctest.Req) bool {
		if !used.Load() {
			return false
		}
		acctest.WriteJSON(w, 409, acctest.Obj{"error": "the WAF profile is used by 1 load balancer(s): lb-outside"})
		return true
	})
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.Providers(),
		Steps: []resource.TestStep{
			{Config: profileConfig(f, "prod", profileBody, "")},
			{
				// an ALB outside this configuration uses the profile: 409, the profile stays in state
				Config:      albConfig(f, ""),
				ExpectError: regexp.MustCompile(`Профиль подключён к ALB`),
			},
			{
				PreConfig: func() { used.Store(false) },
				Config:    albConfig(f, ""),
				Check: func(*terraform.State) error {
					if n := f.Count("waf-profiles"); n != 0 {
						return fmt.Errorf("%d profiles left", n)
					}
					return nil
				},
			},
		},
	})
}

func TestALB_W1Validation(t *testing.T) {
	t.Parallel()
	f := acctest.NewFake(t)
	cases := map[string]string{
		`waf_profile_id = "8d6f7d61-0d3a-4a8e-9a49-3d5b8f6a1c20"
  waf {
    mode = "detection"
  }`: "Conflicting protection",
		`custom_rule {
    name           = "x"
    action         = "block"
    condition_json = jsonencode({ field = "ip" , and = [] , or = [{ field = "path" }] })
  }`: "exactly one",
		`custom_rule {
    name           = "x"
    action         = "count"
    condition_json = jsonencode({ field = "ip", list = "nope" })
  }`: "no list named",
		`custom_rule {
    name           = "x"
    action         = "allow"
    condition_json = jsonencode({ field = "ip", values = ["1.2.3.4"] })
    response {
      status = 403
    }
  }`: "response is only for block",
		`rate_limit {
    name           = "x"
    requests       = 1
    period_seconds = 1
    key {
      type = "header"
    }
  }`: "Missing key name",
		`list {
    name   = "x"
    type   = "mac"
    values = ["a"]
  }`: "Invalid value",
	}
	for extra, want := range cases {
		resource.UnitTest(t, resource.TestCase{
			ProtoV6ProviderFactories: acctest.Providers(),
			Steps:                    []resource.TestStep{{Config: albConfig(f, extra), PlanOnly: true, ExpectError: regexp.MustCompile(want)}},
		})
	}
}
