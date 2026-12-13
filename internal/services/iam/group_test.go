package iam_test

import (
	"fmt"
	"regexp"
	"testing"

	"h3terraform/internal/acctest"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

func groupConfig(desc, role string) string {
	return fmt.Sprintf(`
resource "h3_iam_group" "dev" {
  workspace_id = %[1]q
  name         = "developers"
  description  = %[2]q
}

resource "h3_iam_group_member" "me" {
  workspace_id = %[1]q
  group_id     = h3_iam_group.dev.id
  user_id      = %[3]q
}

resource "h3_iam_group_member" "other" {
  workspace_id = %[1]q
  group_id     = h3_iam_group.dev.id
  user_id      = %[4]q
}

resource "h3_iam_access_binding" "dev_view" {
  workspace_id  = %[1]q
  role          = %[5]q
  subject_type  = "group"
  subject_id    = h3_iam_group.dev.id
  resource_type = "project"
}

resource "h3_iam_access_binding" "audit" {
  workspace_id  = %[1]q
  role          = "AUDITOR"
  subject_type  = "user"
  subject_id    = %[4]q
  resource_type = "workspace"
}

resource "h3_iam_access_binding" "sa" {
  workspace_id  = %[1]q
  role          = "PROJ-MEMB"
  subject_type  = "service_account"
  subject_id    = %[6]q
  resource_type = "project"
  resource_id   = %[7]q
}
`, workspace, desc, user, member2, role, saPrinc, project)
}

func TestIAMGroup_LifecycleImport(t *testing.T) {
	t.Parallel()
	f := newGroupFake(t)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.Providers(),
		CheckDestroy: func(*terraform.State) error {
			if g, m, b := f.counts(); g+m+b != 0 {
				return fmt.Errorf("left: %d groups, %d members, %d bindings", g, m, b)
			}
			return nil
		},
		Steps: []resource.TestStep{
			{
				Config: f.config(groupConfig("dev", "PROJ-VIEWER")),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("h3_iam_group.dev", "name", "developers"),
					resource.TestCheckResourceAttr("h3_iam_group.dev", "created_by", user),
					resource.TestCheckResourceAttrPair("h3_iam_group_member.me", "group_id", "h3_iam_group.dev", "id"),
					resource.TestMatchResourceAttr("h3_iam_group_member.me", "id", regexp.MustCompile(`/`+user+`$`)),
					resource.TestCheckResourceAttr("h3_iam_group_member.me", "added_by", user),
					resource.TestCheckResourceAttr("h3_iam_access_binding.dev_view", "resource_id", project),
					resource.TestCheckResourceAttr("h3_iam_access_binding.dev_view", "role", "PROJ-VIEWER"),
					resource.TestCheckResourceAttr("h3_iam_access_binding.audit", "resource_id", workspace),
					resource.TestCheckResourceAttr("h3_iam_access_binding.sa", "subject_type", "service_account"),
				),
			},
			{Config: f.config(groupConfig("dev", "PROJ-VIEWER")), PlanOnly: true},
			{
				// Description changes in place; members and bindings stay.
				Config: f.config(groupConfig("developers team", "PROJ-VIEWER")),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction("h3_iam_group.dev", plancheck.ResourceActionUpdate),
					plancheck.ExpectResourceAction("h3_iam_group_member.me", plancheck.ResourceActionNoop),
					plancheck.ExpectResourceAction("h3_iam_access_binding.dev_view", plancheck.ResourceActionNoop),
				}},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("h3_iam_group.dev", "description", "developers team"),
					resource.TestCheckResourceAttr("h3_iam_group.dev", "member_count", "2"),
				),
			},
			{
				// Another role replaces the binding.
				Config: f.config(groupConfig("developers team", "PROJ-MEMB")),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction("h3_iam_access_binding.dev_view", plancheck.ResourceActionDestroyBeforeCreate),
				}},
				Check: resource.TestCheckResourceAttr("h3_iam_access_binding.dev_view", "role", "PROJ-MEMB"),
			},
			{
				ResourceName: "h3_iam_group.dev", ImportState: true, ImportStateVerify: true,
				ImportStateIdFunc: func(s *terraform.State) (string, error) {
					return workspace + "/" + s.RootModule().Resources["h3_iam_group.dev"].Primary.ID, nil
				},
			},
			{
				ResourceName: "h3_iam_group_member.other", ImportState: true, ImportStateVerify: true,
				ImportStateIdFunc: func(s *terraform.State) (string, error) {
					return workspace + "/" + s.RootModule().Resources["h3_iam_group.dev"].Primary.ID + "/" + member2, nil
				},
			},
			{
				ResourceName: "h3_iam_access_binding.audit", ImportState: true, ImportStateVerify: true,
				ImportStateIdFunc: func(s *terraform.State) (string, error) {
					return workspace + "/" + s.RootModule().Resources["h3_iam_access_binding.audit"].Primary.ID, nil
				},
			},
		},
	})
}

