# Группа пользователей workspace (в личном workspace тоже).
resource "h3_iam_group" "developers" {
  workspace_id = var.workspace_id
  name         = "developers"
  description  = "Разработчики"
}
