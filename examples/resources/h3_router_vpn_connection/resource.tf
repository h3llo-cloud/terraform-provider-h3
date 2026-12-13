# IPsec (IKEv2) to the office firewall
resource "h3_router_vpn_connection" "office" {
  router_id       = h3_router.gw.id
  name            = "office"
  type            = "ipsec"
  remote_address  = "203.0.113.10"
  remote_prefixes = ["192.168.50.0/24"]
  profile         = "modern" # or "compatible" for older devices
  start_action    = "initiate"
  inside_local    = "169.254.10.1/30" # needed for BGP over the tunnel
  inside_remote   = "169.254.10.2"
  psk             = var.office_psk # sensitive; omit to let the platform generate one
}

# WireGuard to a remote site or a laptop
resource "h3_router_vpn_connection" "branch" {
  router_id         = h3_router.gw.id
  name              = "branch"
  type              = "wireguard"
  listen_port       = 51820
  remote_public_key = var.branch_wg_public_key
  remote_prefixes   = ["192.168.60.0/24"]
  inside_local      = "169.254.20.1/30"
  inside_remote     = "169.254.20.2"
}

# Public key of the router for the [Peer] section of the remote side
output "router_wg_public_key" {
  value = h3_router_vpn_connection.branch.local_public_key
}
