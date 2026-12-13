terraform {
  required_providers {
    h3 = {
      source  = "h3llo-cloud/h3"
      version = "~> 0.4"
    }
  }
}

# export H3_KEY_ID=... H3_SECRET_KEY=... H3_PROJECT_ID=...
# Ключу, которым работает Terraform, нужны scopes iam:write и iam:delete (для terraform destroy);
# scope "*" сервисными аккаунтами не управляет. Это должен быть ключ пользователя: ключ сервисного
# аккаунта читает IAM, но не создаёт аккаунты и ключи.
provider "h3" {}

# Сервисный аккаунт для CI: участник проекта, без прав на IAM.
resource "h3_service_account" "ci" {
  name        = "gitlab-ci"
  description = "Выкатка из GitLab CI"
  role        = "PROJ-MEMB"
}

# Ключ для CI: только ВМ и DNS, на 90 дней (срок по умолчанию).
resource "h3_service_account_key" "ci" {
  service_account_id = h3_service_account.ci.id
  name               = "deploy"
  scopes             = ["vms:write", "dns:write"]
}

# Аккаунт только для чтения, например для мониторинга.
resource "h3_service_account" "monitoring" {
  name = "monitoring"
  role = "PROJ-VIEWER"
}

resource "h3_service_account_key" "monitoring" {
  service_account_id = h3_service_account.monitoring.id
  name               = "grafana"
  scopes             = ["monitoring:read"]
}

# Группы, привязки ролей и JSON-политики есть в любом workspace, включая личный.
# Пока они не меняют решения о доступе: начнут действовать после перевода workspace в режим PDP.
variable "workspace_id" {
  type        = string
  description = "ID workspace (UUID); его показывает data.h3_iam_whoami.me.workspaces"
}

# Кто я: пользователь ключа, его scopes и роли в workspace.
data "h3_iam_whoami" "me" {}

# Каталог встроенных ролей и прав.
data "h3_iam_roles" "viewer" {
  code = "PROJ-VIEWER"
}

# Группа разработчиков с правом только смотреть ресурсы проекта.
resource "h3_iam_group" "developers" {
  workspace_id = var.workspace_id
  name         = "developers"
  description  = "Разработчики"
}

resource "h3_iam_group_member" "me" {
  workspace_id = var.workspace_id
  group_id     = h3_iam_group.developers.id
  user_id      = data.h3_iam_whoami.me.user_id
}

resource "h3_iam_access_binding" "developers_view" {
  workspace_id  = var.workspace_id
  role          = "PROJ-VIEWER"
  subject_type  = "group"
  subject_id    = h3_iam_group.developers.id
  resource_type = "project" # resource_id не задан: проект провайдера
}

# JSON-политика workspace: CI может читать и писать ВМ, но не удалять базы данных.

resource "h3_iam_policy" "ci" {
  workspace_id = var.workspace_id
  name         = "ci-deploy"
  description  = "Выкатка ВМ из CI без удаления баз"
  policy = jsonencode({
    version = "2026-12-06"
    statements = [
      { sid = "Deploy", effect = "allow", actions = ["vm:read", "vm:write"], resources = ["*"] },
      { sid = "NoDBDelete", effect = "deny", actions = ["db:delete"], resources = ["*"] },
    ]
  })
}

# Привязка к сервисному аккаунту CI на проект провайдера (scope_id не задан).
resource "h3_iam_policy_attachment" "ci" {
  workspace_id = var.workspace_id
  policy_id    = h3_iam_policy.ci.id
  subject_type = "service_account"
  subject_id   = h3_service_account.ci.principal_id
  scope_type   = "project"
}

# Кто менял сервисные аккаунты за последние сутки
data "h3_iam_audit_events" "day" {
  from = timeadd(plantimestamp(), "-24h")
}

output "ci_key_id" {
  value = h3_service_account_key.ci.id
}

output "ci_secret_key" {
  value     = h3_service_account_key.ci.secret_key
  sensitive = true
}

output "viewer_permissions" {
  value = data.h3_iam_roles.viewer.roles[0].permissions
}

output "iam_changes_last_day" {
  value = [for e in data.h3_iam_audit_events.day.events : "${e.occurred_at} ${e.action} ${e.resource_id}"]
}
