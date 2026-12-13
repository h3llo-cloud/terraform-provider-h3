package acctest_test

import (
	"fmt"
	"regexp"
	"testing"

	"h3terraform/internal/acctest"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

func albConfig(f *acctest.Fake, extra string) string {
	return f.Config(fmt.Sprintf(`
resource "h3_alb" "web" {
  project_id    = %[1]q
  name          = "web"
  source_ranges = ["203.0.113.7", "198.51.100.0/24"]

  listener {
    protocol     = "http"
    port         = 80
    default_pool = "app"
    rule {
      path_prefix = "/api"
      pool        = "app"
    }
  }

  pool {
    name = "app"
    member {
      ip   = "10.0.0.11"
      port = 8080
    }
    health_check {
      type = "http"
    }
  }
%[2]s
}
`, acctest.Project, extra))
}

const albProtection = `
  waf {
    mode = "blocking"
    exclusion {
      rule_ids    = [942190, 942100]
      path_prefix = "/api/search"
    }
  }
  access_rule {
    name         = "office"
    action       = "allow"
    source_cidrs = ["203.0.113.8"]
  }
  access_rule {
    name        = "admin"
    action      = "deny"
    countries   = ["US"]
    path_prefix = "/admin"
  }
  rate_limit {
    name           = "login"
    requests       = 5
    period_seconds = 10
    by             = "ip_path"
    path_prefix    = "/login"
  }
`

func TestALB_CreateProtectionUpdateRemove(t *testing.T) {
	t.Parallel()
	f := acctest.NewFake(t)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.Providers(),
		CheckDestroy: func(*terraform.State) error {
			if n := f.Count("albs"); n != 0 {
				return fmt.Errorf("%d ALBs left", n)
			}
			return nil
		},
		Steps: []resource.TestStep{
			{
				Config: albConfig(f, ""),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("h3_alb.web", "status", "RUNNING"),
					resource.TestCheckResourceAttr("h3_alb.web", "size", "S"),
					resource.TestCheckResourceAttr("h3_alb.web", "endpoint", "203.0.113.20"),
					resource.TestCheckResourceAttr("h3_alb.web", "source_ranges.0", "203.0.113.7"),
					resource.TestCheckResourceAttr("h3_alb.web", "pool.0.algorithm", "round_robin"),
					resource.TestCheckResourceAttr("h3_alb.web", "pool.0.member.0.weight", "100"),
					resource.TestCheckResourceAttr("h3_alb.web", "pool.0.health_check.0.path", "/"),
					resource.TestCheckResourceAttr("h3_alb.web", "pool.0.health_check.0.expected_status", "200-399"),
					resource.TestCheckResourceAttr("h3_alb.web", "waf.#", "0"),
				),
			},
			{Config: albConfig(f, ""), PlanOnly: true},
			{
				// protection added in place: same id
				Config: albConfig(f, albProtection),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("h3_alb.web", "waf.0.mode", "blocking"),
					resource.TestCheckResourceAttr("h3_alb.web", "waf.0.paranoia", "1"),
					resource.TestCheckResourceAttr("h3_alb.web", "waf.0.inbound_threshold", "5"),
					resource.TestCheckResourceAttr("h3_alb.web", "waf.0.fail_close", "false"),
					resource.TestCheckResourceAttr("h3_alb.web", "waf.0.exclusion.0.rule_ids.0", "942190"),
					resource.TestCheckResourceAttr("h3_alb.web", "access_rule.0.source_cidrs.0", "203.0.113.8"),
					resource.TestCheckResourceAttr("h3_alb.web", "access_rule.1.countries.0", "US"),
					resource.TestCheckResourceAttr("h3_alb.web", "rate_limit.0.by", "ip_path"),
					func(*terraform.State) error {
						id := f.Only("albs")
						o := f.Get("albs", id)
						w, _ := o["waf"].(map[string]any)
						if w == nil || w["mode"] != "blocking" {
							return fmt.Errorf("API waf = %v", o["waf"])
						}
						return nil
					},
				),
			},
			{Config: albConfig(f, albProtection), PlanOnly: true},
			{
				// protection removed: waf off, rules and limits cleared
				Config: albConfig(f, ""),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("h3_alb.web", "waf.#", "0"),
					resource.TestCheckResourceAttr("h3_alb.web", "access_rule.#", "0"),
					resource.TestCheckResourceAttr("h3_alb.web", "rate_limit.#", "0"),
					func(*terraform.State) error {
						put := f.Get("alb-put", f.Only("albs"))
						w, _ := put["waf"].(map[string]any)
						if w == nil || w["mode"] != "off" {
							return fmt.Errorf("PUT waf = %v, want {mode: off}", put["waf"])
						}
						if l, ok := put["accessRules"].([]any); !ok || len(l) != 0 {
							return fmt.Errorf("PUT accessRules = %v, want []", put["accessRules"])
						}
						if o := f.Get("albs", f.Only("albs")); o["waf"] != nil || o["accessRules"] != nil {
							return fmt.Errorf("protection left in the API: %v %v", o["waf"], o["accessRules"])
						}
						return nil
					},
				),
			},
			{Config: albConfig(f, ""), PlanOnly: true},
			{
				ResourceName:            "h3_alb.web",
				ImportState:             true,
				ImportStateVerify:       true,
				ImportStateIdFunc:       func(*terraform.State) (string, error) { return acctest.Project + "/" + f.Only("albs"), nil },
				ImportStateVerifyIgnore: []string{"source_ranges"},
			},
		},
	})
}

func TestALB_PlainLBSendsNoProtectionFields(t *testing.T) {
	t.Parallel()
	f := acctest.NewFake(t)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.Providers(),
		Steps: []resource.TestStep{
			{Config: albConfig(f, "")},
			{
				Config: albConfig(f, "") + "\n",
				Check: func(*terraform.State) error {
					o := f.Get("albs", f.Only("albs"))
					for _, k := range []string{"waf", "accessRules", "rateLimits"} {
						if o[k] != nil {
							return fmt.Errorf("%s sent for a plain ALB: %v", k, o[k])
						}
					}
					return nil
				},
			},
		},
	})
}

func TestALB_Validation(t *testing.T) {
	t.Parallel()
	f := acctest.NewFake(t)
	cases := map[string]string{
		`size = "dev"
  waf {
    mode = "blocking"
  }`: "WAF needs size S or larger",
		`waf {
    paranoia = 4
  }`: "paranoia",
		`waf {
    exclusion {
      rule_ids = [100]
    }
  }`: "Not an OWASP CRS rule",
		`access_rule {
    name   = "x"
    action = "deny"
  }`: "Empty access rule",
		`access_rule {
    name      = "x"
    action    = "deny"
    countries = ["ru"]
  }`: "Invalid country",
		`rate_limit {
    name           = "x"
    requests       = 0
    period_seconds = 1
  }`: "Invalid requests",
		`waf {
    mode = "learning"
  }`: "Invalid value",
	}
	for extra, want := range cases {
		resource.UnitTest(t, resource.TestCase{
			ProtoV6ProviderFactories: acctest.Providers(),
			Steps:                    []resource.TestStep{{Config: albConfig(f, extra), PlanOnly: true, ExpectError: regexp.MustCompile(want)}},
		})
	}
}
