data "h3_iam_role_catalog" "service" {
  workspace_id = var.workspace_id
  kind         = "service"
}

output "service_roles" {
  value = [for r in data.h3_iam_role_catalog.service.roles : r.id]
}
