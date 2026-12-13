# A data-centre network reached through the office tunnel
resource "h3_router_route" "dc" {
  router_id         = h3_router.gw.id
  destination       = "172.20.0.0/16"
  vpn_connection_id = h3_router_vpn_connection.office.id
}
