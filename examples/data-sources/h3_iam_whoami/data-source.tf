# От чьего имени работает ключ провайдера.
data "h3_iam_whoami" "me" {}

output "me" {
  value = {
    user       = data.h3_iam_whoami.me.user_id
    scopes     = data.h3_iam_whoami.me.scopes
    workspaces = [for w in data.h3_iam_whoami.me.workspaces : "${w.id} (${w.type}): ${join(", ", w.roles)}"]
  }
}
