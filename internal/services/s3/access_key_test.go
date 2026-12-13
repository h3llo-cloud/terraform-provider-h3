package s3_test

import (
	"fmt"
	"regexp"
	"testing"

	"h3terraform/internal/acctest"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

const addr = "h3_s3_access_key.ci"

func keyConfig(f *fake, attrs string) string {
	return f.config(fmt.Sprintf(`
resource "h3_s3_access_key" "ci" {
%s
}
`, attrs))
}

func noLiveKeys(f *fake) resource.TestCheckFunc {
	return func(*terraform.State) error {
		if n := f.live(); n != 0 {
			return fmt.Errorf("%d live S3 access keys left", n)
		}
		return nil
	}
}

// keyID remembers the key_id of the resource for later steps.
func keyID(dst *string) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		rs, ok := s.RootModule().Resources[addr]
		if !ok {
			return fmt.Errorf("%s not in state", addr)
		}
		*dst = rs.Primary.ID
		return nil
	}
}

func sameKey(id *string) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		if got := s.RootModule().Resources[addr].Primary.ID; got != *id {
			return fmt.Errorf("key_id %s, want %s (updated in place)", got, *id)
		}
		return nil
	}
}

const writer = `
  name               = "ci-uploads"
  access             = "write_only"
  scope = {
    type    = "buckets"
    buckets = ["builds", "artifacts"]
  }
  ignore_public_acls = true
`

func TestS3AccessKey_Lifecycle(t *testing.T) {
	t.Parallel()
	f := newFake(t)
	var id string
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.Providers(),
		CheckDestroy:             func(s *terraform.State) error { return noLiveKeys(f)(s) },
		Steps: []resource.TestStep{
			{
				Config: keyConfig(f, writer),
				Check: resource.ComposeAggregateTestCheckFunc(
					keyID(&id),
					resource.TestCheckResourceAttrPair(addr, "id", addr, "key_id"),
					resource.TestCheckResourceAttr(addr, "project_id", project),
					resource.TestCheckResourceAttr(addr, "access", "write_only"),
					resource.TestCheckResourceAttr(addr, "permissions.#", "1"),
					resource.TestCheckResourceAttr(addr, "permissions.0", "write"),
					resource.TestCheckResourceAttr(addr, "scope.type", "buckets"),
					resource.TestCheckResourceAttr(addr, "scope.buckets.#", "2"),
					resource.TestCheckTypeSetElemAttr(addr, "scope.buckets.*", "artifacts"),
					resource.TestCheckNoResourceAttr(addr, "scope.prefix"),
					resource.TestCheckNoResourceAttr(addr, "expires_at"),
					resource.TestCheckResourceAttr(addr, "ignore_public_acls", "true"),
					resource.TestCheckResourceAttr(addr, "enabled", "true"),
					resource.TestCheckResourceAttr(addr, "status", "active"),
					resource.TestCheckResourceAttr(addr, "description", ""),
					resource.TestCheckResourceAttr(addr, "access_key_id", "AK1"),
					resource.TestCheckResourceAttr(addr, "secret_access_key", "SECRET1"),
					resource.TestCheckResourceAttr(addr, "endpoint_url", "https://storage.h3llo.cloud"),
					resource.TestCheckResourceAttrSet(addr, "created_at"),
				),
			},
			{Config: keyConfig(f, writer), PlanOnly: true},
			{
				// Name, access, scope and expiry change in place: the same key and secret.
				Config: keyConfig(f, `
  name        = "logs-reader"
  description = "чтение логов"
  access      = "read_only"
  scope = {
    type    = "prefix"
    buckets = ["logs"]
    prefix  = "app/"
  }
  expires_at         = "2027-03-01T03:00:00+03:00"
  ignore_public_acls = true
`),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate),
				}},
				Check: resource.ComposeAggregateTestCheckFunc(
					sameKey(&id),
					resource.TestCheckResourceAttr(addr, "name", "logs-reader"),
					resource.TestCheckResourceAttr(addr, "access", "read_only"),
					resource.TestCheckResourceAttr(addr, "permissions.#", "2"),
					resource.TestCheckResourceAttr(addr, "scope.prefix", "app/"),
					resource.TestCheckResourceAttr(addr, "expires_at", "2027-03-01T03:00:00+03:00"),
					resource.TestCheckResourceAttr(addr, "secret_access_key", "SECRET1"),
					func(*terraform.State) error {
						k := f.get(id)
						if k.ExpiresAt == nil || *k.ExpiresAt != "2027-03-01T00:00:00Z" || k.Scope["type"] != "prefix" {
							return fmt.Errorf("fake key %+v", k)
						}
						return nil
					},
				),
			},
			{
				// The API spells the expiry in UTC: no diff.
				Config: keyConfig(f, `
  name        = "logs-reader"
  description = "чтение логов"
  access      = "read_only"
  scope = {
    type    = "prefix"
    buckets = ["logs"]
    prefix  = "app/"
  }
  expires_at         = "2027-03-01T03:00:00+03:00"
  ignore_public_acls = true
`),
				PlanOnly: true,
			},
			{
				// All buckets, no expiry, disabled.
				Config: keyConfig(f, `
  name               = "logs-reader"
  access             = "full"
  scope              = { type = "all" }
  enabled            = false
  ignore_public_acls = true
`),
				Check: resource.ComposeAggregateTestCheckFunc(
					sameKey(&id),
					resource.TestCheckResourceAttr(addr, "status", "disabled"),
					resource.TestCheckResourceAttr(addr, "enabled", "false"),
					resource.TestCheckNoResourceAttr(addr, "expires_at"),
					resource.TestCheckNoResourceAttr(addr, "scope.buckets"),
					func(*terraform.State) error {
						if k := f.get(id); k.Status != "disabled" || k.ExpiresAt != nil || k.Scope["type"] != "all" || k.Description != "" {
							return fmt.Errorf("fake key %+v", k)
						}
						return nil
					},
				),
			},
			{
				Config: keyConfig(f, `
  name               = "logs-reader"
  access             = "full"
  scope              = { type = "all" }
  ignore_public_acls = true
`),
				Check: resource.TestCheckResourceAttr(addr, "status", "active"),
			},
			{
				ResourceName: addr, ImportState: true, ImportStateVerify: true,
				ImportStateIdFunc:       func(*terraform.State) (string, error) { return project + "/" + id, nil },
				ImportStateVerifyIgnore: []string{"secret_access_key", "endpoint_url"},
			},
		},
	})
	if f.count("DELETE ") != 1 {
		t.Fatalf("want one revoke, got %d", f.count("DELETE "))
	}
}

