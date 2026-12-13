package router_test

import (
	"fmt"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"h3terraform/internal/provider"
	"h3terraform/internal/services/router"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"
)

func providers() map[string]func() (tfprotov6.ProviderServer, error) {
	return map[string]func() (tfprotov6.ProviderServer, error){
		"h3": providerserver.NewProtocol6WithError(provider.New("test")()),
	}
}

func cfg(endpoint, body string) string {
	return fmt.Sprintf(`
provider "h3" {
  api_endpoint = %q
  key_id       = "test-key"
  secret_key   = "test-secret"
  project_id   = %q
  max_retries  = 0
}
`, endpoint, router.TestProject) + body
}

const psk1 = "a-very-long-pre-shared-key-1"
const psk2 = "a-very-long-pre-shared-key-2"

func full(prefixes, psk, extra string) string {
	return fmt.Sprintf(`
resource "h3_router" "gw" {
  vpc_id      = "vpc-1"
  name        = "office-gw"
  size        = "m"
  ha          = true
  eip_id      = "eip-1"
  subnet_cidr = "10.0.250.0/28"
  asn         = 65010
}

resource "h3_router_vpn_connection" "office" {
  router_id       = h3_router.gw.id
  name            = "office"
  type            = "ipsec"
  remote_address  = "203.0.113.10"
  remote_prefixes = %s
  profile         = "modern"
  start_action    = "initiate"
  inside_local    = "169.254.10.1/30"
  inside_remote   = "169.254.10.2"
  psk             = %q
}

resource "h3_router_vpn_connection" "laptop" {
  router_id         = h3_router.gw.id
  type              = "wireguard"
  listen_port       = 51820
  remote_public_key = "cmVtb3RlLXB1YmxpYy1rZXktZm9yLXRlc3RzLTAwMDA="
  remote_prefixes   = ["192.168.60.0/24"]
  inside_local      = "169.254.20.1/30"
  inside_remote     = "169.254.20.2"
}

resource "h3_router_bgp_peer" "office" {
  router_id         = h3_router.gw.id
  vpn_connection_id = h3_router_vpn_connection.office.id
  remote_asn        = 65020
  accept_prefixes   = ["192.168.0.0/16"]
  max_prefixes      = 200
  bfd               = true
  password          = "bgp-secret"
}

resource "h3_router_route" "dc" {
  router_id         = h3_router.gw.id
  destination       = "172.20.0.0/16"
  vpn_connection_id = h3_router_vpn_connection.office.id
}

resource "h3_router_nat_rule" "web" {
  router_id         = h3_router.gw.id
  kind              = "dnat"
  protocol          = "tcp"
  match_port        = 8443
  translate_address = "10.0.0.15"
  translate_port    = 443
}
%s
`, prefixes, psk, extra)
}