func TestIAMGroup_DeletedOutsideAndRolloutOff(t *testing.T) {
	t.Parallel()
	f := newGroupFake(t)
	cfg := f.config(groupConfig("dev", "PROJ-VIEWER"))
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.Providers(),
		Steps: []resource.TestStep{
			{Config: cfg},
			{
				// The group (with its members and bindings) deleted in the console: planned again.
				PreConfig: func() {
					f.mu.Lock()
					for id := range f.groups {
						delete(f.groups, id)
						delete(f.members, id)
					}
					for id, b := range f.bindings {
						if b["subject_type"] == "group" {
							delete(f.bindings, id)
						}
					}
					f.mu.Unlock()
				},
				Config:             cfg,
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
			{Config: cfg},
			{
				// The API switched off for the workspace: an error, the state is kept.
				PreConfig:   func() { f.setOff(true) },
				Config:      cfg,
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`недоступны для workspace`),
			},
			{PreConfig: func() { f.setOff(false) }, Config: cfg, PlanOnly: true},
		},
	})
}

func TestIAMGroup_Validation(t *testing.T) {
	t.Parallel()
	f := newGroupFake(t)
	for _, c := range []struct{ cfg, err string }{
		{fmt.Sprintf(`
resource "h3_iam_group" "x" {
  workspace_id = %q
  name         = "Dev_Team"
}`, workspace), `строчных латинских`},
		{fmt.Sprintf(`
resource "h3_iam_access_binding" "x" {
  workspace_id  = %q
  role          = "proj-viewer"
  subject_type  = "user"
  subject_id    = %q
  resource_type = "project"
}`, workspace, user), `верхнем регистре`},
		{fmt.Sprintf(`
resource "h3_iam_access_binding" "x" {
  workspace_id  = %q
  role          = "PROJ-VIEWER"
  subject_type  = "robot"
  subject_id    = %q
  resource_type = "folder"
}`, workspace, user), `Недопустимый тип`},
		{fmt.Sprintf(`
resource "h3_iam_access_binding" "x" {
  workspace_id  = %q
  role          = "AUDITOR"
  subject_type  = "user"
  subject_id    = %q
  resource_type = "workspace"
  resource_id   = %q
}`, workspace, user, project), `Другой workspace`},
		{fmt.Sprintf(`
resource "h3_iam_access_binding" "x" {
  workspace_id  = %q
  role          = "AUDITOR"
  subject_type  = "user"
  subject_id    = %q
  resource_type = "project"
}`, workspace, user), `workspace role`},
		{fmt.Sprintf(`
resource "h3_iam_group_member" "x" {
  workspace_id = %q
  group_id     = %q
  user_id      = %q
}`, workspace, project, user), `group not found`},
	} {
		resource.UnitTest(t, resource.TestCase{
			ProtoV6ProviderFactories: acctest.Providers(),
			Steps:                    []resource.TestStep{{Config: f.config(c.cfg), ExpectError: regexp.MustCompile(c.err)}},
		})
	}
}

func TestIAMRolesWhoamiGroups_DataSources(t *testing.T) {
	t.Parallel()
	f := newGroupFake(t)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.Providers(),
		Steps: []resource.TestStep{
			{
				Config: f.config(fmt.Sprintf(`
resource "h3_iam_group" "dev" {
  workspace_id = %[1]q
  name         = "developers"
}

data "h3_iam_roles" "all" {}

data "h3_iam_roles" "viewer" {
  code = "proj-viewer"
}

data "h3_iam_whoami" "me" {}

data "h3_iam_groups" "dev" {
  workspace_id = %[1]q
  name         = h3_iam_group.dev.name
}
`, workspace)),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("data.h3_iam_roles.all", "roles.#", "2"),
					resource.TestCheckResourceAttr("data.h3_iam_roles.all", "permissions.#", "2"),
					resource.TestCheckResourceAttr("data.h3_iam_roles.viewer", "roles.#", "1"),
					resource.TestCheckResourceAttr("data.h3_iam_roles.viewer", "roles.0.permissions.0", "resources.list"),
					resource.TestCheckResourceAttr("data.h3_iam_roles.viewer", "roles.0.service_account_bindable", "true"),
					resource.TestCheckResourceAttr("data.h3_iam_whoami.me", "user_id", user),
					resource.TestCheckResourceAttr("data.h3_iam_whoami.me", "key_id", acctest.KeyID),
					resource.TestCheckResourceAttr("data.h3_iam_whoami.me", "scopes.0", "iam:read"),
					resource.TestCheckResourceAttr("data.h3_iam_whoami.me", "workspaces.0.type", "individual"),
					resource.TestCheckResourceAttr("data.h3_iam_whoami.me", "workspaces.0.roles.0", "OWNER"),
					resource.TestCheckResourceAttr("data.h3_iam_groups.dev", "groups.#", "1"),
					resource.TestCheckResourceAttrPair("data.h3_iam_groups.dev", "groups.0.id", "h3_iam_group.dev", "id"),
				),
			},
		},
	})
}
