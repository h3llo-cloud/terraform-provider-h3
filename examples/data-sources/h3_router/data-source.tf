# Router with its tunnels and BGP sessions
data "h3_router" "gw" {
  name = "office-gw"
}

output "tunnels_down" {
  value = [for t in data.h3_router.gw.tunnels : t.id if t.state != "up"]
}

output "bgp_sessions" {
  value = { for b in data.h3_router.gw.bgp : b.id => b.state }
}
