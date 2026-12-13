# Политика для сервисного аккаунта CI на один проект.
resource "h3_iam_policy_attachment" "ci" {
  workspace_id = var.workspace_id
  policy_id    = h3_iam_policy.read_logs.id
  subject_type = "service_account"
  subject_id   = h3_service_account.ci.principal_id
  scope_type   = "project"
  scope_id     = var.project_id # без scope_id берётся project_id провайдера
}

# Политика для группы на весь workspace (scope_id = workspace_id).
resource "h3_iam_policy_attachment" "auditors" {
  workspace_id = var.workspace_id
  policy_id    = h3_iam_policy.read_logs.id
  subject_type = "group"
  subject_id   = h3_iam_group.auditors.id
  scope_type   = "workspace"
}