func TestRouterLifecycle(t *testing.T) {
	router.FastPoll()
	fake := router.NewFakeOVN()
	srv := httptest.NewServer(fake.Handler())
	defer srv.Close()

	var routerID, vpnID, peerID string
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: providers(),
		CheckDestroy: func(*terraform.State) error {
			if n := fake.Count(); n != 0 {
				return fmt.Errorf("%d routers left", n)
			}
			return nil
		},
		Steps: []resource.TestStep{
			{
				Config: cfg(srv.URL, full(`["192.168.50.0/24"]`, psk1, `
data "h3_router" "gw" {
  name       = "office-gw"
  depends_on = [h3_router_bgp_peer.office, h3_router_vpn_connection.laptop]
}
`)),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("h3_router.gw", "status", "READY"),
					resource.TestCheckResourceAttr("h3_router.gw", "eip_id", "eip-1"),
					resource.TestCheckResourceAttr("h3_router.gw", "eip_name", "eip-eip-1"),
					resource.TestCheckResourceAttr("h3_router.gw", "stopped", "false"),
					resource.TestCheckResourceAttr("h3_router.gw", "public_ip", "198.51.100.20"),
					resource.TestCheckResourceAttr("h3_router.gw", "fip_type", "centralized"),
					resource.TestCheckResourceAttr("h3_router.gw", "project_id", router.TestProject),
					resource.TestCheckResourceAttr("h3_router_vpn_connection.office", "if_id", "1"),
					resource.TestCheckNoResourceAttr("h3_router_vpn_connection.office", "local_public_key"),
					resource.TestMatchResourceAttr("h3_router_vpn_connection.laptop", "local_public_key", regexp.MustCompile(`=$`)),
					resource.TestCheckResourceAttr("h3_router_bgp_peer.office", "address", "169.254.10.2"),
					resource.TestCheckResourceAttr("h3_router_bgp_peer.office", "password_set", "true"),
					resource.TestCheckResourceAttr("h3_router_nat_rule.web", "translate_port", "443"),
					resource.TestCheckResourceAttr("data.h3_router.gw", "size", "m"),
					resource.TestCheckResourceAttr("data.h3_router.gw", "eip_id", "eip-1"),
					resource.TestCheckResourceAttr("data.h3_router.gw", "vpn_connections.#", "2"),
					resource.TestCheckResourceAttr("data.h3_router.gw", "tunnels.#", "2"),
					resource.TestCheckResourceAttr("data.h3_router.gw", "tunnels.0.state", "up"),
					resource.TestCheckResourceAttr("data.h3_router.gw", "tunnels.0.bytes_out", "2048"),
					resource.TestCheckResourceAttr("data.h3_router.gw", "bgp.0.state", "Established"),
					resource.TestCheckResourceAttr("data.h3_router.gw", "bgp.0.received.0", "192.168.0.0/16"),
					resource.TestCheckResourceAttr("data.h3_router.gw", "nodes.0.ha_state", "MASTER"),
					func(s *terraform.State) error {
						rs := s.RootModule().Resources
						routerID = rs["h3_router.gw"].Primary.ID
						vpnID = rs["h3_router_vpn_connection.office"].Primary.ID
						peerID = rs["h3_router_bgp_peer.office"].Primary.ID
						if got := fake.PSK(vpnID); got != psk1 {
							return fmt.Errorf("psk sent %q", got)
						}
						if got := fake.BGPPassword(peerID); got != "bgp-secret" {
							return fmt.Errorf("bgp password sent %q", got)
						}
						return nil
					},
				),
			},
			{
				// The remote side and the psk change in place; the router and the peer stay.
				Config: cfg(srv.URL, full(`["192.168.50.0/24", "192.168.51.0/24"]`, psk2, "")),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction("h3_router_vpn_connection.office", plancheck.ResourceActionUpdate),
					plancheck.ExpectResourceAction("h3_router.gw", plancheck.ResourceActionNoop),
					plancheck.ExpectResourceAction("h3_router_bgp_peer.office", plancheck.ResourceActionNoop),
				}},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("h3_router_vpn_connection.office", "remote_prefixes.#", "2"),
					resource.TestCheckResourceAttr("h3_router_vpn_connection.office", "if_id", "1"),
					func(*terraform.State) error {
						if got := fake.PSK(vpnID); got != psk2 {
							return fmt.Errorf("psk after update %q", got)
						}
						return nil
					},
				),
			},
			{
				ResourceName:            "h3_router.gw",
				ImportState:             true,
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"status_message", "active_node"},
				ImportStateIdFunc:       func(*terraform.State) (string, error) { return router.TestProject + "/" + routerID, nil },
			},
			{
				ResourceName:            "h3_router_vpn_connection.office",
				ImportState:             true,
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"psk"},
				ImportStateIdFunc:       childID("h3_router_vpn_connection.office"),
			},
			{
				// Without the project: the provider default.
				ResourceName:            "h3_router_bgp_peer.office",
				ImportState:             true,
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"password", "password_set"},
				ImportStateIdFunc: func(s *terraform.State) (string, error) {
					return routerID + "/" + s.RootModule().Resources["h3_router_bgp_peer.office"].Primary.ID, nil
				},
			},
			{ResourceName: "h3_router_route.dc", ImportState: true, ImportStateVerify: true, ImportStateIdFunc: childID("h3_router_route.dc")},
			{ResourceName: "h3_router_nat_rule.web", ImportState: true, ImportStateVerify: true, ImportStateIdFunc: childID("h3_router_nat_rule.web")},
			{
				// A rule deleted in the console is created again.
				PreConfig: func() {
					fake.Mutate(routerID, func(r *router.Router) { r.NAT = nil })
				},
				Config: cfg(srv.URL, full(`["192.168.50.0/24", "192.168.51.0/24"]`, psk2, "")),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction("h3_router_nat_rule.web", plancheck.ResourceActionCreate),
				}},
			},
			{
				// The size changes only by re-creation.
				Config: cfg(srv.URL, regexp.MustCompile(`size        = "m"`).ReplaceAllString(full(`["192.168.50.0/24", "192.168.51.0/24"]`, psk2, ""), `size        = "l"`)),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction("h3_router.gw", plancheck.ResourceActionDestroyBeforeCreate),
				}},
				Check: resource.TestCheckResourceAttr("h3_router.gw", "size", "l"),
			},
		},
	})
}

func childID(addr string) resource.ImportStateIdFunc {
	return func(s *terraform.State) (string, error) {
		r := s.RootModule().Resources[addr]
		return router.TestProject + "/" + r.Primary.Attributes["router_id"] + "/" + r.Primary.ID, nil
	}
}

