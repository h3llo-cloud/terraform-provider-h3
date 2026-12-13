# Чтение бакетов с логами из офисной сети с MFA и запрет удаления баз во всём workspace.
resource "h3_iam_policy" "read_logs" {
  workspace_id = var.workspace_id
  name         = "read-logs"
  description  = "Чтение логов, без удаления баз"
  policy = jsonencode({
    version = "2026-12-06"
    statements = [
      {
        sid        = "ReadLogs"
        effect     = "allow"
        actions    = ["s3:read", "s3:list"]
        resources  = ["srn:h3:s3:${var.project_id}:bucket/logs-*"]
        conditions = { ip_in = ["203.0.113.0/24"], mfa = true }
      },
      {
        sid       = "NoDBDelete"
        effect    = "deny"
        actions   = ["db:delete"]
        resources = ["*"]
      },
    ]
  })
}

# Документ можно держать в файле рядом с конфигурацией.
resource "h3_iam_policy" "from_file" {
  workspace_id = var.workspace_id
  name         = "ci-deploy"
  policy       = file("${path.module}/policies/ci-deploy.json")
}
