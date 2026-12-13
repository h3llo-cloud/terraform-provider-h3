# PREVIEW: Advanced Router of the VPC on a project Elastic IP
resource "h3_eip" "router" {
  name = "office-gw"
}

resource "h3_router" "gw" {
  vpc_id      = h3_vpc.main.id
  name        = "office-gw"
  size        = "m"  # s: 1 vCPU / 1 GiB, 10 tunnels; m: 2/2, 50 tunnels, BGP; l: 4/4, 200 tunnels, BGP
  ha          = true # default for m and l; false for s
  eip_id      = h3_eip.router.id
  subnet_cidr = "10.0.250.0/28" # becomes a new network of the VPC
  asn         = 65010           # private ASN, needed for BGP peers
}