func TestRouterValidation(t *testing.T) {
	cases := map[string]struct{ body, want string }{
		"size": {`
resource "h3_router" "x" {
  vpc_id      = "vpc-1"
  name        = "x"
  size        = "xl"
  eip_id      = "eip-1"
  subnet_cidr = "10.0.250.0/28"
}`, `expected s, m or l`},
		"public asn": {`
resource "h3_router" "x" {
  vpc_id      = "vpc-1"
  name        = "x"
  size        = "s"
  eip_id      = "eip-1"
  subnet_cidr = "10.0.250.0/28"
  asn         = 3216
}`, `not a private ASN`},
		"eip_name read-only": {`
resource "h3_router" "x" {
  vpc_id      = "vpc-1"
  name        = "x"
  size        = "s"
  eip_id      = "e1"
  eip_name    = "eip-1"
  subnet_cidr = "10.0.250.0/28"
  fip_type    = "local"
}`, `(?s)Invalid Configuration for Read-Only Attribute.*eip_name`},
		"wireguard": {`
resource "h3_router_vpn_connection" "x" {
  router_id = "r"
  type      = "wireguard"
  psk       = "short"
}`, `(?s)Missing listen_port.*Missing remote_public_key.*psk`},
		"ipsec": {`
resource "h3_router_vpn_connection" "x" {
  router_id   = "r"
  type        = "ipsec"
  listen_port = 80
  profile     = "old"
}`, `(?s)Missing remote_address.*listen_port`},
		"gre": {`
resource "h3_router_vpn_connection" "x" {
  router_id    = "r"
  type         = "gre"
  start_action = "wait"
}`, `(?s)Invalid type.*start_action`},
		"bgp": {`
resource "h3_router_bgp_peer" "x" {
  router_id         = "r"
  vpn_connection_id = "v"
  remote_asn        = 0
  accept_prefixes   = ["10.9.0.0/16"]
  max_prefixes      = 5000
}`, `(?s)remote_asn.*max_prefixes`},
		"nat": {`
resource "h3_router_nat_rule" "x" {
  router_id         = "r"
  kind              = "masquerade"
  match_port        = 70000
  translate_address = "10.0.0.1"
  translate_port    = 80
}`, `(?s)Invalid kind.*match_port`},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: providers(),
				Steps: []resource.TestStep{{
					Config: cfg("http://127.0.0.1:1", c.body), PlanOnly: true,
					ExpectError: regexp.MustCompile(c.want),
				}},
			})
		})
	}
}

func TestRouterAPIErrors(t *testing.T) {
	router.FastPoll()
	fake := router.NewFakeOVN()
	srv := httptest.NewServer(fake.Handler())
	defer srv.Close()
	small := `
resource "h3_router" "gw" {
  vpc_id      = "vpc-1"
  name        = "small"
  size        = "s"
  eip_id      = "eip-1"
  subnet_cidr = "10.0.250.0/28"
  asn         = 65010
}

resource "h3_router_vpn_connection" "office" {
  router_id      = h3_router.gw.id
  type           = "ipsec"
  remote_address = "203.0.113.10"
  inside_local   = "169.254.10.1/30"
  inside_remote  = "169.254.10.2"
}
`
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: providers(),
		Steps: []resource.TestStep{
			{
				Config: cfg(srv.URL, small+`
resource "h3_router_bgp_peer" "office" {
  router_id         = h3_router.gw.id
  vpn_connection_id = h3_router_vpn_connection.office.id
  remote_asn        = 65020
  accept_prefixes   = ["192.168.0.0/16"]
}
`),
				ExpectError: regexp.MustCompile(`ROUTER_INVALID: BGP is available on sizes m and l`),
			},
			{
				Config: cfg(srv.URL, small),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("h3_router.gw", "fip_type", "centralized"),
					resource.TestCheckResourceAttr("h3_router.gw", "ha", "false"), // default of size s
				),
			},
			{
				// Size m without ha: the platform default (HA on) is planned, the router is replaced.
				Config: cfg(srv.URL, strings.Replace(small, `size        = "s"`, `size        = "m"`, 1)),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction("h3_router.gw", plancheck.ResourceActionDestroyBeforeCreate),
					plancheck.ExpectKnownValue("h3_router.gw", tfjsonpath.New("ha"), knownvalue.Bool(true)),
				}},
				Check: resource.TestCheckResourceAttr("h3_router.gw", "ha", "true"),
			},
			{
				Config: cfg(srv.URL, `
resource "h3_router" "gw" {
  vpc_id      = "vpc-1"
  name        = "eip"
  size        = "s"
  eip_id      = "missing"
  subnet_cidr = "10.0.250.0/28"
}
`),
				ExpectError: regexp.MustCompile(`Error creating router(.|\n)*EIP_NOT_FOUND`),
			},
		},
	})

	off := router.NewFakeOVN()
	off.Disable()
	srv2 := httptest.NewServer(off.Handler())
	defer srv2.Close()
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: providers(),
		Steps: []resource.TestStep{{
			Config: cfg(srv2.URL, `
data "h3_router" "x" {
  id = "rtr-1"
}
`),
			ExpectError: regexp.MustCompile(`ROUTERS_DISABLED(.|\n)*PREVIEW`),
		}},
	})
}
