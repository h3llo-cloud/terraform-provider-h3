package iam_test

import (
	"fmt"
	"os"
	"testing"

	"h3terraform/internal/acctest"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
)

// TestAccIAMPolicy_Live runs against a real contour. It needs TF_ACC=1 (checked by resource.Test),
// H3_API_ENDPOINT / H3_KEY_ID / H3_SECRET_KEY / H3_PROJECT_ID of a key with iam:read, iam:write and
// iam:delete, and H3_ACC_IAM_WORKSPACE_ID: a business workspace with JSON policies enabled that
// contains the key's project. It creates one policy, attaches it to the calling user on the project
// (H3_ACC_IAM_USER_ID) and destroys both.
func TestAccIAMPolicy_Live(t *testing.T) {
	ws, uid := os.Getenv("H3_ACC_IAM_WORKSPACE_ID"), os.Getenv("H3_ACC_IAM_USER_ID")
	if ws == "" || uid == "" {
		t.Skip("H3_ACC_IAM_WORKSPACE_ID and H3_ACC_IAM_USER_ID are not set")
	}
	cfg := fmt.Sprintf(`
provider "h3" {}

resource "h3_iam_policy" "acc" {
  workspace_id = %[1]q
  name         = "tf-acc-read-only"
  description  = "terraform acceptance test, safe to delete"
  policy = jsonencode({
    version    = "2026-12-06"
    statements = [{ sid = "Deny", effect = "deny", actions = ["db:delete"], resources = ["*"] }]
  })
}

resource "h3_iam_policy_attachment" "acc" {
  workspace_id = %[1]q
  policy_id    = h3_iam_policy.acc.id
  subject_type = "user"
  subject_id   = %[2]q
  scope_type   = "project"
}
`, ws, uid)
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.Providers(),
		Steps: []resource.TestStep{
			{
				Config: cfg,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrSet("h3_iam_policy.acc", "id"),
					resource.TestCheckResourceAttrSet("h3_iam_policy.acc", "version"),
					resource.TestCheckResourceAttrPair("h3_iam_policy_attachment.acc", "policy_id", "h3_iam_policy.acc", "id"),
				),
			},
			{Config: cfg, PlanOnly: true},
		},
	})
}
