package kms_test

import (
	"fmt"
	"regexp"
	"testing"

	"h3terraform/internal/acctest"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

func keyConfig(f *fake, rotation string, protected bool) string {
	rot := ""
	if rotation != "" {
		rot = fmt.Sprintf("  rotation_period     = %q\n", rotation)
	}
	return f.config(fmt.Sprintf(`
resource "h3_kms_key" "orders" {
  name                = "orders.v1"
%s  deletion_protection = %t
}
`, rot, protected))
}

func noKeys(f *fake) resource.TestCheckFunc {
	return func(*terraform.State) error {
		if n := f.count(project); n != 0 {
			return fmt.Errorf("%d KMS keys left", n)
		}
		return nil
	}
}

func TestKMSKey_Lifecycle(t *testing.T) {
	t.Parallel()
	f := newFake(t)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.Providers(),
		CheckDestroy:             func(s *terraform.State) error { return noKeys(f)(s) },
		Steps: []resource.TestStep{
			{
				Config: keyConfig(f, "720h", true),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("h3_kms_key.orders", "id", "orders.v1"),
					resource.TestCheckResourceAttr("h3_kms_key.orders", "project_id", project),
					resource.TestCheckResourceAttr("h3_kms_key.orders", "algorithm", "aes256-gcm"),
					resource.TestCheckResourceAttr("h3_kms_key.orders", "rotation_period", "720h"),
					resource.TestCheckResourceAttr("h3_kms_key.orders", "deletion_protection", "true"),
					resource.TestCheckResourceAttr("h3_kms_key.orders", "primary_version", "1"),
					resource.TestCheckResourceAttr("h3_kms_key.orders", "min_decryption_version", "1"),
					resource.TestCheckResourceAttr("h3_kms_key.orders", "versions.#", "1"),
					resource.TestCheckResourceAttr("h3_kms_key.orders", "versions.0.version", "1"),
					resource.TestCheckResourceAttrSet("h3_kms_key.orders", "versions.0.created_at"),
				),
			},
			// The API spells the period 720h0m0s: no diff.
			{Config: keyConfig(f, "720h", true), PlanOnly: true},
			{
				// Automatic rotation on the platform: new version in state, no change planned.
				PreConfig: func() { f.rotate(project, "orders.v1") },
				Config:    keyConfig(f, "720h", true),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction("h3_kms_key.orders", plancheck.ResourceActionNoop),
				}},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("h3_kms_key.orders", "primary_version", "2"),
					resource.TestCheckResourceAttr("h3_kms_key.orders", "versions.#", "2"),
				),
			},
			{
				// The period changes in place.
				Config: keyConfig(f, "1440h", true),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction("h3_kms_key.orders", plancheck.ResourceActionUpdate),
				}},
				Check: func(*terraform.State) error {
					if k := f.key(project, "orders.v1"); k.Rotation.Hours() != 1440 {
						return fmt.Errorf("rotation %v, want 1440h", k.Rotation)
					}
					return nil
				},
			},
			{ResourceName: "h3_kms_key.orders", ImportState: true, ImportStateVerify: true,
				ImportStateId: project + "/orders.v1"},
			{
				// Removing the period turns automatic rotation off ("0").
				Config: keyConfig(f, "", true),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckNoResourceAttr("h3_kms_key.orders", "rotation_period"),
					func(*terraform.State) error {
						if k := f.key(project, "orders.v1"); k.Rotation != 0 {
							return fmt.Errorf("rotation %v, want off", k.Rotation)
						}
						return nil
					},
				),
			},
			{
				Config: keyConfig(f, "", false),
				Check:  resource.TestCheckResourceAttr("h3_kms_key.orders", "deletion_protection", "false"),
			},
		},
	})
}

func TestKMSKey_DeletionProtected(t *testing.T) {
	t.Parallel()
	f := newFake(t)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.Providers(),
		CheckDestroy:             func(s *terraform.State) error { return noKeys(f)(s) },
		Steps: []resource.TestStep{
			{Config: keyConfig(f, "", true)},
			{
				// Destroy of a protected key fails with a hint, the key stays.
				Config:      f.config(""),
				ExpectError: regexp.MustCompile(`(?s)KEY_DELETION_PROTECTED.*deletion_protection = false`),
			},
			{
				Config: keyConfig(f, "", false),
				Check: func(*terraform.State) error {
					if f.count(project) != 1 {
						return fmt.Errorf("the protected key must survive the failed destroy")
					}
					return nil
				},
			},
		},
	})
}

