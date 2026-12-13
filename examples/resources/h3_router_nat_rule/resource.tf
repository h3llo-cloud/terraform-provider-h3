# The partner network overlaps ours: the partner sees the VPC as 100.127.0.10
resource "h3_router_nat_rule" "partner_snat" {
  router_id         = h3_router.gw.id
  kind              = "snat"
  match_source      = "10.0.0.0/16"
  translate_address = "100.127.0.10"
  vpn_connection_id = h3_router_vpn_connection.office.id
}

# Office reaches a VM of the VPC on port 8443
resource "h3_router_nat_rule" "web_dnat" {
  router_id         = h3_router.gw.id
  kind              = "dnat"
  protocol          = "tcp"
  match_port        = 8443
  translate_address = "10.0.0.15"
  translate_port    = 443
}
