# PREVIEW: Advanced Router — site-to-site IPsec with BGP from a VPC to an office.
terraform {
  required_providers {
    h3 = {
      source  = "h3llo-cloud/h3"
      version = "~> 0.3"
    }
  }
}

# export H3_KEY_ID=... H3_SECRET_KEY=... H3_PROJECT_ID=...
provider "h3" {}

variable "office_address" {
  type    = string
  default = "203.0.113.10"
}

variable "office_psk" {
  type      = string
  sensitive = true
}

resource "h3_vpc" "main" {
  name = "main"
}

resource "h3_network" "app" {
  name       = "app"
  vpc_id     = h3_vpc.main.id
  cidr_block = "10.0.0.0/24"
}

resource "h3_eip" "router" {
  name = "office-gw"
}

resource "h3_router" "gw" {
  vpc_id      = h3_vpc.main.id
  name        = "office-gw"
  size        = "m"
  eip_id      = h3_eip.router.id
  subnet_cidr = "10.0.250.0/28"
  asn         = 65010
  depends_on  = [h3_network.app]
}

resource "h3_router_vpn_connection" "office" {
  router_id      = h3_router.gw.id
  name           = "office"
  type           = "ipsec"
  remote_address = var.office_address
  inside_local   = "169.254.10.1/30"
  inside_remote  = "169.254.10.2"
  psk            = var.office_psk
}

resource "h3_router_bgp_peer" "office" {
  router_id         = h3_router.gw.id
  vpn_connection_id = h3_router_vpn_connection.office.id
  remote_asn        = 65020
  accept_prefixes   = ["192.168.0.0/16"]
}

data "h3_router" "gw" {
  id         = h3_router.gw.id
  depends_on = [h3_router_bgp_peer.office]
}

output "router_public_ip" {
  value = h3_router.gw.public_ip
}

output "bgp" {
  value = { for b in data.h3_router.gw.bgp : b.id => b.state }
}
