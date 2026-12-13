# Версии набора управляемых правил и группы для waf.ruleset_version и waf.managed_group.
data "h3_waf_catalog" "this" {}

output "waf_default_ruleset" {
  value = data.h3_waf_catalog.this.default_version
}

output "waf_groups" {
  value = [for g in data.h3_waf_catalog.this.groups : "${g.id}: ${g.title}"]
}