func TestS3AccessKey_ReplaceAndOutOfBand(t *testing.T) {
	t.Parallel()
	f := newFake(t)
	var first, second string
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.Providers(),
		CheckDestroy:             func(s *terraform.State) error { return noLiveKeys(f)(s) },
		Steps: []resource.TestStep{
			{Config: keyConfig(f, writer), Check: keyID(&first)},
			{
				// ignore_public_acls is set at create: a change makes a new key (new secret), the old one is revoked.
				Config: keyConfig(f, `
  name   = "ci-uploads"
  access = "write_only"
  scope = {
    type    = "buckets"
    buckets = ["builds", "artifacts"]
  }
`),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(addr, plancheck.ResourceActionDestroyBeforeCreate),
				}},
				Check: resource.ComposeAggregateTestCheckFunc(
					keyID(&second),
					resource.TestCheckResourceAttr(addr, "secret_access_key", "SECRET2"),
					func(*terraform.State) error {
						if first == second || f.get(first).Status != "revoked" {
							return fmt.Errorf("first %s (%s), second %s", first, f.get(first).Status, second)
						}
						return nil
					},
				),
			},
			{
				// Revoked outside Terraform: planned again.
				PreConfig: func() { f.set(second, func(k *fakeKey) { k.Status = "revoked" }) },
				Config: keyConfig(f, `
  name   = "ci-uploads"
  access = "write_only"
  scope = {
    type    = "buckets"
    buckets = ["builds", "artifacts"]
  }
`),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(addr, plancheck.ResourceActionCreate),
				}},
				Check: resource.TestCheckResourceAttr(addr, "secret_access_key", "SECRET3"),
			},
			{
				// Expired: the API refuses changes, so a change replaces the key.
				PreConfig: func() {
					f.mu.Lock()
					defer f.mu.Unlock()
					for _, k := range f.keys {
						if k.Status == "active" {
							k.Status = "expired"
						}
					}
				},
				Config: keyConfig(f, `
  name   = "ci-uploads"
  access = "read_write"
  scope = {
    type    = "buckets"
    buckets = ["builds", "artifacts"]
  }
`),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(addr, plancheck.ResourceActionDestroyBeforeCreate),
				}},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "status", "active"),
					resource.TestCheckResourceAttr(addr, "secret_access_key", "SECRET4"),
				),
			},
		},
	})
}

