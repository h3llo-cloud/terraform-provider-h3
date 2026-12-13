# Все встроенные роли и права.
data "h3_iam_roles" "all" {}

# Одна роль.
data "h3_iam_roles" "proj_admin" {
  code = "PROJ-ADM"
}

output "bindable_roles" {
  value = [for r in data.h3_iam_roles.all.roles : r.code if r.bindable]
}
