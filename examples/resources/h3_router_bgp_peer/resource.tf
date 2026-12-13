# eBGP with the office over the IPsec tunnel (router size m or l)
resource "h3_router_bgp_peer" "office" {
  router_id         = h3_router.gw.id
  vpn_connection_id = h3_router_vpn_connection.office.id
  remote_asn        = 65020
  accept_prefixes   = ["192.168.0.0/16"]
  max_prefixes      = 200
  bfd               = true
  password          = var.bgp_password # sensitive
}
