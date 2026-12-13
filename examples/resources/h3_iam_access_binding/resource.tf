# Роль группе на проект (resource_id не задан: проект провайдера).
resource "h3_iam_access_binding" "developers_view" {
  workspace_id  = var.workspace_id
  role          = "PROJ-VIEWER"
  subject_type  = "group"
  subject_id    = h3_iam_group.developers.id
  resource_type = "project"
}

# Роль workspace пользователю (resource_id = workspace_id).
resource "h3_iam_access_binding" "auditor" {
  workspace_id  = var.workspace_id
  role          = "AUDITOR"
  subject_type  = "user"
  subject_id    = var.auditor_user_id
  resource_type = "workspace"
}

# Роль сервисному аккаунту — только на его проект, по principal_id.
resource "h3_iam_access_binding" "ci" {
  workspace_id  = var.workspace_id
  role          = "PROJ-MEMB"
  subject_type  = "service_account"
  subject_id    = h3_service_account.ci.principal_id
  resource_type = "project"
}