func TestKMSKey_AlgorithmReplacesAndPublicKey(t *testing.T) {
	t.Parallel()
	f := newFake(t)
	cfg := func(alg, version string) string {
		return f.config(fmt.Sprintf(`
resource "h3_kms_key" "sign" {
  name                = "release-signing"
  algorithm           = %q
  deletion_protection = false
}

data "h3_kms_public_key" "sign" {
  name    = h3_kms_key.sign.name
  %s
}
`, alg, version))
	}
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.Providers(),
		CheckDestroy:             func(s *terraform.State) error { return noKeys(f)(s) },
		Steps: []resource.TestStep{
			{
				Config: cfg("ecdsa-p256", ""),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("h3_kms_key.sign", "algorithm", "ecdsa-p256"),
					resource.TestCheckResourceAttr("data.h3_kms_public_key.sign", "project_id", project),
					resource.TestCheckResourceAttr("data.h3_kms_public_key.sign", "key_version", "1"),
					resource.TestMatchResourceAttr("data.h3_kms_public_key.sign", "public_key",
						regexp.MustCompile(`^-----BEGIN PUBLIC KEY-----\nrelease-signing-v1`)),
				),
			},
			{
				PreConfig: func() { f.rotate(project, "release-signing") },
				Config:    cfg("ecdsa-p256", "version = 1"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("data.h3_kms_public_key.sign", "key_version", "1"),
					resource.TestCheckResourceAttr("h3_kms_key.sign", "primary_version", "2"),
				),
			},
			{
				Config: cfg("rsa-3072", ""),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction("h3_kms_key.sign", plancheck.ResourceActionDestroyBeforeCreate),
				}},
				Check: resource.TestCheckResourceAttr("h3_kms_key.sign", "algorithm", "rsa-3072"),
			},
		},
	})
}

func TestKMSPublicKey_Symmetric(t *testing.T) {
	t.Parallel()
	f := newFake(t)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.Providers(),
		CheckDestroy:             func(s *terraform.State) error { return noKeys(f)(s) },
		Steps: []resource.TestStep{{
			Config: f.config(`
resource "h3_kms_key" "data" {
  name                = "data"
  deletion_protection = false
}

data "h3_kms_public_key" "data" {
  name = h3_kms_key.data.name
}
`),
			ExpectError: regexp.MustCompile(`публичный ключ есть только у rsa-3072\s+и ecdsa-p256`),
		}},
	})
}

func TestKMSKey_Validation(t *testing.T) {
	t.Parallel()
	f := newFake(t)
	cases := map[string]string{
		`name = "-bad"`: "Недопустимое имя ключа",
		`name = "a..b"`: "Недопустимое имя ключа",
		"name = \"ok\"\n  algorithm = \"aes128-gcm\"":              "Недопустимый тип ключа",
		"name = \"ok\"\n  rotation_period = \"1h\"":                "от 24h до 87600h",
		"name = \"ok\"\n  rotation_period = \"30d\"":               "длительность Go",
		"name = \"ok\"\n  rotation_period = \"100000h\"":           "от 24h до 87600h",
		"name = \"ok\"\n  project_id = \"" + other + "\"\n  x = 1": "Unsupported argument",
	}
	for body, want := range cases {
		resource.UnitTest(t, resource.TestCase{
			ProtoV6ProviderFactories: acctest.Providers(),
			Steps: []resource.TestStep{{
				Config:      f.config("resource \"h3_kms_key\" \"k\" {\n  " + body + "\n}\n"),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(regexp.QuoteMeta(want)),
			}},
		})
	}
	if n := f.methodCalls("POST"); n != 0 {
		t.Fatalf("validation errors must not reach the API, got %d POSTs", n)
	}
}

func TestKMSKey_NotEnabled(t *testing.T) {
	t.Parallel()
	f := newFake(t)
	f.disabled[project] = true
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.Providers(),
		Steps: []resource.TestStep{{
			Config:      f.config(`resource "h3_kms_key" "k" { name = "k" }`),
			ExpectError: regexp.MustCompile(`KMS \(PREVIEW\) ещё не включён`),
		}},
	})
}