func TestS3AccessKey_Validation(t *testing.T) {
	t.Parallel()
	f := newFake(t)
	cases := map[string]string{
		`name = "Bad_Name"
  access = "full"
  scope = { type = "all" }`: `Недопустимое имя`,
		`name = "x"
  access = "admin"
  scope = { type = "all" }`: `Недопустимый уровень`,
		`name = "x"
  access = "full"
  scope = { type = "prefix", buckets = ["a", "b"], prefix = "p/" }`: `ровно один бакет`,
		`name = "x"
  access = "full"
  scope = { type = "prefix", buckets = ["a"] }`: `Нужен prefix`,
		`name = "x"
  access = "full"
  scope = { type = "all", buckets = ["a"] }`: `Лишние поля`,
		`name = "x"
  access = "full"
  scope = { type = "buckets", buckets = [] }`: `от 1 до 20`,
		`name = "x"
  access = "full"
  scope = { type = "everything" }`: `Недопустимый тип`,
		`name = "x"
  access = "full"
  scope = { type = "all" }
  expires_at = "2027-03-01"`: `RFC 3339`,
	}
	var steps []resource.TestStep
	for cfg, want := range cases {
		steps = append(steps, resource.TestStep{Config: keyConfig(f, cfg), PlanOnly: true, ExpectError: regexp.MustCompile(want)})
	}
	// A bucket name known only at apply (timestamp() is unknown in the plan) passes validation.
	steps = append(steps, resource.TestStep{Config: keyConfig(f, `name = "x"
  access = "full"
  scope = { type = "buckets", buckets = [timestamp() == "" ? "a" : "logs"] }`), PlanOnly: true, ExpectNonEmptyPlan: true})
	resource.UnitTest(t, resource.TestCase{ProtoV6ProviderFactories: acctest.Providers(), Steps: steps})
	if n := f.count(""); n != 0 {
		t.Fatalf("validation must not call the API, got %d calls", n)
	}
}

func TestS3AccessKey_Errors(t *testing.T) {
	t.Parallel()
	f := newFake(t)
	f.denied = true
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.Providers(),
		Steps: []resource.TestStep{
			{Config: keyConfig(f, writer), ExpectError: regexp.MustCompile(`(?s)SCOPE_DENIED.*s3-keys:write`)},
		},
	})

	g := newFake(t)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.Providers(),
		CheckDestroy:             func(s *terraform.State) error { return noLiveKeys(g)(s) },
		Steps: []resource.TestStep{
			{Config: keyConfig(g, writer)},
			{
				// A second key with the same name: 409 ALREADY_EXISTS with a hint.
				Config: keyConfig(g, writer) + `
resource "h3_s3_access_key" "dup" {
  name   = "ci-uploads"
  access = "full"
  scope  = { type = "all" }
}
`,
				ExpectError: regexp.MustCompile(`(?s)ALREADY_EXISTS.*terraform import`),
			},
		},
	})
}

func TestS3AccessKey_LostCreateAnswer(t *testing.T) {
	t.Parallel()
	f := newFake(t)
	f.lose502 = true
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.Providers(),
		CheckDestroy:             func(s *terraform.State) error { return noLiveKeys(f)(s) },
		Steps: []resource.TestStep{
			{
				// The first create made the key but its answer was lost (502); the retry with the same
				// Idempotency-Key gets 409 with key_id: that key is revoked and the apply fails.
				Config:      f.configRetries(1, `resource "h3_s3_access_key" "ci" {`+writer+`}`),
				ExpectError: regexp.MustCompile(`(?s)ключ отозван.*Повторите apply`),
				Check:       noLiveKeys(f),
			},
			{
				Config: f.configRetries(1, `resource "h3_s3_access_key" "ci" {`+writer+`}`),
				Check:  resource.TestCheckResourceAttr(addr, "secret_access_key", "SECRET2"),
			},
		},
	})
	if f.count("POST ") != 3 {
		t.Fatalf("want 3 creates (lost, retry, new apply), got %d", f.count("POST "))
	}
}
