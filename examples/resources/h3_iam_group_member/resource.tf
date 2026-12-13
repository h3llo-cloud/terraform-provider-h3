# Участник группы: пользователь с ролью в workspace или в одном из его проектов.
resource "h3_iam_group_member" "alice" {
  workspace_id = var.workspace_id
  group_id     = h3_iam_group.developers.id
  user_id      = var.alice_user_id
}
