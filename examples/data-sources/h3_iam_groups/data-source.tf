data "h3_iam_groups" "all" {
  workspace_id = var.workspace_id
}

output "group_names" {
  value = [for g in data.h3_iam_groups.all.groups : g.name]
}
