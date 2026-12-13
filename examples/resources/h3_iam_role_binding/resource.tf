# Просмотр одного бакета для пользователя.
resource "h3_iam_role_binding" "logs_reader" {
  workspace_id = var.workspace_id
  role         = "s3.viewer"
  subject_type = "user"
  subject_id   = var.user_id
  scope_type   = "resource"
  srn          = "srn:h3:s3:${var.project_id}:bucket/logs"
}

# Администратор Managed Kubernetes в проекте для сервисного аккаунта CI.
resource "h3_iam_role_binding" "ci_k8s" {
  workspace_id = var.workspace_id
  role         = "k8s.admin"
  subject_type = "service_account"
  subject_id   = h3_service_account.ci.principal_id
  scope_type   = "project"
  scope_id     = var.project_id
}

# Кастомная роль группе на весь workspace.
resource "h3_iam_role_binding" "deployers" {
  workspace_id = var.workspace_id
  role         = h3_iam_custom_role.deployer.role_id
  subject_type = "group"
  subject_id   = var.group_id
  scope_type   = "workspace"
}
